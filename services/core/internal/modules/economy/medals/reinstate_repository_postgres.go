package medals

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Reinstate returns a commemorative holding to the owned state.  It is a
// lifecycle transition on the existing row, not a new grant: acquired_at and
// the original holding id are preserved, the definition priority is restored,
// and an immutable medal_reinstate event records the staff actor and reason.
func (repository *PostgresRepository) Reinstate(ctx context.Context, command ReinstateCommand) (ReinstateReceipt, error) {
	tx, err := repository.pool.Begin(ctx)
	if err != nil {
		return ReinstateReceipt{}, fmt.Errorf("begin medal reinstate: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"medal-reinstate:"+command.RequestID.String()); err != nil {
		return ReinstateReceipt{}, fmt.Errorf("lock medal reinstate request: %w", err)
	}
	if existing, found, err := readReinstateReceipt(ctx, tx, command); err != nil {
		return ReinstateReceipt{}, err
	} else if found {
		return existing, nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"member-medal:"+command.UserID.String()); err != nil {
		return ReinstateReceipt{}, fmt.Errorf("lock member medal holdings: %w", err)
	}

	var userMedalID, version int64
	var state string
	err = tx.QueryRow(ctx, `
SELECT id, state, version
FROM economy.user_medals
WHERE user_id = $1 AND medal_id = $2
FOR UPDATE`, command.UserID, command.MedalID).Scan(&userMedalID, &state, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReinstateReceipt{}, ErrHoldingNotFound
	}
	if err != nil {
		return ReinstateReceipt{}, fmt.Errorf("read medal holding for reinstate: %w", err)
	}
	if state != StateCommemorative {
		return ReinstateReceipt{}, ErrNotCommemorative
	}

	nextVersion := version + 1
	if _, err := tx.Exec(ctx, `
UPDATE economy.user_medals AS holding
SET state = CASE WHEN holding.sicbo_slot IS NOT NULL AND holding.expires_at > $3
    AND NOT EXISTS (
        SELECT 1 FROM economy.user_medals AS other
        WHERE other.user_id = holding.user_id AND other.sicbo_slot = holding.sicbo_slot
          AND other.state = 'wearing'
    ) THEN 'wearing' ELSE 'owned' END,
    priority = (SELECT definition.priority FROM economy.medal_definitions AS definition WHERE definition.id = $2),
    updated_at = $3, version = $4
WHERE id = $1`, userMedalID, command.MedalID, command.OccurredAt, nextVersion); err != nil {
		return ReinstateReceipt{}, fmt.Errorf("restore medal holding: %w", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO economy.medal_lifecycle_events (
    event_id, user_id, medal_id, user_medal_id, event_kind, actor_id, reason, occurred_at
) VALUES ($1, $2, $3, $4, 'medal_reinstate', $5, $6, $7)`,
		command.RequestID, command.UserID, command.MedalID, userMedalID,
		command.ActorID, command.Reason, command.OccurredAt); err != nil {
		return ReinstateReceipt{}, fmt.Errorf("record medal reinstate event: %w", err)
	}
	if err := appendUserBenefitRevision(ctx, tx, command.UserID, command.MedalID, nextVersion, command.OccurredAt); err != nil {
		return ReinstateReceipt{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ReinstateReceipt{}, fmt.Errorf("commit medal reinstate: %w", err)
	}
	return ReinstateReceipt{
		MedalID: command.MedalID, UserMedalID: userMedalID, ReinstatedAt: command.OccurredAt,
	}, nil
}

func readReinstateReceipt(ctx context.Context, tx pgx.Tx, command ReinstateCommand) (ReinstateReceipt, bool, error) {
	var receipt ReinstateReceipt
	var matches bool
	err := tx.QueryRow(ctx, `
SELECT medal_id, user_medal_id, occurred_at,
       user_id = $2 AND actor_id = $3 AND medal_id = $4 AND reason = $5
FROM economy.medal_lifecycle_events
WHERE event_id = $1 AND event_kind = 'medal_reinstate'`,
		command.RequestID, command.UserID, command.ActorID, command.MedalID, command.Reason,
	).Scan(&receipt.MedalID, &receipt.UserMedalID, &receipt.ReinstatedAt, &matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReinstateReceipt{}, false, nil
	}
	if err != nil {
		return ReinstateReceipt{}, false, fmt.Errorf("read medal reinstate receipt: %w", err)
	}
	if !matches {
		return ReinstateReceipt{}, false, ErrIdempotencyConflict
	}
	return receipt, true, nil
}
