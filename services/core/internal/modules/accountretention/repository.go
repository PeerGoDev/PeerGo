package accountretention

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
)

const policyFields = `version, enabled_since, reminder_days, penalty_days, daily_magic,
    disable_at_zero, protection_price, protection_days`

// A re-enabled account starts a fresh period even before the member signs in.
const inactiveSinceSQL = `greatest($1::timestamptz, u.created_at, a.last_active_at,
    CASE WHEN s.disabled_version < u.administration_version THEN u.updated_at END)`

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Repository struct {
	pool   *pgxpool.Pool
	ledger *economy.PostgresRepository
}

func NewRepository(pool *pgxpool.Pool) (*Repository, error) {
	ledger, err := economy.NewPostgresRepository(pool)
	if err != nil {
		return nil, err
	}
	return &Repository{pool: pool, ledger: ledger}, nil
}

func scanPolicy(row pgx.Row) (Policy, error) {
	var p Policy
	err := row.Scan(&p.Version, &p.EnabledSince, &p.ReminderDays, &p.PenaltyDays, &p.DailyMagic,
		&p.DisableAtZero, &p.ProtectionPrice, &p.ProtectionDays)
	p.Enabled = p.EnabledSince != nil
	return p, err
}

func readPolicy(ctx context.Context, q querier, lock string) (Policy, error) {
	return scanPolicy(q.QueryRow(ctx, `SELECT `+policyFields+` FROM identity.account_retention_policy
WHERE singleton `+lock))
}

func (repo *Repository) updatePolicy(ctx context.Context, actorID, decisionID uuid.UUID, version int64, input PolicyInput, now time.Time) (Policy, error) {
	policy, err := scanPolicy(repo.pool.QueryRow(ctx, `
UPDATE identity.account_retention_policy
SET version = version + 1, enabled_since = CASE WHEN $2 THEN coalesce(enabled_since, $9) END,
    reminder_days=$3, penalty_days=$4, daily_magic=$5, disable_at_zero=$6, protection_price=$7,
    protection_days=$8, updated_at=$9, changed_by=$10, authorization_decision_id=$11
WHERE singleton AND version=$1
RETURNING `+policyFields, version, input.Enabled, input.ReminderDays, input.PenaltyDays, input.DailyMagic,
		input.DisableAtZero, input.ProtectionPrice, input.ProtectionDays, now, actorID, decisionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrConflict
	}
	return policy, err
}

type account struct {
	active         bool
	since          time.Time
	lastActiveAt   *time.Time
	protectedUntil *time.Time
	lastPenaltyAt  *time.Time
	balance        int64
}

func readAccount(ctx context.Context, q querier, policy Policy, userID uuid.UUID) (account, error) {
	var a account
	err := q.QueryRow(ctx, `
SELECT u.status='active', `+inactiveSinceSQL+`, a.last_active_at, s.protected_until, s.last_penalty_at,
       coalesce(m.balance,0)
FROM identity.users u
LEFT JOIN identity.user_activity a ON a.user_id=u.id
LEFT JOIN identity.account_retention_state s ON s.user_id=u.id
LEFT JOIN economy.magic_accounts m ON m.user_id=u.id
WHERE u.id=$2`, policy.EnabledSince, userID).Scan(&a.active, &a.since, &a.lastActiveAt,
		&a.protectedUntil, &a.lastPenaltyAt, &a.balance)
	return a, err
}

func (a account) status(p Policy, now time.Time) Status {
	status := Status{Policy: p, LastActiveAt: a.lastActiveAt, Balance: a.balance}
	if a.protectedUntil != nil && a.protectedUntil.After(now) {
		status.ProtectedUntil = a.protectedUntil
	}
	if p.Enabled {
		reminder := a.since.Add(time.Duration(p.ReminderDays) * retentionDay)
		penalty := a.since.Add(time.Duration(p.PenaltyDays) * retentionDay)
		if a.lastPenaltyAt != nil {
			penalty = maxTime(penalty, a.lastPenaltyAt.Add(retentionDay))
		}
		if status.ProtectedUntil != nil {
			penalty = maxTime(penalty, *status.ProtectedUntil)
		}
		status.ReminderAt, status.NextPenaltyAt = &reminder, &penalty
	}
	return status
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func lockActiveAccount(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (bool, error) {
	var active bool
	err := tx.QueryRow(ctx, `SELECT status='active' FROM identity.users WHERE id=$1 FOR UPDATE`, userID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return active, err
}

func (repo *Repository) buyProtection(ctx context.Context, userID, requestID uuid.UUID, version int64, now time.Time) (time.Time, error) {
	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	policy, err := readPolicy(ctx, tx, "FOR SHARE")
	if err != nil {
		return time.Time{}, err
	}
	active, err := lockActiveAccount(ctx, tx, userID)
	if err != nil {
		return time.Time{}, err
	}
	if !active {
		return time.Time{}, identity.ErrSessionNotFound
	}
	var until time.Time
	err = tx.QueryRow(ctx, `SELECT protected_until FROM identity.account_retention_purchases
WHERE user_id=$1 AND request_id=$2`, userID, requestID).Scan(&until)
	if err == nil {
		return until, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, err
	}
	if !policy.Enabled {
		return time.Time{}, ErrPaused
	}
	if policy.Version != version {
		return time.Time{}, ErrConflict
	}
	account, err := readAccount(ctx, tx, policy, userID)
	if err != nil {
		return time.Time{}, err
	}
	if account.protectedUntil != nil && account.protectedUntil.After(now) {
		return time.Time{}, ErrProtected
	}
	until = now.Add(time.Duration(policy.ProtectionDays) * retentionDay)
	var transactionID *uuid.UUID
	if policy.ProtectionPrice > 0 {
		key := "account-protection:" + userID.String() + ":" + requestID.String()
		id, err := repo.debit(ctx, tx, userID, key, economy.TransactionAccountProtection, policy, policy.ProtectionPrice, now)
		if err != nil {
			return time.Time{}, err
		}
		transactionID = &id
	}
	if _, err := tx.Exec(ctx, `INSERT INTO identity.account_retention_state (user_id,protected_until) VALUES ($1,$2)
ON CONFLICT (user_id) DO UPDATE SET protected_until=EXCLUDED.protected_until`, userID, until); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO identity.account_retention_purchases (
user_id,request_id,policy_version,protected_until,magic_transaction_id) VALUES ($1,$2,$3,$4,$5)`,
		userID, requestID, version, until, transactionID); err != nil {
		return time.Time{}, err
	}
	return until, tx.Commit(ctx)
}

func (repo *Repository) debit(ctx context.Context, tx pgx.Tx, userID uuid.UUID, key string, kind economy.TransactionType, policy Policy, amount int64, now time.Time) (uuid.UUID, error) {
	id := uuid.New()
	revision := fmt.Sprintf("account-retention-%d", policy.Version)
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%d", key, revision, amount)))
	transaction, err := repo.ledger.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID: id, TransactionType: kind, IdempotencyKey: key, SourceReference: key,
		PolicyRevision: revision, PayloadSHA256: digest, OccurredAt: now, RecordedAt: now,
		Postings: []economy.PostingInput{
			{AccountID: userID, Amount: -amount},
			{AccountID: economy.AccountRetentionSinkID(), Amount: amount},
		},
	})
	return transaction.ID, err
}
