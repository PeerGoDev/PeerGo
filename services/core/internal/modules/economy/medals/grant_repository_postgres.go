package medals

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (repository *PostgresRepository) Grant(ctx context.Context, command GrantCommand) (GrantReceipt, error) {
	if command.SicboSlot != "" || command.ExpiresAt != nil {
		return GrantReceipt{}, ErrInput
	}
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return GrantReceipt{}, fmt.Errorf("begin medal grant: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	receipt, found, err := lockGrantRequest(ctx, tx, command)
	if err != nil || found {
		return receipt, err
	}
	receipt, err = grantInTransaction(ctx, tx, command)
	if err != nil {
		return GrantReceipt{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return GrantReceipt{}, fmt.Errorf("commit medal grant: %w", err)
	}
	return receipt, nil
}

// Callers must lock and check each request before modifying holdings.
func grantInTransaction(ctx context.Context, tx pgx.Tx, command GrantCommand) (GrantReceipt, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"member-medal:"+command.UserID.String()); err != nil {
		return GrantReceipt{}, fmt.Errorf("lock medal recipient holdings: %w", err)
	}
	var recipientExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM identity.users WHERE id = $1)`, command.UserID).Scan(&recipientExists); err != nil {
		return GrantReceipt{}, fmt.Errorf("read medal recipient: %w", err)
	}
	if !recipientExists {
		return GrantReceipt{}, ErrRecipientNotFound
	}
	settings, err := readSettings(ctx, tx)
	if err != nil {
		return GrantReceipt{}, err
	}
	if !settings.Enabled {
		return GrantReceipt{}, ErrDisabled
	}

	var durationDays, priority, definitionVersion int64
	var method AcquisitionMethod
	var isWorkgroup bool
	var inventory pgtype.Int8
	err = tx.QueryRow(ctx, `
SELECT duration_days, priority, version, acquisition_method, is_workgroup, inventory
FROM economy.medal_definitions
WHERE id = $1
FOR UPDATE`, command.MedalID).Scan(&durationDays, &priority, &definitionVersion, &method, &isWorkgroup, &inventory)
	if errors.Is(err, pgx.ErrNoRows) {
		return GrantReceipt{}, ErrNotFound
	}
	if err != nil {
		return GrantReceipt{}, fmt.Errorf("lock medal definition for grant: %w", err)
	}
	if isWorkgroup || method == AcquisitionWorkgroup || method == AcquisitionScratch {
		return GrantReceipt{}, ErrNotGrantable
	}
	if command.SicboSlot != "" && method != AcquisitionGrant {
		return GrantReceipt{}, ErrNotGrantable
	}
	if inventory.Valid && inventory.Int64 < 1 {
		return GrantReceipt{}, ErrOutOfStock
	}

	receipt := GrantReceipt{
		MedalID: command.MedalID, GrantedAt: command.OccurredAt,
		ExpiresAt: medalExpiry(command.OccurredAt, durationDays),
	}
	if command.SicboSlot != "" {
		expiry := command.ExpiresAt.UTC()
		receipt.ExpiresAt = &expiry
	}
	receipt.UserMedalID, err = acquireMedalHolding(ctx, tx, command.UserID, command.MedalID, priority, receipt.ExpiresAt, command.OccurredAt, &command.ActorID)
	if err != nil {
		return GrantReceipt{}, err
	}
	if inventory.Valid {
		if err := decrementMedalInventory(ctx, tx, command.MedalID, command.OccurredAt); err != nil {
			return GrantReceipt{}, err
		}
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO economy.medal_grants (
    request_id, user_id, medal_id, definition_version, user_medal_id,
    granted_by, authorization_decision_id, reason, granted_at, expires_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		command.RequestID, command.UserID, command.MedalID, definitionVersion, receipt.UserMedalID,
		command.ActorID, command.Authorization.ID, command.Reason, receipt.GrantedAt, receipt.ExpiresAt); err != nil {
		return GrantReceipt{}, fmt.Errorf("record medal grant: %w", err)
	}
	return receipt, nil
}

func lockGrantRequest(ctx context.Context, tx pgx.Tx, command GrantCommand) (GrantReceipt, bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"staff-medal-grant:"+command.RequestID.String()); err != nil {
		return GrantReceipt{}, false, fmt.Errorf("lock medal grant request: %w", err)
	}
	var receipt GrantReceipt
	var matches bool
	err := tx.QueryRow(ctx, `
SELECT medal_id, user_medal_id, granted_at, expires_at,
       user_id = $2 AND granted_by = $3 AND medal_id = $4 AND reason = $5
FROM economy.medal_grants
WHERE request_id = $1`, command.RequestID, command.UserID, command.ActorID, command.MedalID, command.Reason,
	).Scan(&receipt.MedalID, &receipt.UserMedalID, &receipt.GrantedAt, &receipt.ExpiresAt, &matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return GrantReceipt{}, false, nil
	}
	if err != nil {
		return GrantReceipt{}, false, fmt.Errorf("read medal grant receipt: %w", err)
	}
	if !matches {
		return GrantReceipt{}, false, ErrIdempotencyConflict
	}
	return receipt, true, nil
}
