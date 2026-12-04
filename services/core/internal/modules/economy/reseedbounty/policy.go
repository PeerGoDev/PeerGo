package reseedbounty

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

type SuggestedAmount struct {
	UpperGiB int   `json:"upper_gib"`
	Minimum  int64 `json:"minimum"`
	Maximum  int64 `json:"maximum"`
}

type Policy struct {
	Enabled                 bool              `json:"enabled"`
	SeedingHours            int               `json:"seeding_hours"`
	ContinuationDays        int               `json:"continuation_days"`
	AcceptanceDays          int               `json:"acceptance_days"`
	FeePercent              int               `json:"fee_percent"`
	MaximumMagic            int64             `json:"maximum_magic"`
	PublishPerWeek          int               `json:"publish_per_week"`
	AcceptPerMonth          int               `json:"accept_per_month"`
	PoolInitialMagic        int64             `json:"pool_initial_magic"`
	PoolMaximumMagic        int64             `json:"pool_maximum_magic"`
	TrialMonths             int               `json:"trial_months"`
	SurvivalDays            int               `json:"survival_days"`
	TargetPoolMagic         int64             `json:"target_pool_magic"`
	TargetCompletionPercent int               `json:"target_completion_percent"`
	TargetSurvivalPercent   int               `json:"target_survival_percent"`
	RescueEnabled           bool              `json:"rescue_enabled"`
	RescueMonthlyLimit      int               `json:"rescue_monthly_limit"`
	RescueMinimumHours      int               `json:"rescue_minimum_hours"`
	RescueFirstDays         int               `json:"rescue_first_days"`
	RescueFirstMagic        int64             `json:"rescue_first_magic"`
	RescueTopDays           int               `json:"rescue_top_days"`
	RescueTopMagic          int64             `json:"rescue_top_magic"`
	SuggestedAmounts        []SuggestedAmount `json:"suggested_amounts"`
}

func (p Policy) valid() bool {
	if p.SeedingHours < 1 || p.SeedingHours > 365*24 || p.ContinuationDays < 0 || p.ContinuationDays > 365 ||
		p.AcceptanceDays < 1 || p.AcceptanceDays > 365 ||
		p.FeePercent < 0 || p.FeePercent > 99 || p.MaximumMagic < 1 || p.MaximumMagic > 1_000_000_000 ||
		p.PublishPerWeek < 1 || p.PublishPerWeek > 1_000_000 || p.AcceptPerMonth < 1 || p.AcceptPerMonth > 1_000_000 ||
		p.PoolMaximumMagic < 1 || p.PoolMaximumMagic > 1_000_000_000_000 || p.PoolInitialMagic < 0 || p.PoolInitialMagic > p.PoolMaximumMagic ||
		p.TrialMonths < 1 || p.TrialMonths > 120 || p.SurvivalDays < 1 || p.SurvivalDays > 365 ||
		p.TargetPoolMagic < 0 || p.TargetPoolMagic > p.PoolMaximumMagic ||
		p.TargetCompletionPercent < 0 || p.TargetCompletionPercent > 100 || p.TargetSurvivalPercent < 0 || p.TargetSurvivalPercent > 100 ||
		p.RescueMonthlyLimit < 1 || p.RescueMonthlyLimit > 1000 || p.RescueMinimumHours < 1 || p.RescueMinimumHours > 31*24 ||
		p.RescueFirstDays < 1 || p.RescueFirstDays >= p.RescueTopDays || p.RescueTopDays > 31 ||
		p.RescueFirstMagic < 1 || p.RescueFirstMagic >= p.RescueTopMagic || p.RescueTopMagic > 1_000_000_000 ||
		len(p.SuggestedAmounts) != 4 {
		return false
	}
	previous := 0
	for index, band := range p.SuggestedAmounts {
		if band.Minimum < 1 || band.Maximum < band.Minimum || band.Maximum > p.MaximumMagic {
			return false
		}
		if index == len(p.SuggestedAmounts)-1 {
			return band.UpperGiB == 0
		}
		if band.UpperGiB <= previous || band.UpperGiB > 1_000_000 {
			return false
		}
		previous = band.UpperGiB
	}
	return true
}

type policyReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readPolicy(ctx context.Context, db policyReader) (Policy, error) {
	var policy Policy
	err := db.QueryRow(ctx, "SELECT document FROM economy.reseed_bounty_settings WHERE singleton").Scan(&policy)
	return policy, err
}

func (r *Repository) Policy(ctx context.Context) (Policy, error) { return readPolicy(ctx, r.pool) }

