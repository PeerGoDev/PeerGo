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

var ErrRetentionSeatsFull = errors.New("retention seed has no open payroll seats")

const selfSelectedRetentionProgressSQL = `
WITH selections AS MATERIALIZED (
    SELECT choice.torrent_id,choice.selected_at,choice.ends_at,
           CASE WHEN choice.ends_at >= $3 AND choice.ends_at < $4 THEN choice.release_hours END AS release_hours
    FROM workgroups.retention_selection_intervals choice
    WHERE choice.membership_id=$1 AND choice.selected_at < $4 AND (choice.held_until IS NULL OR choice.held_until > $3)
      AND (choice.ends_at IS NULL OR choice.ends_at > $3)
      AND ($7::bigint=0 OR choice.torrent_id=$7)
), targets AS (
    SELECT torrent_id,min(selected_at) AS selected_at,least($6::integer,min(release_hours)) AS required_hours
    FROM selections GROUP BY torrent_id
), evidence AS (
    SELECT item.torrent_id,item.window_start,item.active_seconds
    FROM workgroups.retention_evidence_items item
    WHERE item.user_id=$2 AND item.window_start >= $3 AND item.window_start < $5
      AND EXISTS (SELECT 1 FROM targets WHERE targets.torrent_id=item.torrent_id)
), credited AS (
    SELECT evidence.torrent_id,
           sum(greatest(0,evidence.active_seconds-3600+floor(covered.seconds)::bigint))::bigint AS seconds
    FROM evidence
    JOIN workgroups.retention_evidence_windows w USING (window_start)
    JOIN torrents.torrents torrent ON torrent.id=evidence.torrent_id
    CROSS JOIN LATERAL (
        SELECT coalesce(sum(greatest(0,extract(epoch FROM
            least(w.window_end,selection.ends_at,CASE WHEN torrent.state='disabled' THEN torrent.state_changed_at END)
            - greatest(w.window_start,selection.selected_at,torrent.published_at)))),0) AS seconds
        FROM selections selection WHERE selection.torrent_id=evidence.torrent_id
    ) covered
    WHERE w.status='complete' AND covered.seconds>0
    GROUP BY evidence.torrent_id
)
SELECT t.id,t.title,t.total_size_bytes,target.required_hours,target.selected_at,
       coalesce(credited.seconds,0),
       t.published_at IS NOT NULL AND coalesce(credited.seconds,0) >= target.required_hours::bigint*3600
FROM targets target JOIN torrents.torrents t ON t.id=target.torrent_id
LEFT JOIN credited USING (torrent_id)
ORDER BY t.id`

func selfSelectedRetentionCoverage(ctx context.Context, q workgroupQuerier, membershipID uuid.UUID, month, hourEnd time.Time) (expected, complete int, err error) {
	err = q.QueryRow(ctx, `
SELECT count(*), count(evidence.window_start)
FROM generate_series($2::timestamptz,$3::timestamptz - interval '1 hour',interval '1 hour') AS hour(window_start)
LEFT JOIN workgroups.retention_evidence_windows evidence
    ON evidence.window_start=hour.window_start AND evidence.status='complete'
WHERE EXISTS (
    SELECT 1 FROM workgroups.retention_selection_intervals choice
    JOIN torrents.torrents torrent ON torrent.id=choice.torrent_id
    WHERE choice.membership_id=$1 AND (choice.held_until IS NULL OR choice.held_until>$2)
      AND greatest(hour.window_start,choice.selected_at,torrent.published_at) <
          least(hour.window_start+interval '1 hour',choice.ends_at,
                CASE WHEN torrent.state='disabled' THEN torrent.state_changed_at END)
)`, membershipID, month, hourEnd).Scan(&expected, &complete)
	return expected, complete, err
}

type RetentionChoice struct {
	TorrentID   int64
	Title       string
	SizeBytes   int64
	Seeders     *int
	Remaining   int
	SelectionID *int64
	Available   bool
}

type RetentionChoices struct {
	Items         []RetentionChoice
	RequiredHours int
	SlotLimit     int
	MinimumCount  int64
	MinimumBytes  int64
}

func (service *Service) MyRetentionChoices(ctx context.Context, cookie string, torrentID int64, title string, limit, offset int) (RetentionChoices, error) {
	title = strings.TrimSpace(title)
	if !validPage(limit, offset) || torrentID < 0 || len([]rune(title)) > 80 {
		return RetentionChoices{}, ErrInput
	}
	session, err := service.authenticator.CurrentSession(ctx, cookie)
	if err != nil {
		return RetentionChoices{}, err
	}
	now := canonicalTime(service.now())
	if _, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionWorkgroupReadSelf, now); err != nil {
		return RetentionChoices{}, err
	}
	return service.repository.RetentionChoices(ctx, session.User.ID, torrentID, title, limit, offset, now)
}

