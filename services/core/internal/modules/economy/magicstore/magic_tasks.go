package magicstore

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

// Growth tasks (成长任务): staff configure a list of tasks in the magic store
// settings. A member accepts a task, progress is counted from the acceptance
// moment, and the reward is credited through the ledger. Each task has a cycle:
// "once" tasks are permanently single-use, while "monthly" tasks reset on the
// first day of every site-local calendar month and can be claimed again. The
// period (site-local YYYY-MM for monthly, empty for once) is folded into the
// progress primary key, the ledger idempotency key and the transaction id, so
// each cycle is an independent, auditable claim.
const (
	magicTaskPolicy   = "magic-task-v1"
	magicTaskMonthFmt = "2006-01"
)

type taskProgressRow struct {
	acceptedAt    time.Time
	claimedAt     *time.Time
	claimedReward int64
}

// magicTaskPeriod returns the cycle key for a task. Monthly tasks use the
// site-local calendar month; one-time tasks use an empty key (permanent row).
// progressStart is the UTC instant from which bets count for monthly tasks:
// the first day of that month in site-local time.
func magicTaskPeriod(now time.Time, location *time.Location, cycle string) (period string, progressStart time.Time) {
	if location == nil {
		location = time.UTC
	}
	if cycle != TaskCycleMonthly {
		return "", time.Time{}
	}
	local := now.In(location)
	monthStart := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, location)
	return monthStart.Format(magicTaskMonthFmt), monthStart.UTC()
}

func magicTaskKey(userID uuid.UUID, code, period string) string {
	key := "magic-task:" + userID.String() + ":" + code
	if period != "" {
		key += ":" + period
	}
	return key
}

func findTaskDefinition(settings Settings, code string) (TaskDefinition, bool) {
	for _, task := range settings.Tasks {
		if task.Code == code {
			return task, true
		}
	}
	return TaskDefinition{}, false
}

// readMagicTaskMetric counts the member's qualifying activity since acceptedAt.
// For monthly tasks, progressStart is the first instant of the site-local
// month, so last month's bets never leak into this month's task. For one-time
// tasks progressStart is zero and counting begins at acceptance.
// sicbo_wins measures the current consecutive winning streak in settlement
// order: a loss immediately resets the streak to zero, so a member must win
// target bets in a row (without an intervening loss) to claim the reward.
func readMagicTaskMetric(ctx context.Context, tx pgx.Tx, userID uuid.UUID, metric string, acceptedAt, progressStart time.Time) (int64, error) {
	from := acceptedAt
	if !progressStart.IsZero() && progressStart.After(from) {
		from = progressStart
	}
	var query string
	switch metric {
	case TaskMetricSicboBets:
		query = `SELECT count(*)::bigint FROM economy.sicbo_bets WHERE user_id = $1 AND placed_at >= $2`
	case TaskMetricSicboStake:
		query = `SELECT COALESCE(sum(amount), 0)::bigint FROM economy.sicbo_bets WHERE user_id = $1 AND placed_at >= $2`
	case TaskMetricSicboWins:
		// Current consecutive winning streak among settled bets, in settlement
		// (round_number) order. Each loss increments the group key "losses", so
		// the last group (max losses) is the run since the most recent loss;
		// counting its wins gives the live streak, which is 0 if the most
		// recent settled bet lost. Unsettled bets (is_win IS NULL) are ignored.
		// A single loss resets progress to zero, so "连续中奖 5/10 次" requires
		// 5/10 wins in a row with no intervening loss.
		query = `
WITH seq AS (
  SELECT b.is_win,
         sum(CASE WHEN b.is_win = false THEN 1 ELSE 0 END)
           OVER (ORDER BY r.round_number, b.id ROWS UNBOUNDED PRECEDING) AS losses
  FROM economy.sicbo_bets b
  JOIN economy.sicbo_rounds r ON r.id = b.round_id
  WHERE b.user_id = $1 AND b.placed_at >= $2 AND b.is_win IS NOT NULL
)
SELECT COALESCE(count(*) FILTER (WHERE is_win), 0)::bigint
FROM seq
WHERE losses = (SELECT max(losses) FROM seq)`
	default:
		return 0, ErrInput
	}
	var progress int64
	if err := tx.QueryRow(ctx, query, userID, from).Scan(&progress); err != nil {
		return 0, fmt.Errorf("read magic task progress: %w", err)
	}
	return progress, nil
}