type Administration struct {
	Policy            Policy     `json:"policy"`
	PoolBalance       int64      `json:"pool_balance"`
	PoolReserved      int64      `json:"pool_reserved"`
	PoolInitialized   bool       `json:"pool_initialized"`
	TrialStartedAt    *time.Time `json:"trial_started_at,omitempty"`
	TrialEndsAt       *time.Time `json:"trial_ends_at,omitempty"`
	Evaluated         int        `json:"evaluated"`
	Accepted          int        `json:"accepted"`
	Completed         int        `json:"completed"`
	SurvivalEvaluated int        `json:"survival_evaluated"`
	Surviving         int        `json:"surviving"`
}

func (r *Repository) Administration(ctx context.Context) (Administration, error) {
	var result Administration
	err := r.pool.QueryRow(ctx, `
SELECT settings.document,account.balance,settings.pool_initialized,settings.trial_started_at,
    settings.trial_started_at + make_interval(months=>(settings.document->>'trial_months')::integer),
    coalesce((SELECT sum(amount+fee)::bigint FROM economy.reseed_bounties WHERE channel='official' AND state='open'),0),
    count(bounty.id) FILTER (WHERE bounty.state<>'open'),
    count(bounty.id) FILTER (WHERE EXISTS (SELECT 1 FROM economy.reseed_bounty_claims WHERE bounty_id=bounty.id)),
    count(bounty.id) FILTER (WHERE bounty.state='paid'),
    count(bounty.id) FILTER (WHERE bounty.survived IS NOT NULL),
    count(bounty.id) FILTER (WHERE bounty.survived)
FROM economy.reseed_bounty_settings settings
JOIN economy.magic_accounts account ON account.id=$1
LEFT JOIN economy.reseed_bounties bounty ON NOT bounty.excluded_from_trial
    AND bounty.created_at>=settings.trial_started_at
    AND bounty.created_at<settings.trial_started_at+make_interval(months=>(settings.document->>'trial_months')::integer)
WHERE settings.singleton
GROUP BY settings.singleton,account.balance`, poolAccount).Scan(&result.Policy, &result.PoolBalance, &result.PoolInitialized,
		&result.TrialStartedAt, &result.TrialEndsAt, &result.PoolReserved, &result.Evaluated, &result.Accepted,
		&result.Completed, &result.SurvivalEvaluated, &result.Surviving)
	return result, err
}

func (r *Repository) SavePolicy(ctx context.Context, input Policy, actorID, decisionID uuid.UUID, now time.Time) error {
	if !input.valid() {
		return ErrInput
	}
	tx, err := r.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var old Policy
	var initialized bool
	if err := tx.QueryRow(ctx, "SELECT document,pool_initialized FROM economy.reseed_bounty_settings WHERE singleton").Scan(&old, &initialized); err != nil {
		return err
	}
	if initialized && old.PoolInitialMagic != input.PoolInitialMagic {
		return ErrInput
	}
	balance, reserved, err := poolBalances(ctx, tx)
	if err != nil {
		return err
	}
	if reserved > input.PoolMaximumMagic {
		return ErrPool
	}
	if input.Enabled && !initialized && input.PoolInitialMagic > 0 {
		if _, err := r.transfer(ctx, tx, ledgerNamespace, "initialize", economy.TransactionReseedBountyFund, now,
			economy.PostingInput{AccountID: economy.ReseedMintAccountID(), Amount: -input.PoolInitialMagic},
			economy.PostingInput{AccountID: poolAccount, Amount: input.PoolInitialMagic}); err != nil {
			return err
		}
		balance += input.PoolInitialMagic
	}
	if excess := balance + reserved - input.PoolMaximumMagic; excess > 0 {
		if _, err := r.transfer(ctx, tx, uuid.New(), "cap", economy.TransactionReseedBountyPayout, now,
			economy.PostingInput{AccountID: poolAccount, Amount: -excess},
			economy.PostingInput{AccountID: economy.FeeSinkAccountID(), Amount: excess}); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
UPDATE economy.reseed_bounty_settings SET document=$1,pool_initialized=pool_initialized OR $2,
trial_started_at=CASE WHEN $2 THEN coalesce(trial_started_at,$3::timestamptz) ELSE trial_started_at END WHERE singleton`, input, input.Enabled, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO economy.reseed_bounty_settings_log (actor_id,decision_id,before_document,after_document,changed_at)
VALUES($1,$2,$3,$4,$5)`, actorID, decisionID, old, input, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func poolBalances(ctx context.Context, tx pgx.Tx) (balance, reserved int64, err error) {
	err = tx.QueryRow(ctx, `SELECT balance,coalesce((SELECT sum(amount+fee)::bigint FROM economy.reseed_bounties
WHERE channel='official' AND state='open'),0) FROM economy.magic_accounts WHERE id=$1`, poolAccount).Scan(&balance, &reserved)
	return
}