func (service *Service) ChangeMyRetentionChoice(ctx context.Context, cookie, csrf string, torrentID, selectionID int64) error {
	if torrentID < 1 || selectionID < 0 {
		return ErrInput
	}
	session, err := service.authenticator.AuthenticateWrite(ctx, cookie, csrf)
	if err != nil {
		return err
	}
	now := canonicalTime(service.now())
	decision, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionWorkgroupReadSelf, now)
	if err != nil {
		return err
	}
	return service.repository.ChangeRetentionChoice(ctx, session.User.ID, torrentID, selectionID, decision.ID, now)
}

func (repository *PostgresRepository) RetentionChoices(ctx context.Context, userID uuid.UUID, torrentID int64, title string, limit, offset int, now time.Time) (RetentionChoices, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return RetentionChoices{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	memberID, err := activeRetentionMembership(ctx, tx, userID, "")
	if err != nil {
		return RetentionChoices{}, err
	}
	month := calendarMonthStart(now)
	policy, err := readPayrollPolicy(ctx, tx, GroupRetention, month)
	if err != nil {
		return RetentionChoices{}, err
	}
	if !policy.SelfSelected {
		return RetentionChoices{}, ErrRetentionTargetClosed
	}
	nextMonth := month.AddDate(0, 1, 0)
	nextLimit, err := reducedNextRetentionSlotLimit(ctx, tx, policy, nextMonth)
	if err != nil {
		return RetentionChoices{}, err
	}
	rows, err := tx.Query(ctx, `
WITH seats AS MATERIALIZED (
    SELECT torrent_id, count(DISTINCT membership_id) AS occupied,
           max(id) FILTER (WHERE membership_id=$1 AND ends_at IS NULL) AS selection_id,
           bool_or(membership_id=$1) AS owns_credit,
           count(DISTINCT membership_id) FILTER (WHERE held_until IS NULL OR held_until > $11) AS next_occupied,
           bool_or(membership_id=$1) FILTER (WHERE held_until IS NULL OR held_until > $11) AS owns_next_credit
    FROM workgroups.retention_selection_intervals
    WHERE selected_at <= $2 AND (held_until IS NULL OR held_until > $3)
    GROUP BY torrent_id
)
SELECT t.id,t.title,t.total_size_bytes,
       CASE WHEN swarm.observed_at >= $2::timestamptz - interval '45 minutes' THEN swarm.seeders END,
       greatest(0, CASE WHEN $12::integer = 0 THEN $4::integer-coalesce(seats.occupied,0)
                        ELSE least($4::integer-coalesce(seats.occupied,0), $12::integer-coalesce(seats.next_occupied,0))
                   END)::integer,
       seats.selection_id,
       t.state='published' AND t.id >= $5 AND ($6::bigint=0 OR t.id <= $6)
          AND (coalesce(seats.occupied,0)<$4 OR coalesce(seats.owns_credit,false))
          AND ($12=0 OR coalesce(seats.next_occupied,0)<$12 OR coalesce(seats.owns_next_credit,false))
FROM torrents.torrents t
LEFT JOIN seats ON seats.torrent_id=t.id
LEFT JOIN catalog.torrent_swarm_stats swarm ON swarm.torrent_id=t.id
WHERE ($7::bigint=0 OR t.id=$7) AND ($8::text='' OR strpos(lower(t.title),lower($8))>0)
  AND (seats.selection_id IS NOT NULL
       OR (t.state='published' AND t.id >= $5 AND ($6=0 OR t.id <= $6)))
ORDER BY (seats.selection_id IS NOT NULL) DESC, 7 DESC, 4 NULLS LAST,t.id DESC
LIMIT $9 OFFSET $10`, memberID, now, month, policy.RetentionSlots, policy.RetentionFirstID,
		policy.RetentionLastID, torrentID, title, limit, offset, nextMonth, nextLimit)
	if err != nil {
		return RetentionChoices{}, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[RetentionChoice])
	return RetentionChoices{Items: items, RequiredHours: policy.RetentionHours, SlotLimit: policy.RetentionSlots,
		MinimumCount: policy.MinimumCount, MinimumBytes: policy.MinimumBytes}, err
}

// Unreleased choices continue into the next month. An upcoming reduction
// must reserve enough seats for the members who already hold them.
func reducedNextRetentionSlotLimit(ctx context.Context, tx pgx.Tx, current PayrollPolicy, nextMonth time.Time) (int, error) {
	next, err := readPayrollPolicy(ctx, tx, GroupRetention, nextMonth)
	if err != nil {
		return 0, err
	}
	if next.SelfSelected && next.RetentionSlots < current.RetentionSlots {
		return next.RetentionSlots, nil
	}
	return 0, nil
}

func activeRetentionMembership(ctx context.Context, tx pgx.Tx, userID uuid.UUID, lock string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM workgroups.memberships
WHERE group_kind='retention' AND user_id=$1 AND status='active' `+lock, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = authz.ErrForbidden
	}
	return id, err
}

func (repository *PostgresRepository) ChangeRetentionChoice(ctx context.Context, userID uuid.UUID, torrentID, selectionID int64, decisionID uuid.UUID, now time.Time) error {
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('workgroup-payroll-policy',0))`); err != nil {
		return err
	}
	month := calendarMonthStart(now)
	policy, err := readPayrollPolicy(ctx, tx, GroupRetention, month)
	if err != nil {
		return err
	}
	if !policy.SelfSelected {
		return ErrRetentionTargetClosed
	}
	memberID, err := activeRetentionMembership(ctx, tx, userID, "FOR SHARE")
	if err != nil {
		return err
	}
	// Serializing on the torrent makes a full seat read and its write atomic,
	// including concurrent requests from different members.
	var state string
	if err := tx.QueryRow(ctx, `SELECT state FROM torrents.torrents WHERE id=$1 FOR UPDATE`, torrentID).Scan(&state); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRetentionTargetNotFound
		}
		return err
	}
	var existingID int64
	err = tx.QueryRow(ctx, `SELECT id FROM workgroups.retention_selection_intervals
WHERE membership_id=$1 AND torrent_id=$2 AND ends_at IS NULL`, memberID, torrentID).Scan(&existingID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if selectionID > 0 {
		if existingID != selectionID {
			return tx.Commit(ctx)
		}
		progress, err := readRetentionProgress(ctx, tx, memberID, userID, month, now, policy, torrentID)
		if err != nil {
			return err
		}
		var earnedHours *int
		if len(progress.Items) == 1 && progress.Items[0].Qualified {
			earnedHours = &progress.Items[0].RequiredHours
		}
		if _, err := tx.Exec(ctx, `UPDATE workgroups.retention_selections
SET released_at=greatest(selected_at,$2::timestamptz),release_decision_id=$3,
    keep_release_month=($4::integer IS NOT NULL),release_qualified_hours=$4
WHERE id=$1 AND released_at IS NULL`, existingID, now, decisionID, earnedHours); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if state != "published" || torrentID < policy.RetentionFirstID ||
		(policy.RetentionLastID != 0 && torrentID > policy.RetentionLastID) {
		return ErrRetentionTargetClosed
	}
	if existingID != 0 {
		return tx.Commit(ctx)
	}
	nextMonth := month.AddDate(0, 1, 0)
	nextLimit, err := reducedNextRetentionSlotLimit(ctx, tx, policy, nextMonth)
	if err != nil {
		return err
	}
	var occupied, nextOccupied int
	var ownsCredit, ownsNextCredit bool
	if err := tx.QueryRow(ctx, `SELECT count(DISTINCT membership_id),coalesce(bool_or(membership_id=$1),false),
       count(DISTINCT membership_id) FILTER (WHERE held_until IS NULL OR held_until > $4),
       coalesce(bool_or(membership_id=$1) FILTER (WHERE held_until IS NULL OR held_until > $4), false)
FROM workgroups.retention_selection_intervals
WHERE torrent_id=$2 AND (held_until IS NULL OR held_until > $3)`,
		memberID, torrentID, month, nextMonth).Scan(&occupied, &ownsCredit, &nextOccupied, &ownsNextCredit); err != nil {
		return err
	}
	if (occupied >= policy.RetentionSlots && !ownsCredit) || (nextLimit > 0 && nextOccupied >= nextLimit && !ownsNextCredit) {
		return ErrRetentionSeatsFull
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workgroups.retention_selections
(membership_id,torrent_id,selected_at,authorization_decision_id) VALUES ($1,$2,$3,$4)`,
		memberID, torrentID, now, decisionID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