func readMagicTaskRows(ctx context.Context, tx pgx.Tx, userID uuid.UUID, period string) (map[string]taskProgressRow, error) {
	rows, err := tx.Query(ctx, `
SELECT task.task_code, task.accepted_at, task.claimed_at, COALESCE(entry.amount, 0)
FROM economy.magic_task_progress AS task
LEFT JOIN economy.magic_ledger_entries AS entry
  ON entry.transaction_id = task.reward_transaction_id AND entry.user_id = task.user_id
WHERE task.user_id = $1 AND task.period = $2`, userID, period)
	if err != nil {
		return nil, fmt.Errorf("list magic task progress: %w", err)
	}
	defer rows.Close()
	result := make(map[string]taskProgressRow)
	for rows.Next() {
		var code string
		var row taskProgressRow
		if err := rows.Scan(&code, &row.acceptedAt, &row.claimedAt, &row.claimedReward); err != nil {
			return nil, fmt.Errorf("scan magic task progress: %w", err)
		}
		result[code] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("finish magic task progress: %w", err)
	}
	return result, nil
}

func taskState(row taskProgressRow, progress, target int64) string {
	switch {
	case row.claimedAt != nil:
		return MagicTaskCompleted
	case progress >= target:
		return MagicTaskClaimable
	default:
		return MagicTaskInProgress
	}
}

// readMagicTasks builds the member's task list for the overview: every task
// defined in the settings, with live progress for the tasks they accepted.
func readMagicTasks(ctx context.Context, tx pgx.Tx, userID uuid.UUID, settings Settings, now time.Time, location *time.Location) ([]MagicTaskProgress, error) {
	result := make([]MagicTaskProgress, 0, len(settings.Tasks))
	if len(settings.Tasks) == 0 {
		return result, nil
	}
	// Load progress rows for every distinct cycle in the configuration.
	rowsByPeriod := make(map[string]map[string]taskProgressRow)
	for _, def := range settings.Tasks {
		period, _ := magicTaskPeriod(now, location, def.Cycle)
		if _, loaded := rowsByPeriod[period]; loaded {
			continue
		}
		rows, err := readMagicTaskRows(ctx, tx, userID, period)
		if err != nil {
			return nil, err
		}
		rowsByPeriod[period] = rows
	}
	for _, def := range settings.Tasks {
		period, progressStart := magicTaskPeriod(now, location, def.Cycle)
		item := MagicTaskProgress{
			Code: def.Code, Icon: def.Icon, Title: def.Title, Description: def.Description,
			Metric: def.Metric, Target: def.Target, Reward: def.Reward, State: MagicTaskAvailable,
			Cycle: def.Cycle,
		}
		if row, ok := rowsByPeriod[period][def.Code]; ok {
			if row.claimedAt != nil {
				item.Progress, item.State, item.Reward = def.Target, MagicTaskCompleted, row.claimedReward
				result = append(result, item)
				continue
			}
			progress, err := readMagicTaskMetric(ctx, tx, userID, def.Metric, row.acceptedAt, progressStart)
			if err != nil {
				return nil, err
			}
			if progress > def.Target {
				progress = def.Target
			}
			item.Progress = progress
			item.State = taskState(row, progress, def.Target)
		}
		result = append(result, item)
	}
	return result, nil
}

// AcceptMagicTask starts counting progress for one task. Accepting twice is a
// no-op that returns the current state.
func (repository *PostgresRepository) AcceptMagicTask(ctx context.Context, userID uuid.UUID, code string, now time.Time) (MagicTaskReceipt, error) {
	if userID == uuid.Nil || now.IsZero() || code == "" {
		return MagicTaskReceipt{}, ErrInput
	}
	now = now.UTC().Truncate(time.Microsecond)

	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("begin accept magic task: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	settings, _, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	if !settings.GamesEnabled || !settings.Sicbo.Enabled {
		return MagicTaskReceipt{}, ErrGameDisabled
	}
	def, found := findTaskDefinition(settings, code)
	if !found {
		return MagicTaskReceipt{}, ErrMagicTaskNotFound
	}
	period, progressStart := magicTaskPeriod(now, settings.location(), def.Cycle)
	key := magicTaskKey(userID, code, period)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("lock magic task: %w", err)
	}

	tag, err := tx.Exec(ctx, `
INSERT INTO economy.magic_task_progress (user_id, task_code, period, accepted_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, task_code, period) DO NOTHING`, userID, code, period, now)
	if err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("accept magic task: %w", err)
	}

	rows, err := readMagicTaskRows(ctx, tx, userID, period)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	row := rows[code]
	progress, err := readMagicTaskMetric(ctx, tx, userID, def.Metric, row.acceptedAt, progressStart)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	if progress > def.Target {
		progress = def.Target
	}
	state := taskState(row, progress, def.Target)
	if state == MagicTaskCompleted {
		progress = def.Target
		def.Reward = row.claimedReward
	}
	balance, err := memberBalance(ctx, tx, userID)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("commit accept magic task: %w", err)
	}
	return MagicTaskReceipt{
		Code: code, State: state, Progress: progress, Target: def.Target, Reward: def.Reward,
		BalanceAfter: balance, Replayed: tag.RowsAffected() == 0,
	}, nil
}

