package medals

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// GrantScratchMedal uses the caller's draw transaction so an owned medal can
// be redrawn without spending the ticket twice or creating duplicate holdings.
func GrantScratchMedal(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"member-medal:"+userID.String()); err != nil {
		return fmt.Errorf("lock scratch medal holdings: %w", err)
	}
	var medalID, priority int64
	if err := tx.QueryRow(ctx, `
SELECT id, priority FROM economy.medal_definitions WHERE acquisition_method = 'scratch'`,
	).Scan(&medalID, &priority); err != nil {
		return fmt.Errorf("read exclusive scratch medal: %w", err)
	}
	_, err := acquireMedalHolding(ctx, tx, userID, medalID, priority, nil, now, nil)
	return err
}
