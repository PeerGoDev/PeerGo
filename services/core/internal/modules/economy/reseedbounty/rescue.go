package reseedbounty

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

// Rescue 是一条 0 种救援认领。窗口从认领时刻起算，到 MonthEnd 结算。
type Rescue struct {
	ID           uuid.UUID
	TorrentID    int64
	Title        string
	Mine         bool
	ClaimedAt    time.Time
	MonthEnd     time.Time
	SettledAt    *time.Time
	Reward       int64
	CancelledAt  *time.Time
	CancelReason *string
	WindowDays   int
	FirstHours   int
	TopHours     int
	// ClaimantName 是认领人的显示名，仅用于在 0 种救援列表里说明名额被谁占用。
	// 放在结构体末尾，配合 ListRescues 的按位置扫描。
	ClaimantName string
}

func (r *Repository) ListRescues(ctx context.Context, userID uuid.UUID, torrentIDs []int64, now time.Time) ([]Rescue, error) {
	rows, err := r.pool.Query(ctx, `
SELECT rescue.id,rescue.torrent_id,torrent.title,rescue.user_id=$1,rescue.claimed_at,rescue.month_end,
       rescue.settled_at,rescue.reward,rescue.cancelled_at,rescue.cancel_reason,
       rescue.window_days,rescue.first_hours,rescue.top_hours,
       coalesce(nullif(claimant.display_name,''),claimant.username,'其他用户')
FROM economy.zero_seed_rescues rescue JOIN torrents.torrents torrent ON torrent.id=rescue.torrent_id
JOIN identity.users claimant ON claimant.id=rescue.user_id
WHERE (cardinality($2::bigint[])>0 AND rescue.torrent_id=ANY($2) AND rescue.claimed_at>=$3::timestamptz-interval '30 days')
   OR (coalesce(cardinality($2::bigint[]),0)=0 AND rescue.user_id=$1)
ORDER BY rescue.claimed_at DESC,rescue.id LIMIT 100`, userID, torrentIDs, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Rescue])
}

// ClaimRescue 认领一颗 0 做种种子的救援。同一颗种子同时只允许一条活跃认领，
// 窗口结束后可以开启新窗口；被判定空闲作废后本人 30 天内不能重新认领该种子。
func (r *Repository) ClaimRescue(ctx context.Context, torrentID int64, userID, decisionID uuid.UUID, now time.Time) error {
	if torrentID < 1 {
		return ErrInput
	}
	tx, err := r.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	policy, err := readPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if !policy.RescueEnabled {
		return ErrClosed
	}

	var activeClaimant uuid.UUID
	err = tx.QueryRow(ctx, `
SELECT user_id FROM economy.zero_seed_rescues
WHERE torrent_id=$1 AND settled_at IS NULL AND cancelled_at IS NULL`, torrentID).Scan(&activeClaimant)
	if err == nil {
		if activeClaimant == userID {
			return tx.Commit(ctx)
		}
		return ErrRescueClaimed
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	// 同种子有进行中的补种悬赏时不允许认领，避免同一份做种领两份奖励。
	var openBounty bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM economy.reseed_bounties
WHERE torrent_id=$1 AND state='open')`, torrentID).Scan(&openBounty); err != nil {
		return err
	}
	if openBounty {
		return ErrRescueBountyConflict
	}

	var cancels int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM economy.zero_seed_rescues
WHERE user_id=$1 AND cancelled_at IS NOT NULL AND cancelled_at>=$2`,
		userID, now.AddDate(0, 0, -30)).Scan(&cancels); err != nil {
		return err
	}
	if policy.RescueBanAfterCancels > 0 && cancels >= policy.RescueBanAfterCancels {
		return ErrRescueBanned
	}

	var recentCancel bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM economy.zero_seed_rescues
WHERE torrent_id=$1 AND user_id=$2 AND cancelled_at IS NOT NULL AND cancelled_at>=$3)`,
		torrentID, userID, now.AddDate(0, 0, -30)).Scan(&recentCancel); err != nil {
		return err
	}
	if recentCancel {
		return ErrRescueCancelled
	}

	var allowed bool
	err = tx.QueryRow(ctx, `
SELECT torrent.state='published'
       AND swarm.observed_at >= $3::timestamptz-interval '5 minutes'
       AND swarm.observed_at >= torrent.state_changed_at
       AND (swarm.seeders=0 OR (swarm.seeders=1 AND EXISTS (
               SELECT 1 FROM economy.zero_seed_rescues previous
               WHERE previous.torrent_id=$1 AND previous.user_id=$2 AND previous.settled_at IS NOT NULL
           )))
