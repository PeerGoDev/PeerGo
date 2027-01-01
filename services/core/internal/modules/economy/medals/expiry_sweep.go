package medals

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ExpireSicboTitles publishes lapsed benefits after any renewals at this
// boundary. It also runs when new awards have been disabled.
func (repository *PostgresRepository) ExpireSicboTitles(ctx context.Context, now time.Time) error {
	rows, err := repository.pool.Query(ctx, `
SELECT DISTINCT expires_at, user_id
FROM economy.user_medals
WHERE sicbo_slot IS NOT NULL AND state = 'wearing' AND expires_at <= $1
ORDER BY expires_at, user_id
LIMIT 100`, now)
	if err != nil {
		return fmt.Errorf("list expired sicbo titles: %w", err)
	}
	type expiry struct {
		At     time.Time
		UserID uuid.UUID
	}
	expiries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[expiry])
	if err != nil {
		return fmt.Errorf("read expired sicbo titles: %w", err)
	}
	for _, item := range expiries {
		if err := pgx.BeginFunc(ctx, repository.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
				"member-medal:"+item.UserID.String()); err != nil {
				return fmt.Errorf("lock member medals for expiry: %w", err)
			}
			// Recheck under the member lock. A new grant may already have
			// replaced this slot or another worker may have processed it.
			tag, err := tx.Exec(ctx, `
UPDATE economy.user_medals
SET state = 'owned', version = version + 1, updated_at = $3
WHERE user_id = $1 AND expires_at = $2 AND sicbo_slot IS NOT NULL AND state = 'wearing'`,
				item.UserID, item.At, now)
			if err != nil {
				return fmt.Errorf("expire sicbo title slot: %w", err)
			}
			if tag.RowsAffected() == 0 {
				return nil
			}
			source := fmt.Sprintf("sicbo-title-expire:%d", item.At.UnixMicro())
			return appendBenefitRevisionAt(ctx, tx, item.UserID, source, item.At)
		}); err != nil {
			return err
		}
	}
	return nil
}
