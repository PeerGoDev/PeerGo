package workgroups

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReviewPayrollRequiresIndependentEvidenceAndCapsExtraVotes(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repository := NewPostgresRepository(pool)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	month := calendarMonthStart(time.Now()).AddDate(1, 2, 0)
	afterClose := month.AddDate(0, 1, 0)
	votedAt := month.Add(time.Hour)
	uploader, staff := uuid.New(), uuid.New()
	worker, member, tenure := uuid.New(), uuid.New(), uuid.New()
	for _, user := range []uuid.UUID{uploader, staff, worker} {
		exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status)
VALUES ($1,$2,$3,'Review payroll fixture','active')`, user, uuid.New(), "rev-pay-"+user.String()[:8])
	}
	exec(`INSERT INTO economy.magic_accounts (id,user_id,account_kind,account_code,balance,updated_at)
VALUES ($1::uuid,$1::uuid,'member','member:' || ($1::uuid)::text,0,$2)`, worker, month)
	exec(`INSERT INTO workgroups.memberships (id,group_kind,user_id,status,source,started_at,updated_at)
VALUES ($1,'review',$2,'active','staff',$3,$3)`, member, worker, month)
	exec(`INSERT INTO workgroups.membership_transitions
(id,membership_id,group_kind,user_id,transition,to_status,actor_id,source,reason,authorization_decision_id,state_version,occurred_at)
VALUES ($1,$2,'review',$3,'joined','active',$4,'staff','review payroll fixture',$5,1,$6)`,
		tenure, member, worker, staff, uuid.New(), month)
	terms := ReviewPayrollTerms{AccuracyPercent: 90, BonusPerVote: 500}
	issued, err := repository.IssueContributionPolicy(ctx, IssueContributionPolicyCommand{
		ReviewPayroll: &terms, GroupKind: GroupReview, TargetValue: 1, RequestID: uuid.New(),
		ActorID: staff, AuthorizationDecisionID: uuid.New(), Reason: "integration quality gate",
		EffectiveFrom: month, OccurredAt: month.AddDate(0, -1, 0),
	})
	if err != nil || issued.ReviewPayrollTerms != terms {
		t.Fatalf("configured terms = %+v, error = %v", issued, err)
	}
	exec(`WITH policy AS (
    INSERT INTO workgroups.payroll_policies
        (group_kind,effective_month,amount,minimum_count,minimum_bytes,configured_by,authorization_decision_id,configured_at)
    VALUES ('review',$1,30000,0,0,$2,$3,$1) RETURNING id
)
INSERT INTO workgroups.payroll_cycles (group_kind,period_starts_at,policy_id)
SELECT 'review',$1,id FROM policy`, month, staff, uuid.New())
	exec(`INSERT INTO workgroups.payroll_jobs (group_kind,period_starts_at,membership_id,check_after)
VALUES ('review',$1,$2,$3)`, month, member, afterClose)

	category := "rev-pay-" + worker.String()[:8]
	exec(`INSERT INTO catalog.categories (id,name,display_order,enabled,created_at,updated_at)
VALUES ($1,'Review payroll',100000 + abs(hashtext($1)) % 900000,true,$2,$2)`, category, month)
	makeTorrent := func(title, state string, size int64) int64 {
		t.Helper()
		objectID := uuid.New()
		digest := sha256.Sum256(objectID[:])
		exec(`INSERT INTO torrents.torrent_objects
(id,content_sha256,byte_length,parser_version,validation_profile,info_offset,info_length,created_at)
VALUES ($1,$2,256,'integration-v1','strict_upload',0,128,$3)`, objectID, digest[:], month)
		var torrentID int64
		if err := pool.QueryRow(ctx, `INSERT INTO torrents.torrents
(uploader_id,category_id,object_id,info_hash_v1,content_name,title,total_size_bytes,payload_size_bytes,
 file_count,piece_length_bytes,piece_count,state,version,submitted_at,published_at,state_changed_at,updated_at)
VALUES ($1,$2,$3,$4,$5,$5,$6,$6,1,16384,1,$7,
    CASE WHEN $7 = 'published' THEN 2 ELSE 1 END,$8,
    CASE WHEN $7 = 'published' THEN $9::timestamptz ELSE NULL END,$9,$9)
RETURNING id`, uploader, category, objectID, digest[:20], title, size, state, month, votedAt).Scan(&torrentID); err != nil {
			t.Fatal(err)
		}
		return torrentID
	}
	const ballots = 53
	rounds := make([]uuid.UUID, 0, ballots)
	for i := range ballots {
		torrentID := makeTorrent("Review Fixture 2026 1080p WEB-DL-SAMPLE", "published", 4096)
		roundID, finalID := uuid.New(), uuid.New()
		rounds = append(rounds, roundID)
		source, verifier := "review_round", worker
		evidenceRound := &roundID
		if i == 0 {
			source, verifier = "staff", staff
			evidenceRound = nil
		}
		exec(`INSERT INTO review.torrent_review_rounds
(id,torrent_id,expected_torrent_version,status,approve_count,version,opened_at,updated_at)
VALUES ($1,$2,1,'open',0,1,$3,$3)`, roundID, torrentID, month)
		exec(`INSERT INTO review.torrent_decisions
(id,torrent_id,reviewer_id,decision,reason_code,reason,expected_torrent_version,resulting_torrent_version,
resulting_state,resolution_source,review_round_id,authorization_decision_id,occurred_at)
VALUES ($1,$2,$3,'approve','meets_requirements','review payroll fixture',1,2,'published',$4,$5,$6,$7)`,
			finalID, torrentID, verifier, source, evidenceRound, uuid.New(), votedAt)
		exec(`INSERT INTO review.torrent_review_votes
(id,round_id,torrent_id,voter_id,membership_transition_id,decision,reason_code,reason,expected_torrent_version,
authorization_decision_id,outcome_after_vote,approve_count_after,reject_count_after,occurred_at)
VALUES ($1,$2,$3,$4,$5,'approve','meets_requirements','review payroll fixture',1,$6,'waiting',1,0,$7)`,
			uuid.New(), roundID, torrentID, worker, tenure, uuid.New(), votedAt)
		exec(`UPDATE review.torrent_review_rounds SET status='resolved',final_decision_id=$2,
resolved_at=$3,updated_at=$3,approve_count=3,version=2 WHERE id=$1`, roundID, finalID, votedAt)
	}
	input := PayrollInput{Group: GroupReview, MembershipID: member, Month: month}
	result, err := repository.PreviewPayroll(ctx, input, afterClose)
	if err != nil || result.State != "pending_evidence" || result.Contribution != ballots || result.ReviewQuality == nil ||
		result.ReviewQuality.Evaluated != 1 || result.ReviewQuality.Pending != ballots-1 || result.ReviewQuality.BonusVotes != 0 {
		t.Fatalf("automatic majority was treated as evidence: %+v, error = %v", result, err)
	}
	page, err := repository.ReviewPayrollAudits(ctx, member, month, afterClose, 25, 0)
	if err != nil || len(page.Items) != 25 || !page.Items[0].CanRecord || !page.Items[0].HasOriginal {
		t.Fatalf("review audit queue = %+v, error = %v", page, err)
	}
	save := func(round, verifier uuid.UUID, verdict string) error {
		return repository.SaveReviewPayrollAudit(ctx, member, round, verifier, uuid.New(),
			verdict, "independent review payroll fixture", month, afterClose, afterClose)
	}
	if err := save(rounds[1], worker, "approve"); !errors.Is(err, ErrReviewPayrollAuditUnavailable) {
		t.Fatalf("self-review result = %v", err)
	}
	for i, round := range rounds[1:] {
		verdict := "approve"
		if i == 0 {
			verdict = "reject"
		}
		if err := save(round, staff, verdict); err != nil {
			t.Fatal(err)
		}
	}
	if err := save(rounds[1], staff, "reject"); err != nil {
		t.Fatalf("same audit retry = %v", err)
	}
	if err := save(rounds[1], staff, "approve"); !errors.Is(err, ErrReviewPayrollAuditUnavailable) {
		t.Fatalf("overwriting a certified verdict = %v", err)
	}
	result, err = repository.PreviewPayroll(ctx, input, afterClose)
	if err != nil || result.State != "eligible" || result.Input.Amount != 55000 || result.ReviewQuality == nil ||
		result.ReviewQuality.Correct != ballots-1 || result.ReviewQuality.BonusVotes != 50 || result.ReviewQuality.BonusAmount != 25000 {
		t.Fatalf("certified payroll = %+v, error = %v", result, err)
	}
	strictQuality := *result.ReviewQuality
	strictQuality.RequiredPercent = 100
	strictPreview := result
	strictPreview.ReviewQuality = &strictQuality
	if state := payrollPreviewState(strictPreview, afterClose, afterClose, true); state != "below_target" {
		t.Fatalf("a reviewer below the accuracy threshold was treated as %q", state)
	}
	job := payrollJob{Group: GroupReview, Month: month, MembershipID: member}
	if state, err := repository.settlePayrollJob(ctx, job, afterClose); err != nil || state != "paid" {
		t.Fatalf("automatic payroll = %q, error = %v", state, err)
	}
	if state, err := repository.settlePayrollJob(ctx, job, afterClose.Add(time.Hour)); err != nil || state != "" {
		t.Fatalf("automatic payroll retry = %q, error = %v", state, err)
	}
	var balance int64
	if err := pool.QueryRow(ctx, "SELECT balance FROM economy.magic_accounts WHERE id=$1", worker).Scan(&balance); err != nil || balance != 55000 {
		t.Fatalf("payroll balance = %d, error = %v", balance, err)
	}
	_, err = repository.IssueContributionPolicy(ctx, IssueContributionPolicyCommand{
		GroupKind: GroupReview, ReplacesRevision: issued.Revision, TargetValue: 5,
		EffectiveFrom: month, OccurredAt: afterClose, RequestID: uuid.New(),
		ActorID: staff, AuthorizationDecisionID: uuid.New(), Reason: "settled month must preserve its policy",
	})
	if !errors.Is(err, ErrContributionPolicyConflict) {
		t.Fatalf("edit to the paid month = %v", err)
	}
	receipt, err := repository.PreviewPayroll(ctx, input, afterClose.Add(time.Hour))
	if err != nil || receipt.State != "paid" || receipt.Input.Amount != 55000 ||
		receipt.Target != 1 || receipt.ReviewQuality == nil || receipt.ReviewQuality.RequiredPercent != 90 {
		t.Fatalf("paid month snapshot = %+v, error = %v", receipt, err)
	}

	pending := makeTorrent("Review.Fixture.2026.1080p.WEB-DL.H264-SAMPLE", "pending_review", 4096)
	makeTorrent("Unrelated release 2026 1080p WEB-DL-ANOTHER", "published", 4096)
	var matching, total int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE reasons @> ARRAY['title','release_group','size']), count(*)
FROM review.similar_releases($1)`, pending).Scan(&matching, &total); err != nil || matching != 3 || total != 3 {
		t.Fatalf("similar releases = %d/%d, error = %v", matching, total, err)
	}
	screenshotCandidate := makeTorrent("Shared scene with a different title", "published", 4096)
	screenshotID := uuid.New()
	screenshotDigest := sha256.Sum256(screenshotID[:])
	exec(`INSERT INTO torrents.torrent_screenshot_objects (id,content_sha256,byte_length,content_type,width,height,created_at)
VALUES ($1,$2,256,'image/png',1920,1080,$3)`, screenshotID, screenshotDigest[:], month)
	for _, torrentID := range []int64{pending, screenshotCandidate} {
		setID := uuid.New()
		exec(`INSERT INTO torrents.torrent_screenshot_sets (id,torrent_id,origin,created_at) VALUES ($1,$2,'initial',$3)`, setID, torrentID, month)
		exec(`INSERT INTO torrents.torrent_screenshot_set_items (set_id,object_id,position,created_at) VALUES ($1,$2,0,$3)`, setID, screenshotID, month)
		exec(`INSERT INTO torrents.torrent_screenshot_set_heads (torrent_id,active_set_id,updated_at) VALUES ($1,$2,$3)`, torrentID, setID, month)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM review.similar_releases($1)
WHERE id=$2 AND reasons @> ARRAY['screenshot','size']`, pending, screenshotCandidate).Scan(&matching); err != nil || matching != 1 {
		t.Fatalf("screenshot match count = %d, error = %v", matching, err)
	}
}
