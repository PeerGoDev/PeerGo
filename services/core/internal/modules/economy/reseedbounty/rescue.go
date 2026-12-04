package reseedbounty

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

type Rescue struct {
	ID        uuid.UUID
	TorrentID int64
	Title     string
	Mine      bool
	ClaimedAt time.Time
	MonthEnd  time.Time
	SettledAt *time.Time
	Reward    int64
}

func (r *Repository) ListRescues(ctx context.Context, userID uuid.UUID, torrentIDs []int64, now time.Time) ([]Rescue, error) {
	rows, err := r.pool.Query(ctx, `
SELECT rescue.id,rescue.torrent_id,torrent.title,rescue.user_id=$1,rescue.claimed_at,rescue.month_end,
       rescue.settled_at,rescue.reward
FROM economy.zero_seed_rescues rescue JOIN torrents.torrents torrent ON torrent.id=rescue.torrent_id
WHERE (cardinality($2::bigint[])>0 AND rescue.torrent_id=ANY($2) AND rescue.month_start=$3)
   OR (coalesce(cardinality($2::bigint[]),0)=0 AND rescue.user_id=$1)
ORDER BY rescue.claimed_at DESC,rescue.id LIMIT 100`, userID, torrentIDs, rescueMonth(now))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Rescue])
}

func (r *Repository) ClaimRescue(ctx context.Context, torrentID int64, userID, decisionID uuid.UUID, now time.Time) error {
	if torrentID < 1 {
		return ErrInput
	}
	tx, err := r.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	month := rescueMonth(now)
	var claimant uuid.UUID
	err = tx.QueryRow(ctx, `SELECT user_id FROM economy.zero_seed_rescues WHERE month_start=$1 AND torrent_id=$2`, month, torrentID).Scan(&claimant)
	if err == nil {
		if claimant == userID {
			return tx.Commit(ctx)
		}
		return ErrRescueClaimed
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	policy, err := readPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if !policy.RescueEnabled {
		return ErrClosed
	}
	var allowed bool
	err = tx.QueryRow(ctx, `
SELECT torrent.state='published'
       AND swarm.observed_at >= $4::timestamptz-interval '5 minutes'
       AND swarm.observed_at >= torrent.state_changed_at AND (
           swarm.seeders=0 OR (swarm.seeders=1 AND EXISTS (
               SELECT 1 FROM economy.zero_seed_rescues previous
               WHERE previous.torrent_id=$1 AND previous.user_id=$2 AND previous.month_end=$3
           ) AND EXISTS (
               SELECT 1 FROM economy.seeding_reward_evidence_items_read proof
               WHERE proof.user_id=$2 AND proof.torrent_id=$1 AND proof.active_seconds=3600
                 AND proof.window_start=(SELECT max(window_start) FROM economy.seeding_reward_evidence_windows
                     WHERE status='complete' AND window_end BETWEEN $4::timestamptz-interval '3 hours' AND $4)
           ))
       )
FROM torrents.torrents torrent JOIN catalog.torrent_swarm_stats swarm ON swarm.torrent_id=torrent.id
WHERE torrent.id=$1 FOR SHARE OF torrent`, torrentID, userID, month, now).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed {
		return ErrRescueIneligible
	}
	if err != nil {
		return err
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM economy.zero_seed_rescues WHERE user_id=$1 AND month_start=$2`, userID, month).Scan(&count); err != nil {
		return err
	}
	if count >= policy.RescueMonthlyLimit {
		return ErrLimit
	}
	_, err = tx.Exec(ctx, `
INSERT INTO economy.zero_seed_rescues (id,torrent_id,user_id,month_start,month_end,claimed_at,starts_at,
  minimum_hours,first_days,first_magic,top_days,top_magic,decision_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, uuid.New(), torrentID, userID, month,
		month.AddDate(0, 1, 0), now, nextFullHour(now), policy.RescueMinimumHours,
		policy.RescueFirstDays, policy.RescueFirstMagic, policy.RescueTopDays, policy.RescueTopMagic, decisionID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

var (
	ErrRescueClaimed    = errors.New("another user holds this rescue this month")
	ErrRescueIneligible = errors.New("tracker does not confirm rescue eligibility")
)

func rescueMonth(now time.Time) time.Time {
	year, month, _ := now.UTC().Date()
	return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
}

func (r *Repository) settleRescue(ctx context.Context, tx pgx.Tx, now time.Time) (bool, error) {
	var id, userID uuid.UUID
	var reward int64
	err := tx.QueryRow(ctx, `
SELECT rescue.id,rescue.user_id,
       CASE WHEN proof.seconds<rescue.minimum_hours*3600
                 OR rescue.month_end<rescue.claimed_at+rescue.first_days*interval '24 hours' THEN 0
            WHEN rescue.month_end>=rescue.claimed_at+rescue.top_days*interval '24 hours' THEN rescue.top_magic
            ELSE rescue.first_magic END
FROM economy.zero_seed_rescues rescue
CROSS JOIN LATERAL (
    SELECT coalesce(sum(item.active_seconds),0)::bigint AS seconds,count(evidence_window.window_start) AS windows
    FROM economy.seeding_reward_evidence_windows evidence_window
    LEFT JOIN economy.seeding_reward_evidence_items_read item
      ON item.window_start=evidence_window.window_start AND item.user_id=rescue.user_id AND item.torrent_id=rescue.torrent_id
    WHERE evidence_window.status='complete' AND evidence_window.window_start>=rescue.starts_at AND evidence_window.window_start<rescue.month_end
) proof
WHERE rescue.settled_at IS NULL AND rescue.month_end<=$1 AND (
    rescue.month_end<rescue.claimed_at+rescue.first_days*interval '24 hours'
    OR proof.seconds>=rescue.minimum_hours*3600
    OR proof.windows=extract(epoch FROM rescue.month_end-rescue.starts_at)/3600
)
ORDER BY rescue.month_end,rescue.id LIMIT 1`, now).Scan(&id, &userID, &reward)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Month-end elapsed time and valid seeding are both required.
	var receipt *uuid.UUID
	if reward > 0 {
		receiptID, err := r.transfer(ctx, tx, id, "zero-seed-rescue", economy.TransactionReseedReward, now,
			economy.PostingInput{AccountID: economy.ReseedMintAccountID(), Amount: -reward},
			economy.PostingInput{AccountID: userID, Amount: reward})
		if err != nil {
			return false, err
		}
		receipt = &receiptID
	}
	_, err = tx.Exec(ctx, `UPDATE economy.zero_seed_rescues SET reward=$2,transaction_id=$3,settled_at=$4 WHERE id=$1`,
		id, reward, receipt, now)
	return err == nil, err
}