FROM torrents.torrents torrent JOIN catalog.torrent_swarm_stats swarm ON swarm.torrent_id=torrent.id
WHERE torrent.id=$1 FOR SHARE OF torrent`, torrentID, userID, now).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed {
		return ErrRescueIneligible
	}
	if err != nil {
		return err
	}
	// 每月额度默认取全局策略，保种组等角色或指定用户可用覆盖表放宽；
	// 多个覆盖同时命中时取最宽松的一档，未命中时回退到全局值。
	var monthlyLimit int
	if err := tx.QueryRow(ctx, `
SELECT coalesce(max(override.monthly_limit), $3::int)
FROM economy.reseed_rescue_quota_overrides override
WHERE override.user_id=$1
   OR (override.role_id IS NOT NULL AND EXISTS (
       SELECT 1 FROM authz.grants grant_row
       WHERE grant_row.subject_id=$1 AND grant_row.role_id=override.role_id
         AND grant_row.revoked_at IS NULL
         AND grant_row.valid_from<=$2 AND grant_row.valid_until>$2))`,
		userID, now, policy.RescueMonthlyLimit).Scan(&monthlyLimit); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM economy.zero_seed_rescues
WHERE user_id=$1 AND claimed_at>=$2 AND cancelled_at IS NULL`,
		userID, now.AddDate(0, 0, -30)).Scan(&count); err != nil {
		return err
	}
	if count >= monthlyLimit {
		return ErrLimit
	}
	windowEnd := now.AddDate(0, 0, policy.RescueWindowDays)
	// rule_version=2 标记新任务：窗口与档位全部来自创建时的后台设置快照。
	// 升级前的存量认领保留 rule_version=1，结算走各自的创建时规则。
	_, err = tx.Exec(ctx, `
INSERT INTO economy.zero_seed_rescues (id,torrent_id,user_id,month_start,month_end,claimed_at,starts_at,
  first_magic,top_magic,decision_id,window_days,first_hours,top_hours,rule_version,minimum_hours,first_days,top_days)
-- 旧版门槛列仅为兼容存量而保留；新任务（rule_version=2）不读取它们，
-- 这里写入历史默认值以满足 NOT NULL 约束。
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,2,280,14,21)`, uuid.New(), torrentID, userID, rescueMonth(now),
		windowEnd, now, nextFullHour(now), policy.RescueFirstMagic, policy.RescueTopMagic, decisionID,
		policy.RescueWindowDays, policy.RescueFirstHours, policy.RescueTopHours)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

var (
	ErrRescueClaimed        = errors.New("another user holds this rescue")
	ErrRescueIneligible     = errors.New("tracker does not confirm rescue eligibility")
	ErrRescueBountyConflict = errors.New("torrent has an open bounty")
	ErrRescueCancelled      = errors.New("rescue was cancelled for this user recently")
	ErrRescueBanned         = errors.New("too many cancelled rescues")
)

func rescueMonth(now time.Time) time.Time {
	year, month, _ := now.UTC().Date()
	return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
}

// cancelIdleRescues 把「认领后宽限期内完全没有做种证据」的记录作废，退还名额。
func (r *Repository) cancelIdleRescues(ctx context.Context, tx pgx.Tx, now time.Time) (bool, error) {
	policy, err := readPolicy(ctx, tx)
	if err != nil {
		return false, err
	}
	// 只受宽限期约束：即使管理员关闭了新认领，已认领的空闲任务仍要作废，
	// 否则名额会被永久占用、本人也永远等不到结果。
	if policy.RescueIdleGraceHours < 1 {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `
WITH idle AS (
    SELECT rescue.id
    FROM economy.zero_seed_rescues rescue
    WHERE rescue.rule_version = 2 AND rescue.settled_at IS NULL AND rescue.cancelled_at IS NULL
      AND rescue.starts_at + make_interval(hours => $2::int) <= $1::timestamptz
      -- Tracker 证据窗仍在补录或缺失时先等待重试：只有宽限期内每小时的
      -- 证据窗都已 complete，才能把「没有做种证据」判定为空闲作废。
      AND (
          SELECT count(*) FROM economy.seeding_reward_evidence_windows pending
          WHERE pending.status='complete'
            AND pending.window_start>=rescue.starts_at
            AND pending.window_start<rescue.starts_at + make_interval(hours => $2::int)
      ) = $2::int
      AND NOT EXISTS (
          SELECT 1
          FROM economy.seeding_reward_evidence_windows evidence_window
          JOIN economy.seeding_reward_evidence_items_read item
            ON item.window_start=evidence_window.window_start
           AND item.user_id=rescue.user_id AND item.torrent_id=rescue.torrent_id
          WHERE evidence_window.status='complete'
            AND item.active_seconds>0
            AND evidence_window.window_start>=rescue.starts_at
            AND evidence_window.window_start<rescue.month_end
      )
    ORDER BY rescue.starts_at,rescue.id
    LIMIT 20
)
UPDATE economy.zero_seed_rescues rescue
SET cancelled_at=$1::timestamptz,cancel_reason='idle'
FROM idle WHERE rescue.id=idle.id`, now, policy.RescueIdleGraceHours)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	// 作废必须让本人知道：认领资格被禁 30 天，否则用户只会看到「认领按钮点了没反应」。
	if _, err := tx.Exec(ctx, `
INSERT INTO community.zero_seed_rescue_notifications (rescue_id,recipient_user_id,kind,created_at)
SELECT rescue.id,rescue.user_id,'zero_seed_rescue_cancelled',$1::timestamptz
FROM economy.zero_seed_rescues rescue
WHERE rescue.cancelled_at=$1::timestamptz AND rescue.cancel_reason='idle'
ON CONFLICT (rescue_id,recipient_user_id,kind) DO NOTHING`, now); err != nil {
		return false, err
	}
	return true, nil
}