// ClaimMagicTask credits the reward of a completed task exactly once. The
// ledger idempotency key makes concurrent or repeated claims safe replays.
func (repository *PostgresRepository) ClaimMagicTask(ctx context.Context, userID uuid.UUID, code string, now time.Time) (MagicTaskReceipt, error) {
	if userID == uuid.Nil || now.IsZero() || code == "" {
		return MagicTaskReceipt{}, ErrInput
	}
	now = now.UTC().Truncate(time.Microsecond)

	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("begin claim magic task: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	settings, _, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	def, found := findTaskDefinition(settings, code)
	if !found {
		return MagicTaskReceipt{}, ErrMagicTaskNotFound
	}
	period, progressStart := magicTaskPeriod(now, settings.location(), def.Cycle)
	key := magicTaskKey(userID, code, period)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("lock magic task: %w", err)
	}

	rows, err := readMagicTaskRows(ctx, tx, userID, period)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	row, accepted := rows[code]
	if !accepted {
		return MagicTaskReceipt{}, ErrMagicTaskNotAccepted
	}
	if row.claimedAt != nil {
		balance, err := memberBalance(ctx, tx, userID)
		if err != nil {
			return MagicTaskReceipt{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return MagicTaskReceipt{}, fmt.Errorf("commit magic task replay: %w", err)
		}
		return MagicTaskReceipt{
			Code: code, State: MagicTaskCompleted, Progress: def.Target, Target: def.Target,
			Reward: row.claimedReward, BalanceAfter: balance, Replayed: true,
		}, nil
	}

	if !settings.GamesEnabled || !settings.Sicbo.Enabled {
		return MagicTaskReceipt{}, ErrGameDisabled
	}
	progress, err := readMagicTaskMetric(ctx, tx, userID, def.Metric, row.acceptedAt, progressStart)
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	if progress < def.Target {
		return MagicTaskReceipt{}, ErrMagicTaskIncomplete
	}

	transactionID := uuid.NewSHA1(sicboNamespace, []byte("task:"+userID.String()+":"+code+":"+period))
	payload, err := payloadDigest(struct {
		TaskID string `json:"task_id"`
		UserID string `json:"user_id"`
		Code   string `json:"code"`
		Period string `json:"period"`
		Reward int64  `json:"reward"`
	}{transactionID.String(), userID.String(), code, period, def.Reward})
	if err != nil {
		return MagicTaskReceipt{}, err
	}
	transaction, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID:   transactionID,
		TransactionType: economy.TransactionMagicTaskReward,
		IdempotencyKey:  key,
		SourceReference: "magic-task:" + code + ":" + compactUUID(userID) + ":" + period,
		PolicyRevision:  magicTaskPolicy,
		PayloadSHA256:   payload,
		OccurredAt:      now,
		RecordedAt:      now,
		Postings: []economy.PostingInput{
			{AccountID: userID, Amount: def.Reward},
			{AccountID: economy.MagicGameHouseID(), Amount: -def.Reward},
		},
	})
	if err != nil {
		return MagicTaskReceipt{}, classifyLedgerError(err)
	}
	if _, err := tx.Exec(ctx, `
UPDATE economy.magic_task_progress SET claimed_at = $4, reward_transaction_id = $5
WHERE user_id = $1 AND task_code = $2 AND period = $3`, userID, code, period, now, transactionID); err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("complete magic task: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return MagicTaskReceipt{}, fmt.Errorf("commit magic task claim: %w", err)
	}
	return MagicTaskReceipt{
		Code: code, State: MagicTaskCompleted, Progress: def.Target, Target: def.Target,
		Reward: def.Reward, BalanceAfter: balanceOf(transaction, userID), Replayed: false,
	}, nil
}
