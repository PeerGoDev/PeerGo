package workgroups

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const payrollPollInterval = 5 * time.Minute
const payrollEvidenceRetry = 15 * time.Minute

type payrollJob struct {
	Group        GroupKind
	Month        time.Time
	MembershipID uuid.UUID
}

type PayrollBatch struct {
	Queued      int64
	Paid        int
	Pending     int
	BelowTarget int
}

// Capture the policy for each closed month once. Revisions for a later month
// never change the jobs that are waiting for evidence in an earlier month.
const enqueuePayrollCyclesSQL = `
WITH first_policy AS (
    SELECT group_kind, min(effective_month) AS first_month
    FROM workgroups.payroll_policies
    WHERE amount > 0
    GROUP BY group_kind
), months AS (
    SELECT first_policy.group_kind, calendar.month_start AT TIME ZONE 'UTC' AS period_starts_at
    FROM first_policy
    CROSS JOIN LATERAL generate_series(
        first_policy.first_month AT TIME ZONE 'UTC',
        ($1::timestamptz AT TIME ZONE 'UTC') - interval '1 month',
        interval '1 month'
    ) AS calendar(month_start)
), new_cycles AS (
    INSERT INTO workgroups.payroll_cycles (group_kind, period_starts_at, policy_id)
    SELECT months.group_kind, months.period_starts_at, policy.id
    FROM months
    CROSS JOIN LATERAL (
        SELECT id, amount FROM workgroups.payroll_policies
        WHERE group_kind = months.group_kind AND effective_month <= months.period_starts_at
        ORDER BY effective_month DESC, id DESC LIMIT 1
    ) AS policy
    WHERE policy.amount > 0
    ON CONFLICT (group_kind, period_starts_at) DO NOTHING
    RETURNING group_kind, period_starts_at
)
INSERT INTO workgroups.payroll_jobs (group_kind, period_starts_at, membership_id, check_after)
SELECT cycle.group_kind, cycle.period_starts_at, member.id, $2::timestamptz
FROM new_cycles AS cycle
JOIN workgroups.memberships AS member ON member.group_kind = cycle.group_kind
WHERE (
    (SELECT change.to_status
     FROM workgroups.membership_transitions AS change
     WHERE change.membership_id = member.id AND change.occurred_at <= cycle.period_starts_at
     ORDER BY change.occurred_at DESC, change.state_version DESC, change.id DESC
     LIMIT 1) = 'active'
    OR EXISTS (
        SELECT 1 FROM workgroups.membership_transitions AS change
        WHERE change.membership_id = member.id AND change.to_status = 'active'
          AND change.occurred_at > cycle.period_starts_at
          AND change.occurred_at < ((cycle.period_starts_at AT TIME ZONE 'UTC') + interval '1 month') AT TIME ZONE 'UTC'
    )
)
AND NOT EXISTS (
    SELECT 1 FROM workgroups.payroll_payments AS payment
    WHERE payment.group_kind = cycle.group_kind AND payment.user_id = member.user_id
      AND payment.period_starts_at = cycle.period_starts_at
)`

func (repository *PostgresRepository) enqueuePayrollCycles(ctx context.Context, now time.Time) (int64, error) {
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, payrollPolicyLockSQL); err != nil {
		return 0, err
	}
	result, err := tx.Exec(ctx, enqueuePayrollCyclesSQL, calendarMonthStart(now), now)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), tx.Commit(ctx)
}