// settleRescue 结算到期窗口：按累计有效做种小时决定档位，只看时长不看日历。
func (r *Repository) settleRescue(ctx context.Context, tx pgx.Tx, now time.Time) (bool, error) {
	var id, userID uuid.UUID
	var reward int64
	err := tx.QueryRow(ctx, `
SELECT rescue.id,rescue.user_id,
       CASE WHEN rescue.rule_version=1 THEN
                -- 旧版任务按创建时的自然月末与按天门槛结算
                CASE WHEN proof.seconds<rescue.minimum_hours*3600
                          OR rescue.month_end<rescue.claimed_at+rescue.first_days*interval '24 hours' THEN 0
                     WHEN rescue.month_end>=rescue.claimed_at+rescue.top_days*interval '24 hours' THEN rescue.top_magic
                     ELSE rescue.first_magic END
            ELSE
                -- 新任务按创建时快照的累计小时分档结算
                CASE WHEN proof.seconds<rescue.first_hours*3600 THEN 0
                     WHEN proof.seconds>=rescue.top_hours*3600 THEN rescue.top_magic
                     ELSE rescue.first_magic END
       END
FROM economy.zero_seed_rescues rescue
CROSS JOIN LATERAL (
    SELECT coalesce(sum(item.active_seconds),0)::bigint AS seconds,
           count(evidence_window.window_start)::bigint AS windows
    FROM economy.seeding_reward_evidence_windows evidence_window
    LEFT JOIN economy.seeding_reward_evidence_items_read item
      ON item.window_start=evidence_window.window_start AND item.user_id=rescue.user_id AND item.torrent_id=rescue.torrent_id
    WHERE evidence_window.status='complete' AND evidence_window.window_start>=rescue.starts_at AND evidence_window.window_start<rescue.month_end
) proof
CROSS JOIN LATERAL (
    -- 应到证据窗按整点边界统一计算：第一个整点 >= starts_at，最后一个整点 < month_end。
    -- 非整点认领时 month_end-starts_at 是 575.5 小时，直接与整数窗数比较会永远不等，
    -- 导致证据齐全的未达标任务无法结案。
    SELECT greatest(0::bigint,
        (extract(epoch FROM (
            date_trunc('hour', rescue.month_end - interval '1 microsecond')
            - date_trunc('hour', rescue.starts_at + interval '59 minutes')
        )) / 3600)::bigint + 1
    ) AS expected_windows
) expectation
WHERE rescue.settled_at IS NULL AND rescue.cancelled_at IS NULL AND rescue.month_end<=$1
  -- Tracker 明确标记补录中的窗口一律等待重试（新旧任务都适用）。
  AND NOT EXISTS (
      SELECT 1 FROM economy.seeding_reward_evidence_windows pending
      WHERE pending.status<>'complete'
        AND pending.window_start>=rescue.starts_at
        AND pending.window_start<rescue.month_end
  )
  -- 新任务必须所有应到窗口齐全：尚未生成的窗口补齐后可能达到更高档，
  -- 不能提前按首档结清；未达标但证据齐全时同样正常结案（0 魔力）。
  -- 存量任务沿用创建时的自然月末与按天门槛规则，不强制窗口齐全。
  AND (
      (rescue.rule_version=2 AND proof.windows=expectation.expected_windows)
      OR (rescue.rule_version=1 AND (
          rescue.month_end<rescue.claimed_at+rescue.first_days*interval '24 hours'
          OR proof.seconds>=rescue.minimum_hours*3600
          OR proof.windows=expectation.expected_windows
      ))
  )
ORDER BY rescue.month_end,rescue.id LIMIT 1`, now).Scan(&id, &userID, &reward)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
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
	if err != nil {
		return false, err
	}
	// 结算无条件通知：0 魔力时用户更需要知道「任务结束了、为什么没达标」。
	if _, err := tx.Exec(ctx, `
INSERT INTO community.zero_seed_rescue_notifications (rescue_id,recipient_user_id,kind,created_at)
VALUES ($1,$2,'zero_seed_rescue_settled',$3)
ON CONFLICT (rescue_id,recipient_user_id,kind) DO NOTHING`, id, userID, now); err != nil {
		return false, err
	}
	return true, nil
}
