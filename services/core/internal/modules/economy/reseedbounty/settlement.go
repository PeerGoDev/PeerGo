package reseedbounty

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

type settlement struct {
	ID            uuid.UUID
	TorrentID     int64
	PublisherID   uuid.UUID
	Official      bool
	Amount        int64
	Fee           int64
	FeeMode       string
	RequiredHours int
	Window        time.Time
	Refund        bool
}

type evidence struct {
	UserID  uuid.UUID
	Active  bool
	Hours   int
	StartBy time.Time
	Seconds int64
}

func (r *Repository) SettleNext(ctx context.Context, now time.Time) (bool, error) {
	tx, err := r.beginWrite(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// 空闲作废优先执行，避免被悬赏结算长期挤在后面。
	cancelled, err := r.cancelIdleRescues(ctx, tx, now)
	if err != nil {
		return false, err
	}
	if cancelled {
		return true, tx.Commit(ctx)
	}
	var job settlement
	err = tx.QueryRow(ctx, `
WITH candidates AS (
    SELECT b.*, t.state<>'published' OR (b.accept_until<=$1 AND NOT EXISTS(
        SELECT 1 FROM economy.reseed_bounty_claims c WHERE c.bounty_id=b.id AND c.failed_at IS NULL
    )) AS refund
    FROM economy.reseed_bounties b JOIN torrents.torrents t ON t.id=b.torrent_id
    WHERE b.state='open'
)
SELECT id,torrent_id,publisher_id,channel='official',amount,fee,fee_mode,
       seeding_hours+continuation_days*24,next_window,refund
FROM candidates b WHERE refund OR (
    EXISTS (SELECT 1 FROM economy.reseed_bounty_claims c WHERE c.bounty_id=b.id AND c.failed_at IS NULL)
    AND EXISTS (SELECT 1 FROM economy.seeding_reward_evidence_windows w
                WHERE w.window_start=b.next_window AND w.status='complete' AND w.window_end<=$1)
) ORDER BY refund DESC,next_window,id LIMIT 1`, now).Scan(&job.ID, &job.TorrentID, &job.PublisherID,
		&job.Official, &job.Amount, &job.Fee, &job.FeeMode, &job.RequiredHours, &job.Window, &job.Refund)
	if errors.Is(err, pgx.ErrNoRows) {
		changed, err := r.settleRescue(ctx, tx, now)
		if err == nil && !changed {
			changed, err = r.measureSurvival(ctx, tx, now)
		}
		if err != nil {
			return false, err
		}
		return changed, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	if job.Refund {
		if err := r.close(ctx, tx, job, uuid.Nil, now); err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}

	rows, err := tx.Query(ctx, `
SELECT claim.user_id,member.status='active',claim.consecutive_hours,claim.start_by,
       coalesce((SELECT active_seconds FROM economy.seeding_reward_evidence_items_read
                 WHERE window_start=$2 AND user_id=claim.user_id AND torrent_id=$3),0) AS seconds
FROM economy.reseed_bounty_claims claim JOIN identity.users member ON member.id=claim.user_id
WHERE claim.bounty_id=$1 AND claim.failed_at IS NULL AND claim.starts_at<=$2
ORDER BY claim.accepted_at,claim.user_id`, job.ID, job.Window, job.TorrentID)
	if err != nil {
		return false, err
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[evidence])
	if err != nil {
		return false, err
	}
	end := job.Window.Add(time.Hour)
	for _, candidate := range members {
		// A complete evidence window proves an interruption. An incomplete or
		// missing window is never converted into a failure or a paid hour.
		full := candidate.Seconds >= 3600
		failed := !candidate.Active || (!full && (candidate.Hours > 0 || !end.Before(candidate.StartBy)))
		if !failed && full {
			candidate.Hours++
		}
		if !failed && candidate.Hours >= job.RequiredHours && candidate.UserID != job.PublisherID {
			// A self-claim is accepted on member bounties; relation checks
			// would otherwise match the publisher to itself by shared IP.
			related, err := relatedMembers(ctx, tx, job.PublisherID, candidate.UserID)
			if err != nil {
				return false, err
			}
			failed = related
		}
		if _, err := tx.Exec(ctx, `
UPDATE economy.reseed_bounty_claims SET consecutive_hours=$3,failed_at=CASE WHEN $4 THEN $5::timestamptz END
WHERE bounty_id=$1 AND user_id=$2`, job.ID, candidate.UserID, candidate.Hours, failed, end); err != nil {
			return false, err
		}
		if full && !failed {
			if _, err := tx.Exec(ctx, `UPDATE economy.reseed_bounties SET first_seeded_at=coalesce(first_seeded_at,$2::timestamptz) WHERE id=$1`, job.ID, job.Window); err != nil {
				return false, err
			}
		}
		if !failed && candidate.Hours >= job.RequiredHours {
			if err := r.close(ctx, tx, job, candidate.UserID, now); err != nil {
				return false, err
			}
			return true, tx.Commit(ctx)
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE economy.reseed_bounties SET next_window=$2 WHERE id=$1", job.ID, end); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (r *Repository) close(ctx context.Context, tx pgx.Tx, job settlement, winner uuid.UUID, now time.Time) error {
	reservedAmount, payout := amountsForMode(job.Amount, job.Fee, job.FeeMode)
	postings := []economy.PostingInput{{AccountID: escrowAccount, Amount: -reservedAmount}}
	var recipient = job.PublisherID
	var winnerColumn *uuid.UUID
	state, action, kind := "refunded", "refund", economy.TransactionReseedBountyRefund
	if winner == uuid.Nil {
		if job.Official {
			recipient = poolAccount
		}
		postings = append(postings, economy.PostingInput{AccountID: recipient, Amount: reservedAmount})
	} else {
		winnerColumn = &winner
		state, action, kind = "paid", "payout", economy.TransactionReseedBountyPayout
		postings = append(postings, economy.PostingInput{AccountID: winner, Amount: payout})
		if job.Fee > 0 {
			policy, err := readPolicy(ctx, tx)
			if err != nil {
				return err
			}
			balance, reserved, err := poolBalances(ctx, tx)
			if err != nil {
				return err
			}
			if job.Official {
				reserved -= reservedAmount
			}
			retained := min(job.Fee, max(0, policy.PoolMaximumMagic-balance-reserved))
			if retained > 0 {
				postings = append(postings, economy.PostingInput{AccountID: poolAccount, Amount: retained})
			}
			if spill := job.Fee - retained; spill > 0 {
				postings = append(postings, economy.PostingInput{AccountID: economy.FeeSinkAccountID(), Amount: spill})
			}
		}
	}
	receipt, err := r.transfer(ctx, tx, job.ID, action, kind, now, postings...)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE economy.reseed_bounties SET state=$2,closed_at=$3,winner_id=$4,closing_transaction_id=$5 WHERE id=$1`,
		job.ID, state, now, winnerColumn, receipt)
	return err
}

func (r *Repository) measureSurvival(ctx context.Context, tx pgx.Tx, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `
WITH due AS (
    SELECT bounty.id,torrent.state='published' AND coalesce(swarm.seeders>0,false) AS surviving
    FROM economy.reseed_bounties bounty
    JOIN torrents.torrents torrent ON torrent.id=bounty.torrent_id
    LEFT JOIN catalog.torrent_swarm_stats swarm ON swarm.torrent_id=bounty.torrent_id
    WHERE bounty.state='paid' AND bounty.survived IS NULL AND NOT bounty.excluded_from_trial
      AND $1>=bounty.first_seeded_at+make_interval(days=>bounty.survival_days)
      AND (torrent.state<>'published' OR (
          swarm.observed_at>=$1::timestamptz-interval '5 minutes'
          AND swarm.observed_at>=bounty.first_seeded_at+make_interval(days=>bounty.survival_days)
      ))
    ORDER BY bounty.first_seeded_at LIMIT 100
)
UPDATE economy.reseed_bounties bounty SET survived=due.surviving FROM due WHERE due.id=bounty.id`, now)
	return tag.RowsAffected() > 0, err
}

func Run(ctx context.Context, repository *Repository, logger *slog.Logger) error {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		for index := 0; index < 48 && ctx.Err() == nil; index++ {
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			processed, err := repository.SettleNext(attempt, time.Now().UTC())
			cancel()
			if err != nil && ctx.Err() == nil {
				logger.ErrorContext(ctx, "reseed bounty settlement failed", "error", err)
			}
			if err != nil || !processed {
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
