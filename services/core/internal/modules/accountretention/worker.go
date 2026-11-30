package accountretention

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

type ReminderSender interface {
	// A missing address is terminal. Delivery failures remain retryable.
	SendAccountRetentionReminder(context.Context, uuid.UUID) error
}

func Run(ctx context.Context, repo *Repository, sender ReminderSender, logger *slog.Logger) error {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		now := time.Now().UTC().Truncate(time.Microsecond)
		if err := repo.sweep(ctx, now, sender, logger); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, "account retention sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (repo *Repository) sweep(ctx context.Context, now time.Time, sender ReminderSender, logger *slog.Logger) error {
	policy, err := readPolicy(ctx, repo.pool, "")
	if err != nil || !policy.Enabled {
		return err
	}
	rows, err := repo.pool.Query(ctx, `
SELECT u.id
FROM identity.users u
LEFT JOIN identity.user_activity a ON a.user_id=u.id
LEFT JOIN identity.account_retention_state s ON s.user_id=u.id
LEFT JOIN economy.magic_accounts m ON m.user_id=u.id
CROSS JOIN LATERAL (SELECT `+inactiveSinceSQL+` AS starts_at) inactive
WHERE u.status='active'
  AND (
      (inactive.starts_at <= $3 AND NOT EXISTS (
         SELECT 1 FROM identity.account_retention_reminders r
         WHERE r.user_id=u.id AND r.inactive_since=inactive.starts_at
      ))
      OR (inactive.starts_at <= $4 AND ($5::boolean OR coalesce(m.balance,0)>0)
          AND (s.protected_until IS NULL OR s.protected_until <= $2)
          AND (s.last_penalty_at IS NULL OR s.last_penalty_at <= $6))
  )
ORDER BY inactive.starts_at, u.id LIMIT 200`, policy.EnabledSince, now,
		now.Add(-time.Duration(policy.ReminderDays)*retentionDay),
		now.Add(-time.Duration(policy.PenaltyDays)*retentionDay), policy.DisableAtZero, now.Add(-retentionDay))
	if err != nil {
		return err
	}
	users, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, userID := range users {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := repo.processAccount(ctx, userID, now); err != nil {
			logger.ErrorContext(ctx, "account retention account update failed", "error", err)
		}
	}
	return repo.deliverReminders(ctx, now, sender, logger)
}

func (repo *Repository) processAccount(ctx context.Context, userID uuid.UUID, now time.Time) error {
	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	p, err := readPolicy(ctx, tx, "FOR SHARE")
	if err != nil || !p.Enabled {
		return err
	}
	active, err := lockActiveAccount(ctx, tx, userID)
	if err != nil || !active {
		return err
	}
	a, err := readAccount(ctx, tx, p, userID)
	if err != nil {
		return err
	}
	status := a.status(p, now)
	if !status.ReminderAt.After(now) {
		if _, err := tx.Exec(ctx, `INSERT INTO identity.account_retention_reminders (user_id,inactive_since,next_attempt_at)
VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, userID, a.since, now); err != nil {
			return err
		}
	}
	if status.ProtectedUntil == nil && !status.NextPenaltyAt.After(now) {
		if err := repo.applyPenalty(ctx, tx, userID, p, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (repo *Repository) applyPenalty(ctx context.Context, tx pgx.Tx, userID uuid.UUID, p Policy, now time.Time) error {
	// Lock ledger accounts in kernel order before using the current balance.
	var balance int64
	if err := tx.QueryRow(ctx, `
WITH locked AS MATERIALIZED (
    SELECT id,balance FROM economy.magic_accounts WHERE id IN ($1,$2) ORDER BY id FOR UPDATE
)
SELECT coalesce((SELECT balance FROM locked WHERE id=$1),0)`, userID, economy.AccountRetentionSinkID()).Scan(&balance); err != nil {
		return err
	}
	charge := min(max(balance, 0), p.DailyMagic)
	if charge > 0 {
		key := "account-inactivity:" + userID.String() + ":" + now.Format("2006-01-02")
		if _, err := repo.debit(ctx, tx, userID, key, economy.TransactionAccountRetentionFee, p, charge, now); err != nil {
			return err
		}
	}
	if charge == 0 && !p.DisableAtZero {
		return nil
	}
	var disabledAt *time.Time
	var disabledVersion *int64
	if p.DisableAtZero && balance-charge <= 0 {
		var version int64
		if err := tx.QueryRow(ctx, `UPDATE identity.users SET status='disabled', updated_at=$2,
    administration_version=administration_version+1 WHERE id=$1 RETURNING administration_version`,
			userID, now).Scan(&version); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE identity.sessions SET revoked_at=$2
WHERE user_id=$1 AND revoked_at IS NULL AND expires_at>$2`, userID, now); err != nil {
			return err
		}
		disabledAt, disabledVersion = &now, &version
	}
	_, err := tx.Exec(ctx, `INSERT INTO identity.account_retention_state (user_id,last_penalty_at,disabled_at,disabled_version)
VALUES ($1,$2,$3,$4)
ON CONFLICT (user_id) DO UPDATE SET last_penalty_at=EXCLUDED.last_penalty_at,
    disabled_at=coalesce(EXCLUDED.disabled_at,identity.account_retention_state.disabled_at),
    disabled_version=coalesce(EXCLUDED.disabled_version,identity.account_retention_state.disabled_version)`,
		userID, now, disabledAt, disabledVersion)
	return err
}

