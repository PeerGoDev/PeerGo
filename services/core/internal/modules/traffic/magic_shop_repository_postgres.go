package traffic

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrUploadCreditLimit = errors.New("credited upload would exceed the account limit")

// GrantPurchasedUpload applies a non-settlement credit in the transaction
// that writes the immutable shop order. The returned byte balance belongs on
// that receipt. Raw bytes, settlement counts and per-torrent activity stay
// unchanged.
func GrantPurchasedUpload(ctx context.Context, tx pgx.Tx, userID uuid.UUID, amount int64, occurredAt time.Time) (int64, error) {
	if userID == uuid.Nil || amount < 1 || occurredAt.IsZero() {
		return 0, ErrInput
	}
	var after int64
	err := tx.QueryRow(ctx, `
INSERT INTO traffic.user_totals (user_id, credited_uploaded, version, updated_at)
VALUES ($1, $2, 1, $3)
ON CONFLICT (user_id) DO UPDATE SET
    credited_uploaded = traffic.user_totals.credited_uploaded + EXCLUDED.credited_uploaded,
    version = traffic.user_totals.version + 1,
    updated_at = GREATEST(traffic.user_totals.updated_at, EXCLUDED.updated_at)
WHERE traffic.user_totals.credited_uploaded <= 9223372036854775807 - EXCLUDED.credited_uploaded
RETURNING credited_uploaded`, userID, amount, occurredAt).Scan(&after)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrUploadCreditLimit
	}
	if err != nil {
		return 0, fmt.Errorf("credit purchased upload: %w", err)
	}
	return after, nil
}
