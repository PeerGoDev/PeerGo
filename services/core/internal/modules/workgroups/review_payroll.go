package workgroups

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

const maximumReviewBonusVotes = 50

var ErrReviewPayrollAuditUnavailable = errors.New("review round is unavailable for independent payroll audit")

type ReviewPayrollTerms struct {
	AccuracyPercent int
	BonusPerVote    int64
}

func (terms ReviewPayrollTerms) valid() bool {
	return terms.AccuracyPercent >= 0 && terms.AccuracyPercent <= 100 &&
		terms.BonusPerVote >= 0 && terms.BonusPerVote <= 1_000_000 &&
		(terms.BonusPerVote == 0 || terms.AccuracyPercent > 0)
}

type ReviewPayrollQuality struct {
	RequiredPercent int
	Correct         int
	Evaluated       int
	Pending         int
	Unverifiable    int
	BonusVotes      int64
	BonusAmount     int64
}

func (quality ReviewPayrollQuality) passes() bool {
	return quality.Pending == 0 && quality.Evaluated > 0 &&
		quality.Correct*100 >= quality.RequiredPercent*quality.Evaluated
}

func readReviewPayrollQuality(ctx context.Context, q workgroupQuerier, input PayrollInput, end time.Time, required int) (*ReviewPayrollQuality, error) {
	quality := &ReviewPayrollQuality{RequiredPercent: required}
	err := q.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE vote = verdict),
       count(*) FILTER (WHERE verdict IN ('approve', 'reject')),
       count(*) FILTER (WHERE verdict IS NULL),
       count(*) FILTER (WHERE verdict = 'unverifiable')
FROM workgroups.review_payroll_vote_evidence
WHERE membership_id = $1 AND occurred_at >= $2 AND occurred_at < $3`,
		input.MembershipID, input.Month, end).Scan(&quality.Correct, &quality.Evaluated, &quality.Pending, &quality.Unverifiable)
	return quality, err
}

type ReviewPayrollAudit struct {
	RoundID     uuid.UUID
	TorrentID   int64
	Title       string
	State       string
	VotedAt     time.Time
	Vote        string
	Verdict     *string
	Reason      *string
	CanRecord   bool
	HasOriginal bool
}

type ReviewPayrollAuditPage struct {
	Items []ReviewPayrollAudit
}

func (service *Service) ReviewPayrollAudits(ctx context.Context, actor authz.StaffActor, membershipID uuid.UUID, period string, limit, offset int) (ReviewPayrollAuditPage, error) {
	now := canonicalTime(service.now())
	month, err := parseWorkgroupMonth(period, now)
	if err != nil || membershipID == uuid.Nil || !validPage(limit, offset) {
		return ReviewPayrollAuditPage{}, ErrInput
	}
	if _, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionWorkgroupManageRead, authz.SiteScope(), now, "review-payroll-audits"); err != nil {
		return ReviewPayrollAuditPage{}, err
	}
	return service.repository.ReviewPayrollAudits(ctx, membershipID, month, minTime(now, month.AddDate(0, 1, 0)), limit, offset)
}

func (service *Service) SaveReviewPayrollAudit(ctx context.Context, actor authz.StaffActor, membershipID uuid.UUID, period string, roundID uuid.UUID, verdict, reason string) error {
	now := canonicalTime(service.now())
	month, err := parseWorkgroupMonth(period, now)
	reason = strings.TrimSpace(reason)
	if err != nil || membershipID == uuid.Nil || roundID == uuid.Nil || !validReason(reason) ||
		(verdict != "approve" && verdict != "reject" && verdict != "unverifiable") {
		return ErrInput
	}
	decision, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionTorrentReview, authz.SiteScope(), now, "review-payroll-audit")
	if err != nil {
		return err
	}
	return service.repository.SaveReviewPayrollAudit(ctx, membershipID, roundID, actor.Subject.ID, decision.ID,
		verdict, reason, month, minTime(now, month.AddDate(0, 1, 0)), now)
}

func (repository *PostgresRepository) ReviewPayrollAudits(ctx context.Context, membershipID uuid.UUID, month, end time.Time, limit, offset int) (ReviewPayrollAuditPage, error) {
	rows, err := repository.pool.Query(ctx, `
SELECT evidence.round_id, evidence.torrent_id, evidence.title, evidence.torrent_state,
       evidence.occurred_at, evidence.vote, evidence.verdict, evidence.reason,
       evidence.closed AND evidence.verdict IS NULL,
       evidence.current_version = round.expected_torrent_version OR coalesce(evidence.current_version = final.resulting_torrent_version, false)
FROM workgroups.review_payroll_vote_evidence evidence
JOIN review.torrent_review_rounds round ON round.id = evidence.round_id
LEFT JOIN review.torrent_decisions final ON final.id = round.final_decision_id
WHERE evidence.membership_id = $1 AND evidence.occurred_at >= $2 AND evidence.occurred_at < $3
ORDER BY (evidence.verdict IS NULL) DESC, evidence.occurred_at DESC, evidence.vote_id DESC
LIMIT $4 OFFSET $5`, membershipID, month, end, limit, offset)
	if err != nil {
		return ReviewPayrollAuditPage{}, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ReviewPayrollAudit])
	return ReviewPayrollAuditPage{Items: items}, err
}

func (repository *PostgresRepository) SaveReviewPayrollAudit(ctx context.Context, membershipID, roundID, actorID, decisionID uuid.UUID, verdict, reason string, month, end, now time.Time) error {
	row := repository.pool.QueryRow(ctx, `
INSERT INTO workgroups.review_payroll_audits (round_id, verifier_id, verdict, reason, authorization_decision_id, recorded_at)
SELECT evidence.round_id, $3, $4, $5, $6, $7
FROM workgroups.review_payroll_vote_evidence evidence
JOIN torrents.torrents torrent ON torrent.id = evidence.torrent_id
WHERE evidence.membership_id = $1 AND evidence.round_id = $2 AND torrent.uploader_id <> $3
  AND evidence.occurred_at >= $8 AND evidence.occurred_at < $9 AND evidence.closed AND evidence.verdict IS NULL
  AND NOT EXISTS (SELECT 1 FROM review.torrent_review_votes participant
                  WHERE participant.round_id = evidence.round_id AND participant.voter_id = $3)
LIMIT 1
ON CONFLICT (round_id) DO NOTHING
RETURNING round_id`, membershipID, roundID, actorID, verdict, reason, decisionID, now, month, end)
	var recorded uuid.UUID
	if err := row.Scan(&recorded); !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var replayed bool
	err := repository.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM workgroups.review_payroll_audits audit
JOIN workgroups.review_payroll_vote_evidence evidence USING (round_id)
WHERE audit.round_id = $1 AND audit.verifier_id = $2 AND audit.verdict = $3 AND audit.reason = $4
  AND evidence.membership_id = $5 AND evidence.occurred_at >= $6 AND evidence.occurred_at < $7)`,
		roundID, actorID, verdict, reason, membershipID, month, end).Scan(&replayed)
	if err != nil {
		return err
	}
	if !replayed {
		return ErrReviewPayrollAuditUnavailable
	}
	return nil
}
