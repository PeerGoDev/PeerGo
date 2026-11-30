package workgroups

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

var (
	ErrPayrollAutomatic    = errors.New("workgroup payroll is configured for automatic settlement")
	ErrPayrollPolicyPaused = errors.New("workgroup payroll is paused for this month")
	ErrPayrollMonthClosed  = errors.New("workgroup payroll month is already closed")
	ErrRetentionSlotsInUse = errors.New("active retention selections exceed the requested slot limit")
)

type PayrollTerms struct {
	Amount           int64
	MinimumCount     int64
	MinimumBytes     int64
	RetentionHours   int
	RetentionSlots   int
	RetentionFirstID int64
	RetentionLastID  int64
}

type PayrollPolicy struct {
	PayrollTerms
	ID             int64
	Group          GroupKind
	EffectiveMonth time.Time
	ConfiguredBy   uuid.UUID
	DecisionID     uuid.UUID
	SelfSelected   bool
}

const payrollPolicyLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('workgroup-payroll-policy', 0))`

func validPayrollTerms(group GroupKind, terms PayrollTerms) bool {
	if !validGroupKind(group) || terms.Amount < 0 || terms.Amount > 1_000_000 ||
		terms.MinimumCount < 0 || terms.MinimumCount > 100_000 || terms.MinimumBytes < 0 {
		return false
	}
	if group == GroupRetention {
		return (terms.Amount == 0 || terms.MinimumCount > 0) &&
			terms.RetentionHours >= 0 && terms.RetentionHours <= 744 &&
			terms.RetentionSlots >= 0 && terms.RetentionSlots <= 20 &&
			terms.RetentionFirstID >= 0 && terms.RetentionLastID >= 0 &&
			(terms.RetentionLastID == 0 || terms.RetentionLastID >= terms.RetentionFirstID)
	}
	return terms.MinimumCount == 0 && terms.MinimumBytes == 0 &&
		terms.RetentionHours == 0 && terms.RetentionSlots == 0 &&
		terms.RetentionFirstID == 0 && terms.RetentionLastID == 0
}

const defaultRetentionHours = 168
const defaultRetentionSlots = 2
const defaultRetentionBytes int64 = 3105 * 1073741824

func retentionSelectionOpen(ctx context.Context, q workgroupQuerier, month time.Time) (bool, error) {
	var open bool
	err := q.QueryRow(ctx, `SELECT $1::timestamptz >= (date_trunc('month', opened_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
FROM workgroups.retention_selection_opening WHERE singleton`, month).Scan(&open)
	return open, err
}

func applyRetentionTerms(ctx context.Context, q workgroupQuerier, month time.Time, policy *PayrollPolicy) error {
	if policy.Group != GroupRetention {
		return nil
	}
	open, err := retentionSelectionOpen(ctx, q, month)
	if err != nil || !open {
		return err
	}
	policy.SelfSelected = true
	if policy.RetentionHours == 0 {
		policy.RetentionHours = defaultRetentionHours
		policy.RetentionSlots = defaultRetentionSlots
		policy.MinimumCount = max(1, policy.MinimumCount)
		if policy.MinimumBytes == 0 {
			policy.MinimumBytes = defaultRetentionBytes
		}
	}
	return nil
}

func (service *Service) StaffPayrollPolicy(ctx context.Context, actor authz.StaffActor, group GroupKind, period string) (PayrollPolicy, error) {
	now := canonicalTime(service.now())
	month, err := parsePayrollPolicyMonth(period, now)
	if err != nil || !validGroupKind(group) {
		return PayrollPolicy{}, ErrInput
	}
	if _, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionWorkgroupManageRead, authz.SiteScope(), now, "workgroup-payroll-policy"); err != nil {
		return PayrollPolicy{}, err
	}
	return service.repository.PayrollPolicy(ctx, group, month)
}

func (service *Service) SaveStaffPayrollPolicy(ctx context.Context, actor authz.StaffActor, group GroupKind, period string, terms PayrollTerms) (PayrollPolicy, error) {
	if !validPayrollTerms(group, terms) {
		return PayrollPolicy{}, ErrInput
	}
	now := canonicalTime(service.now())
	month, err := parsePayrollPolicyMonth(period, now)
	if err != nil {
		return PayrollPolicy{}, err
	}
	if month.Before(calendarMonthStart(now)) {
		return PayrollPolicy{}, ErrPayrollMonthClosed
	}
	decision, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionWorkgroupPayrollIssue, authz.SiteScope(), now, "workgroup-payroll-policy")
	if err != nil {
		return PayrollPolicy{}, err
	}
	return service.repository.SavePayrollPolicy(ctx, group, terms, actor.Subject.ID, decision.ID, now, month)
}

func parsePayrollPolicyMonth(period string, now time.Time) (time.Time, error) {
	current := calendarMonthStart(now)
	if period == "" {
		return current, nil
	}
	return parseWorkgroupMonth(period, current.AddDate(0, 1, 0))
}

func (repository *PostgresRepository) PayrollPolicy(ctx context.Context, group GroupKind, month time.Time) (PayrollPolicy, error) {
	return readPayrollPolicy(ctx, repository.pool, group, month)
}

func readPayrollPolicy(ctx context.Context, querier workgroupQuerier, group GroupKind, month time.Time) (PayrollPolicy, error) {
	policy := PayrollPolicy{Group: group}
	err := querier.QueryRow(ctx, `
SELECT id, effective_month, amount, minimum_count, minimum_bytes, configured_by, authorization_decision_id,
       retention_hours, retention_slots, retention_first_id, retention_last_id
FROM workgroups.payroll_policies
WHERE group_kind = $1 AND effective_month <= $2
ORDER BY effective_month DESC, id DESC
LIMIT 1`, group, month).Scan(&policy.ID, &policy.EffectiveMonth, &policy.Amount, &policy.MinimumCount,
		&policy.MinimumBytes, &policy.ConfiguredBy, &policy.DecisionID,
		&policy.RetentionHours, &policy.RetentionSlots, &policy.RetentionFirstID, &policy.RetentionLastID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return policy, err
	}
	policy.EffectiveMonth = policy.EffectiveMonth.UTC()
	err = applyRetentionTerms(ctx, querier, month, &policy)
	return policy, err
}

func (repository *PostgresRepository) SavePayrollPolicy(ctx context.Context, group GroupKind, terms PayrollTerms, actorID, decisionID uuid.UUID, now, month time.Time) (PayrollPolicy, error) {
	policy := PayrollPolicy{Group: group, EffectiveMonth: month, PayrollTerms: terms,
		ConfiguredBy: actorID, DecisionID: decisionID}
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return PayrollPolicy{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, payrollPolicyLockSQL); err != nil {
		return PayrollPolicy{}, err
	}
	current, err := readPayrollPolicy(ctx, tx, group, policy.EffectiveMonth)
	if err != nil {
		return PayrollPolicy{}, err
	}
	if current.SelfSelected {
		policy.SelfSelected = true
		terms.MinimumCount = max(1, terms.MinimumCount)
		if terms.RetentionHours == 0 {
			terms.RetentionHours = current.RetentionHours
		}
		if terms.RetentionSlots == 0 {
			terms.RetentionSlots = current.RetentionSlots
		}
		policy.PayrollTerms = terms
		if terms.RetentionSlots < current.RetentionSlots {
			var occupied bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workgroups.retention_selection_intervals
WHERE held_until IS NULL OR held_until > $1 GROUP BY torrent_id HAVING count(DISTINCT membership_id) > $2)`,
				policy.EffectiveMonth, terms.RetentionSlots).Scan(&occupied); err != nil {
				return PayrollPolicy{}, err
			}
			if occupied {
				return PayrollPolicy{}, ErrRetentionSlotsInUse
			}
		}
	}
	if current.ID > 0 && current.EffectiveMonth.Equal(month) && current.PayrollTerms == terms {
		return current, tx.Commit(ctx)
	}
	err = tx.QueryRow(ctx, `
INSERT INTO workgroups.payroll_policies (
    group_kind, effective_month, amount, minimum_count, minimum_bytes, configured_by, authorization_decision_id, configured_at,
    retention_hours, retention_slots, retention_first_id, retention_last_id
)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
FROM (SELECT date_trunc('month', clock_timestamp() AT TIME ZONE 'UTC') AS month_start) AS boundary
WHERE $2::timestamptz IN (
    boundary.month_start AT TIME ZONE 'UTC',
    (boundary.month_start + interval '1 month') AT TIME ZONE 'UTC'
)
RETURNING id`, group, policy.EffectiveMonth, terms.Amount, terms.MinimumCount, terms.MinimumBytes,
		actorID, decisionID, now, terms.RetentionHours, terms.RetentionSlots, terms.RetentionFirstID, terms.RetentionLastID).Scan(&policy.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PayrollPolicy{}, ErrPayrollMonthClosed
	}
	if err != nil {
		return PayrollPolicy{}, err
	}
	return policy, tx.Commit(ctx)
}