type reminder struct {
	userID        uuid.UUID
	credentialRef uuid.UUID
	since         time.Time
	send          bool
}

func (repo *Repository) claimReminder(ctx context.Context, now time.Time) (reminder, error) {
	var r reminder
	err := repo.pool.QueryRow(ctx, `
WITH due AS (
    SELECT job.user_id, job.inactive_since FROM identity.account_retention_reminders job
    JOIN identity.account_retention_policy p ON p.singleton AND p.enabled_since IS NOT NULL
    WHERE job.finished_at IS NULL AND job.next_attempt_at <= $1
    ORDER BY job.next_attempt_at, job.user_id LIMIT 1 FOR UPDATE OF job SKIP LOCKED
), claims AS (
    SELECT due.*, u.credential_ref,
           u.status='active' AND due.inactive_since >= p.enabled_since
              AND (a.last_active_at IS NULL OR a.last_active_at <= due.inactive_since)
              AND (s.disabled_version IS NULL OR s.disabled_version >= u.administration_version
                   OR u.updated_at <= due.inactive_since) AS still_inactive,
           due.inactive_since + p.reminder_days * interval '24 hours' AS reminder_at
    FROM due JOIN identity.users u ON u.id=due.user_id
    JOIN identity.account_retention_policy p ON p.singleton
    LEFT JOIN identity.user_activity a ON a.user_id=u.id
    LEFT JOIN identity.account_retention_state s ON s.user_id=u.id
)
UPDATE identity.account_retention_reminders job
SET next_attempt_at=greatest($2,claims.reminder_at), attempts=job.attempts+1,
    finished_at=CASE WHEN NOT claims.still_inactive THEN $1 END
FROM claims WHERE job.user_id=claims.user_id AND job.inactive_since=claims.inactive_since
RETURNING job.user_id, claims.credential_ref, job.inactive_since,
          claims.still_inactive AND claims.reminder_at <= $1`,
		now, now.Add(10*time.Minute)).Scan(&r.userID, &r.credentialRef, &r.since, &r.send)
	return r, err
}

func (repo *Repository) deliverReminders(ctx context.Context, now time.Time, sender ReminderSender, logger *slog.Logger) error {
	for range 30 {
		r, err := repo.claimReminder(ctx, now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !r.send {
			continue
		}
		if err := sender.SendAccountRetentionReminder(ctx, r.credentialRef); err != nil {
			logger.WarnContext(ctx, "account retention reminder delivery failed; retry scheduled", "error", err)
			continue
		}
		if _, err := repo.pool.Exec(ctx, `UPDATE identity.account_retention_reminders SET finished_at=$3
WHERE user_id=$1 AND inactive_since=$2 AND finished_at IS NULL`, r.userID, r.since, now); err != nil {
			return err
		}
	}
	return nil
}