func (repository *PostgresRepository) SettlePayrollBatch(ctx context.Context, now time.Time, limit int) (PayrollBatch, error) {
	if limit < 1 || limit > MaximumContributionEnforcementBatch {
		return PayrollBatch{}, ErrInput
	}
	now = canonicalTime(now)
	queued, err := repository.enqueuePayrollCycles(ctx, now)
	if err != nil {
		return PayrollBatch{}, fmt.Errorf("queue automatic workgroup payroll: %w", err)
	}
	batch := PayrollBatch{Queued: queued}
	rows, err := repository.pool.Query(ctx, `
SELECT group_kind, period_starts_at, membership_id FROM workgroups.payroll_jobs
WHERE state IN ('queued', 'pending_evidence') AND check_after <= $1
ORDER BY check_after, period_starts_at, group_kind, membership_id LIMIT $2`, now, limit)
	if err != nil {
		return batch, err
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[payrollJob])
	if err != nil {
		return batch, err
	}
	var failures []error
	for _, job := range jobs {
		job.Month = job.Month.UTC()
		state, err := repository.settlePayrollJob(ctx, job, now)
		if err != nil {
			failures = append(failures, fmt.Errorf("settle %s payroll for %s/%s: %w", job.Group, job.Month.Format("2006-01"), job.MembershipID, err))
			if _, retryErr := repository.pool.Exec(ctx, `
UPDATE workgroups.payroll_jobs SET check_after = $4
WHERE group_kind = $1 AND period_starts_at = $2 AND membership_id = $3
  AND state IN ('queued', 'pending_evidence') AND check_after <= $5`,
				job.Group, job.Month, job.MembershipID, now.Add(payrollEvidenceRetry), now); retryErr != nil {
				failures = append(failures, retryErr)
			}
			continue
		}
		switch state {
		case "paid":
			batch.Paid++
		case "pending_evidence":
			batch.Pending++
		case "below_target":
			batch.BelowTarget++
		}
	}
	return batch, errors.Join(failures...)
}

func (repository *PostgresRepository) settlePayrollJob(ctx context.Context, job payrollJob, now time.Time) (string, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	policy := PayrollPolicy{Group: job.Group}
	err = tx.QueryRow(ctx, `
SELECT policy.id, policy.amount, policy.minimum_count, policy.minimum_bytes, policy.configured_by, policy.authorization_decision_id,
       policy.retention_hours, policy.retention_slots, policy.retention_first_id, policy.retention_last_id
FROM workgroups.payroll_jobs AS job
JOIN workgroups.payroll_cycles AS cycle USING (group_kind, period_starts_at)
JOIN workgroups.payroll_policies AS policy ON policy.id = cycle.policy_id
WHERE job.group_kind = $1 AND job.period_starts_at = $2 AND job.membership_id = $3
  AND job.state IN ('queued', 'pending_evidence') AND job.check_after <= $4
FOR UPDATE OF job SKIP LOCKED`, job.Group, job.Month, job.MembershipID, now).
		Scan(&policy.ID, &policy.Amount, &policy.MinimumCount, &policy.MinimumBytes, &policy.ConfiguredBy, &policy.DecisionID,
			&policy.RetentionHours, &policy.RetentionSlots, &policy.RetentionFirstID, &policy.RetentionLastID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if policy.Amount <= 0 || !job.Month.Before(calendarMonthStart(now)) {
		return "", ErrInput
	}
	if err := applyRetentionTerms(ctx, tx, job.Month, &policy); err != nil {
		return "", err
	}
	input := PayrollInput{Group: job.Group, Month: job.Month, MembershipID: job.MembershipID}
	key, err := lockPayrollPayment(ctx, tx, input)
	if err != nil {
		return "", err
	}
	preview, payload, err := repository.payrollPreview(ctx, tx, input, policy, now)
	if err != nil {
		return "", err
	}
	state := preview.State
	if state == "eligible" {
		if _, err := repository.recordPayroll(ctx, tx, key, preview, payload, policy.ConfiguredBy, policy.DecisionID, &policy.ID, now); err != nil {
			return "", err
		}
		state = "paid"
	}
	if _, err := tx.Exec(ctx, `
UPDATE workgroups.payroll_jobs SET state = $4, check_after = $5
WHERE group_kind = $1 AND period_starts_at = $2 AND membership_id = $3`,
		job.Group, job.Month, job.MembershipID, state, now.Add(payrollEvidenceRetry)); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return state, nil
}

func RunPayrollSettlement(ctx context.Context, repository *PostgresRepository, limit int, logger *slog.Logger) error {
	ticker := time.NewTicker(payrollPollInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		batch, err := repository.SettlePayrollBatch(ctx, time.Now(), limit)
		if err != nil && ctx.Err() == nil {
			logger.Error("automatic workgroup payroll failed", "error", err)
		}
		if batch.Queued > 0 || batch.Paid > 0 || batch.BelowTarget > 0 {
			logger.Info("automatic workgroup payroll processed", "queued", batch.Queued,
				"paid", batch.Paid, "pending", batch.Pending, "below_target", batch.BelowTarget)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
