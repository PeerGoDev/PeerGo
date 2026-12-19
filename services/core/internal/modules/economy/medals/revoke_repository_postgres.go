package medals

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ListManagedHoldings returns every medal a user currently holds, including
// commemorative ones, for the staff user sheet.
func (repository *PostgresRepository) ListManagedHoldings(ctx context.Context, userID uuid.UUID) (ManagedHoldings, error) {
	if userID == uuid.Nil {
		return ManagedHoldings{}, ErrInput
	}
	rows, err := repository.pool.Query(ctx, `
SELECT holding.id, holding.medal_id, definition.name, definition.image_small_path,
       holding.state, definition.is_workgroup, holding.acquired_at, holding.expires_at
FROM economy.user_medals AS holding
JOIN economy.medal_definitions AS definition ON definition.id = holding.medal_id
WHERE holding.user_id = $1
ORDER BY definition.priority DESC, definition.id`, userID)
	if err != nil {
		return ManagedHoldings{}, fmt.Errorf("query managed medal holdings: %w", err)
	}
	defer rows.Close()
	result := ManagedHoldings{Items: []ManagedHolding{}}
	for rows.Next() {
		var item ManagedHolding
		var image pgtype.Text
		var expires pgtype.Timestamptz
		if err := rows.Scan(&item.UserMedalID, &item.MedalID, &item.Name, &image,
			&item.State, &item.IsWorkgroup, &item.AcquiredAt, &expires); err != nil {
			return ManagedHoldings{}, fmt.Errorf("scan managed medal holding: %w", err)
		}
		if image.Valid {
			value := image.String
			item.ImagePath = &value
		}
		if expires.Valid {
			value := expires.Time
			item.ExpiresAt = &value
		}
		result.Items = append(result.Items, item)
	}
	if err := rows.Err(); err != nil {
		return ManagedHoldings{}, fmt.Errorf("finish managed medal holdings: %w", err)
	}
	return result, nil
}

// Revoke marks a user's medal holding commemorative in one transaction.  The
// holding row is preserved for sentiment; an immutable lifecycle event records
// the staff actor and reason, and the reward benefit timeline is recomputed.
func (repository *PostgresRepository) Revoke(ctx context.Context, command RevokeCommand) (RevokeReceipt, error) {
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return RevokeReceipt{}, fmt.Errorf("begin medal revoke: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"medal-revoke:"+command.RequestID.String()); err != nil {
		return RevokeReceipt{}, fmt.Errorf("lock medal revoke request: %w", err)
	}
	if existing, found, err := readRevokeReceipt(ctx, tx, command); err != nil {
		return RevokeReceipt{}, err
	} else if found {
		return existing, nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"member-medal:"+command.UserID.String()); err != nil {
		return RevokeReceipt{}, fmt.Errorf("lock member medal holdings: %w", err)
	}
	var userMedalID, version int64
	var state string
	err = tx.QueryRow(ctx, `
SELECT id, state, version
FROM economy.user_medals
WHERE user_id = $1 AND medal_id = $2
FOR UPDATE`, command.UserID, command.MedalID).Scan(&userMedalID, &state, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return RevokeReceipt{}, ErrHoldingNotFound
	}
	if err != nil {
		return RevokeReceipt{}, fmt.Errorf("read medal holding for revoke: %w", err)
	}
	if state == StateCommemorative {
		var already RevokeReceipt
		if existing, found, lookupErr := readRevokeReceiptByHolding(ctx, tx, command, userMedalID); lookupErr != nil {
			return RevokeReceipt{}, lookupErr
		} else if found {
			already = existing
		} else {
			already = RevokeReceipt{MedalID: command.MedalID, UserMedalID: userMedalID, RevokedAt: command.OccurredAt}
		}
		// Persist fresh request IDs even when the medal is already commemorative.
		// A retry can arrive after restoration and must only return this receipt.
		if err := recordRevokeEvent(ctx, tx, command, userMedalID, "staff_revoke_noop", &already.RevokedAt); err != nil {
			return RevokeReceipt{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return RevokeReceipt{}, fmt.Errorf("commit no-op medal revoke: %w", err)
		}
		return already, nil
	}
	nextVersion := version + 1
	if _, err := tx.Exec(ctx, `
UPDATE economy.user_medals
SET state = 'commemorative', priority = 0, updated_at = $2, version = $3
WHERE id = $1`, userMedalID, command.OccurredAt, nextVersion); err != nil {
		return RevokeReceipt{}, fmt.Errorf("mark medal commemorative: %w", err)
	}
	if err := recordRevokeEvent(ctx, tx, command, userMedalID, "staff_revoke", nil); err != nil {
		return RevokeReceipt{}, err
	}
	if err := appendUserBenefitRevision(ctx, tx, command.UserID, command.MedalID, nextVersion, command.OccurredAt); err != nil {
		return RevokeReceipt{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RevokeReceipt{}, fmt.Errorf("commit medal revoke: %w", err)
	}
	return RevokeReceipt{MedalID: command.MedalID, UserMedalID: userMedalID, RevokedAt: command.OccurredAt}, nil
}

func recordRevokeEvent(ctx context.Context, tx pgx.Tx, command RevokeCommand, holdingID int64, kind string, receiptTime *time.Time) error {
	_, err := tx.Exec(ctx, `
INSERT INTO economy.medal_lifecycle_events (
    event_id, user_id, medal_id, user_medal_id, event_kind, actor_id, reason, occurred_at, revoke_receipt_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		command.RequestID, command.UserID, command.MedalID, holdingID, kind,
		command.ActorID, command.Reason, command.OccurredAt, receiptTime)
	if err != nil {
		return fmt.Errorf("record medal revoke event: %w", err)
	}
	return nil
}

func readRevokeReceipt(ctx context.Context, tx pgx.Tx, command RevokeCommand) (RevokeReceipt, bool, error) {
	var receipt RevokeReceipt
	var matches bool
	err := tx.QueryRow(ctx, `
SELECT medal_id, user_medal_id, COALESCE(revoke_receipt_at, occurred_at),
       user_id = $2 AND actor_id = $3 AND medal_id = $4 AND reason = $5
FROM economy.medal_lifecycle_events
WHERE event_id = $1 AND event_kind IN ('staff_revoke', 'staff_revoke_noop')`,
		command.RequestID, command.UserID, command.ActorID, command.MedalID, command.Reason,
	).Scan(&receipt.MedalID, &receipt.UserMedalID, &receipt.RevokedAt, &matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return RevokeReceipt{}, false, nil
	}
	if err != nil {
		return RevokeReceipt{}, false, fmt.Errorf("read medal revoke receipt: %w", err)
	}
	if !matches {
		return RevokeReceipt{}, false, ErrIdempotencyConflict
	}
	return receipt, true, nil
}

func readRevokeReceiptByHolding(ctx context.Context, tx pgx.Tx, command RevokeCommand, userMedalID int64) (RevokeReceipt, bool, error) {
	var receipt RevokeReceipt
	err := tx.QueryRow(ctx, `
SELECT medal_id, user_medal_id, occurred_at
FROM economy.medal_lifecycle_events
WHERE event_kind = 'staff_revoke' AND user_id = $1 AND user_medal_id = $2
ORDER BY occurred_at DESC LIMIT 1`, command.UserID, userMedalID).Scan(
		&receipt.MedalID, &receipt.UserMedalID, &receipt.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return RevokeReceipt{}, false, nil
	}
	if err != nil {
		return RevokeReceipt{}, false, fmt.Errorf("read medal revoke receipt by holding: %w", err)
	}
	return receipt, true, nil
}
