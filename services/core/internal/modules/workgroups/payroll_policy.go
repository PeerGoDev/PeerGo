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
)

type PayrollTerms struct {
	Amount       int64
	MinimumCount int64
	MinimumBytes int64
}

type PayrollPolicy struct {
	PayrollTerms
	ID             int64
	Group          GroupKind
	EffectiveMonth time.Time
	ConfiguredBy   uuid.UUID
	DecisionID     uuid.UUID
}

const payrollPolicyLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('workgroup-payroll-policy', 0))`

func validPayrollTerms(group GroupKind, terms PayrollTerms) bool {
	if !validGroupKind(group) || terms.Amount < 0 || terms.Amount > 1_000_000 ||
		terms.MinimumCount < 0 || terms.MinimumCount > 100_000 || terms.MinimumBytes < 0 {
		return false
	}
	if group == GroupRetention {
		return terms.Amount == 0 || terms.MinimumCount > 0
	}
	return terms.MinimumCount == 0 && terms.MinimumBytes == 0
}

func (service *Service) StaffPayrollPolicy(ctx context.Context, actor authz.StaffActor, group GroupKind, period string) (PayrollPolicy, error) {
	now := canonicalTime(service.now())
	month, err := parseWorkgroupMonth(period, now)
	if err != nil || !validGroupKind(group) {
		return PayrollPolicy{}, ErrInput
	}
	if _, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionWorkgroupManageRead, authz.SiteScope(), now, "workgroup-payroll-policy"); err != nil {
		return PayrollPolicy{}, err
	}
	return service.repository.PayrollPolicy(ctx, group, month)
}

func (service *Service) SaveStaffPayrollPolicy(ctx context.Context, actor authz.StaffActor, group GroupKind, terms PayrollTerms) (PayrollPolicy, error) {
	if !validPayrollTerms(group, terms) {
		return PayrollPolicy{}, ErrInput
	}
	now := canonicalTime(service.now())
	decision, err := authz.AuthorizeStaffAction(ctx, service.authorizer, actor, authz.ActionWorkgroupPayrollIssue, authz.SiteScope(), now, "workgroup-payroll-policy")
	if err != nil {
		return PayrollPolicy{}, err
	}
	return service.repository.SavePayrollPolicy(ctx, group, terms, actor.Subject.ID, decision.ID, now)
}

func (repository *PostgresRepository) PayrollPolicy(ctx context.Context, group GroupKind, month time.Time) (PayrollPolicy, error) {
	return readPayrollPolicy(ctx, repository.pool, group, month)
}

func readPayrollPolicy(ctx context.Context, querier workgroupQuerier, group GroupKind, month time.Time) (PayrollPolicy, error) {
	policy := PayrollPolicy{Group: group}
	err := querier.QueryRow(ctx, `
SELECT id, effective_month, amount, minimum_count, minimum_bytes, configured_by, authorization_decision_id
FROM workgroups.payroll_policies
WHERE group_kind = $1 AND effective_month <= $2
ORDER BY effective_month DESC, id DESC
LIMIT 1`, group, month).Scan(&policy.ID, &policy.EffectiveMonth, &policy.Amount, &policy.MinimumCount,
		&policy.MinimumBytes, &policy.ConfiguredBy, &policy.DecisionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return policy, nil
	}
	policy.EffectiveMonth = policy.EffectiveMonth.UTC()
	return policy, err
}

func (repository *PostgresRepository) SavePayrollPolicy(ctx context.Context, group GroupKind, terms PayrollTerms, actorID, decisionID uuid.UUID, now time.Time) (PayrollPolicy, error) {
	policy := PayrollPolicy{Group: group, EffectiveMonth: calendarMonthStart(now), PayrollTerms: terms,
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
	if current.ID > 0 && current.PayrollTerms == terms {
		return current, tx.Commit(ctx)
	}
	err = tx.QueryRow(ctx, `
INSERT INTO workgroups.payroll_policies (
    group_kind, effective_month, amount, minimum_count, minimum_bytes, configured_by, authorization_decision_id, configured_at
)
SELECT $1, $2, $3, $4, $5, $6, $7, $8
WHERE date_trunc('month', clock_timestamp() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' = $2::timestamptz
RETURNING id`, group, policy.EffectiveMonth, terms.Amount, terms.MinimumCount, terms.MinimumBytes,
		actorID, decisionID, now).Scan(&policy.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PayrollPolicy{}, ErrInput
	}
	if err != nil {
		return PayrollPolicy{}, err
	}
	return policy, tx.Commit(ctx)
}
