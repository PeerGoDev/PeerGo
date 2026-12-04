package workgroups

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/contracts/go/trackeroperationsv1"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

var ErrRetentionTrackerUnavailable = errors.New("retention Tracker activity is unavailable")

type RetentionPeerReader interface {
	ActivePeersByUser(context.Context, string, int) (trackeroperationsv1.UserActivePeerPage, error)
}

type RetentionImportFullSeed struct {
	TorrentID int64
	Title     string
}

type RetentionImportResult struct {
	Claimed          int
	AlreadyClaimed   int
	OutsidePolicy    int
	AtCapacity       []RetentionImportFullSeed
	TrackerTruncated bool
	SeedingCount     *int
	SeedingBytes     *int64
}

func (service *Service) ImportMyRetentionChoices(ctx context.Context, cookie, csrf string) (RetentionImportResult, error) {
	session, err := service.authenticator.AuthenticateWrite(ctx, cookie, csrf)
	if err != nil {
		return RetentionImportResult{}, err
	}
	now := canonicalTime(service.now())
	decision, err := authz.AuthorizeWebSelfAction(ctx, service.authorizer, session.User.ID, authz.ActionWorkgroupReadSelf, now)
	if err != nil {
		return RetentionImportResult{}, err
	}
	if service.retentionPeers == nil {
		return RetentionImportResult{}, ErrRetentionTrackerUnavailable
	}
	peers, err := service.retentionPeers.ActivePeersByUser(ctx, session.User.ID.String(), trackeroperationsv1.MaxUserActivePeerLimit)
	if err != nil {
		return RetentionImportResult{}, fmt.Errorf("%w: %v", ErrRetentionTrackerUnavailable, err)
	}
	torrentIDs := make([]int64, 0, len(peers.Items))
	for _, peer := range peers.Items {
		if peer.Left == 0 {
			torrentIDs = append(torrentIDs, peer.TorrentID)
		}
	}
	slices.Sort(torrentIDs)
	result, err := service.repository.ImportRetentionChoices(ctx, session.User.ID, slices.Compact(torrentIDs), decision.ID, now)
	result.TrackerTruncated = peers.Truncated
	if err == nil && service.seedingTotals != nil {
		userID := session.User.ID.String()
		if totals, totalErr := service.seedingTotals.SeedingTotals(ctx, []string{userID}); totalErr == nil {
			if total, found := totals[userID]; found {
				result.SeedingCount, result.SeedingBytes = &total.Count, &total.Bytes
			}
		}
	}
	return result, err
}

func (repository *PostgresRepository) ImportRetentionChoices(ctx context.Context, userID uuid.UUID, torrentIDs []int64, decisionID uuid.UUID, now time.Time) (RetentionImportResult, error) {
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return RetentionImportResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('workgroup-payroll-policy',0))`); err != nil {
		return RetentionImportResult{}, err
	}
	month := calendarMonthStart(now)
	policy, err := readPayrollPolicy(ctx, tx, GroupRetention, month)
	if err != nil {
		return RetentionImportResult{}, err
	}
	if !policy.SelfSelected {
		return RetentionImportResult{}, ErrRetentionTargetClosed
	}
	memberID, err := activeRetentionMembership(ctx, tx, userID, "FOR SHARE")
	if err != nil {
		return RetentionImportResult{}, err
	}
	if len(torrentIDs) == 0 {
		return RetentionImportResult{}, tx.Commit(ctx)
	}
	nextMonth := month.AddDate(0, 1, 0)
	nextLimit, err := reducedNextRetentionSlotLimit(ctx, tx, policy, nextMonth)
	if err != nil {
		return RetentionImportResult{}, err
	}

	// Use the same row locks as individual claims. Read seats in a separate
	// statement so concurrent claims committed while waiting are visible.
	lockedRows, err := tx.Query(ctx, `SELECT id FROM torrents.torrents
WHERE id=ANY($1::bigint[]) ORDER BY id FOR UPDATE`, torrentIDs)
	if err != nil {
		return RetentionImportResult{}, err
	}
	lockedIDs, err := pgx.CollectRows(lockedRows, pgx.RowTo[int64])
	if err != nil {
		return RetentionImportResult{}, err
	}
	result := RetentionImportResult{OutsidePolicy: len(torrentIDs) - len(lockedIDs)}
	rows, err := tx.Query(ctx, `
WITH seats AS (
    SELECT torrent_id, count(DISTINCT membership_id) AS occupied,
           bool_or(membership_id=$2 AND ends_at IS NULL) AS already_claimed,
           bool_or(membership_id=$2) AS owns_credit,
           count(DISTINCT membership_id) FILTER (WHERE held_until IS NULL OR held_until>$4) AS next_occupied,
           coalesce(bool_or(membership_id=$2) FILTER (WHERE held_until IS NULL OR held_until>$4), false) AS owns_next_credit
    FROM workgroups.retention_selection_intervals
    WHERE torrent_id=ANY($1::bigint[]) AND (held_until IS NULL OR held_until>$3)
    GROUP BY torrent_id
), candidates AS (
    SELECT torrent.id, torrent.title, CASE
      WHEN seats.already_claimed THEN 'already_claimed'
      WHEN torrent.state<>'published' OR torrent.id<$7 OR ($8::bigint<>0 AND torrent.id>$8) THEN 'outside_policy'
      WHEN (seats.occupied >= $5 AND NOT seats.owns_credit)
        OR ($6::integer>0 AND seats.next_occupied >= $6 AND NOT seats.owns_next_credit) THEN 'full'
      ELSE 'claim'
      END AS outcome
    FROM torrents.torrents torrent
    LEFT JOIN seats ON seats.torrent_id=torrent.id
    WHERE torrent.id=ANY($1::bigint[])
), claimed AS (
    INSERT INTO workgroups.retention_selections (membership_id,torrent_id,selected_at,authorization_decision_id)
    SELECT $2,id,$9,$10 FROM candidates WHERE outcome='claim'
    RETURNING torrent_id
)
SELECT id,title,CASE WHEN claimed.torrent_id IS NOT NULL THEN 'claimed' ELSE outcome END
FROM candidates LEFT JOIN claimed ON claimed.torrent_id=candidates.id ORDER BY id`,
		lockedIDs, memberID, month, nextMonth, policy.RetentionSlots, nextLimit,
		policy.RetentionFirstID, policy.RetentionLastID, now, decisionID)
	if err != nil {
		return RetentionImportResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var seed RetentionImportFullSeed
		var outcome string
		if err := rows.Scan(&seed.TorrentID, &seed.Title, &outcome); err != nil {
			return RetentionImportResult{}, err
		}
		switch outcome {
		case "claimed":
			result.Claimed++
		case "already_claimed":
			result.AlreadyClaimed++
		case "full":
			result.AtCapacity = append(result.AtCapacity, seed)
		case "outside_policy":
			result.OutsidePolicy++
		}
	}
	if err := rows.Err(); err != nil {
		return RetentionImportResult{}, err
	}
	return result, tx.Commit(ctx)
}
