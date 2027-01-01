package magicstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

// Daily "comeback" rebate (卷土重来): a member who ends a calendar day with a
// net sicbo loss may claim back a fixed share of that loss on the next day.
// Losses are attributed to the day the round was drawn in the site timezone.
const (
	sicboRebateDayFmt = "2006-01-02"
	sicboRebatePolicy = "sicbo-rebate-v1"
)

// sicboRebateWindow returns yesterday's date key together with the [from, to)
// UTC window covering that local calendar day.
func sicboRebateWindow(now time.Time, location *time.Location) (string, time.Time, time.Time) {
	if location == nil {
		location = time.UTC
	}
	local := now.In(location)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	yesterday := today.AddDate(0, 0, -1)
	return yesterday.Format(sicboRebateDayFmt), yesterday.UTC(), today.UTC()
}

// sicboRebateKey returns the ledger idempotency key for one member and day.
func sicboRebateKey(userID uuid.UUID, dayKey string) string {
	return "sicbo-rebate:" + userID.String() + ":" + dayKey
}

// readSicboRebateEligible reports whether the member currently holds an active
// workgroup membership when the configured rebate requires it.
func readSicboRebateEligible(ctx context.Context, tx pgx.Tx, userID uuid.UUID, game SicboGame) (bool, error) {
	if game.RebateBPS == 0 {
		return false, nil
	}
	if !game.RebateWorkgroupOnly {
		return true, nil
	}
	var eligible bool
	err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM workgroups.memberships
    WHERE user_id = $1 AND status = 'active'
)`, userID).Scan(&eligible)
	if err != nil {
		return false, fmt.Errorf("resolve sicbo rebate group membership: %w", err)
	}
	return eligible, nil
}

// readSicboRebateNetLoss sums the member's stakes and payouts for drawn rounds
// inside [from, to). The caller derives the net loss as stake - payout.
func readSicboRebateNetLoss(ctx context.Context, tx pgx.Tx, userID uuid.UUID, from, to time.Time) (int64, int64, error) {
	var stake, payout int64
	err := tx.QueryRow(ctx, `
SELECT COALESCE(sum(bet.amount), 0)::bigint, COALESCE(sum(COALESCE(bet.payout, 0)), 0)::bigint
FROM economy.sicbo_bets AS bet
WHERE bet.user_id = $1 AND bet.drawn_at IS NOT NULL
  AND bet.drawn_at >= $2 AND bet.drawn_at < $3`, userID, from, to).Scan(&stake, &payout)
	if err != nil {
		return 0, 0, fmt.Errorf("sum sicbo rebate loss: %w", err)
	}
	return stake, payout, nil
}

// readSicboRebateClaim reports whether the member already claimed the rebate
// for the given day key and, when they did, the credited amount.
func readSicboRebateClaim(ctx context.Context, tx pgx.Tx, userID uuid.UUID, key string) (int64, bool, error) {
	var amount int64
	err := tx.QueryRow(ctx, `
SELECT entry.amount
FROM economy.magic_ledger_entries AS entry
JOIN economy.magic_transactions AS tx ON tx.id = entry.transaction_id
WHERE tx.idempotency_key = $1 AND entry.user_id = $2`, key, userID).Scan(&amount)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read sicbo rebate claim: %w", err)
	}
	return amount, true, nil
}

// readSicboRebateStatus computes the member's rebate card for the overview.
func readSicboRebateStatus(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time, settings Settings) (SicboRebateStatus, error) {
	dayKey, from, to := sicboRebateWindow(now, settings.location())
	status := SicboRebateStatus{Date: dayKey, RateBPS: settings.Sicbo.RebateBPS}
	eligible, err := readSicboRebateEligible(ctx, tx, userID, settings.Sicbo)
	if err != nil {
		return SicboRebateStatus{}, err
	}
	status.Eligible = eligible
	// A receipt survives a rate change or the member leaving a workgroup.
	claimed, found, err := readSicboRebateClaim(ctx, tx, userID, sicboRebateKey(userID, dayKey))
	if err != nil {
		return SicboRebateStatus{}, err
	}
	if found {
		status.Claimed, status.ClaimedAmount, status.Amount = true, claimed, claimed
	}
	if !eligible {
		return status, nil
	}
	stake, payout, err := readSicboRebateNetLoss(ctx, tx, userID, from, to)
	if err != nil {
		return SicboRebateStatus{}, err
	}
	if loss := stake - payout; loss > 0 {
		status.Loss = loss
		if !found {
			status.Amount = loss * status.RateBPS / 10000
		}
	}
	return status, nil
}

// ClaimSicboRebate credits yesterday's loss rebate to the member once per day.
// The ledger transaction is the source of truth: re-claiming the same day
// returns the existing credit with Replayed=true.
func (repository *PostgresRepository) ClaimSicboRebate(ctx context.Context, userID uuid.UUID, now time.Time) (SicboRebateReceipt, error) {
	if userID == uuid.Nil || now.IsZero() {
		return SicboRebateReceipt{}, ErrInput
	}
	now = now.UTC().Truncate(time.Microsecond)

	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return SicboRebateReceipt{}, fmt.Errorf("begin sicbo rebate: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	settings, _, _, err := readSettings(ctx, tx, false)
	if err != nil {
		return SicboRebateReceipt{}, err
	}
	dayKey, from, to := sicboRebateWindow(now, settings.location())
	key := sicboRebateKey(userID, dayKey)
	// Serialize concurrent claims for the same member and day; the ledger
	// kernel uses the same advisory key for its idempotency check.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return SicboRebateReceipt{}, fmt.Errorf("lock sicbo rebate: %w", err)
	}

	if claimed, found, err := readSicboRebateClaim(ctx, tx, userID, key); err != nil {
		return SicboRebateReceipt{}, err
	} else if found {
		balance, err := memberBalance(ctx, tx, userID)
		if err != nil {
			return SicboRebateReceipt{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return SicboRebateReceipt{}, fmt.Errorf("commit sicbo rebate replay: %w", err)
		}
		return SicboRebateReceipt{Date: dayKey, Amount: claimed, BalanceAfter: balance, Replayed: true}, nil
	}

	// Already-claimed days replay above so a member who has since left the
	// workgroup still gets the receipt of what was credited.
	if !settings.GamesEnabled || !settings.Sicbo.Enabled || settings.Sicbo.RebateBPS == 0 {
		return SicboRebateReceipt{}, ErrGameDisabled
	}
	eligible, eligibleErr := readSicboRebateEligible(ctx, tx, userID, settings.Sicbo)
	if eligibleErr != nil {
		return SicboRebateReceipt{}, eligibleErr
	}
	if !eligible {
		return SicboRebateReceipt{}, ErrSicboRebateGroupOnly
	}

	stake, payout, err := readSicboRebateNetLoss(ctx, tx, userID, from, to)
	if err != nil {
		return SicboRebateReceipt{}, err
	}
	loss := stake - payout
	if loss <= 0 {
		return SicboRebateReceipt{}, ErrSicboRebateUnavailable
	}
	rebate := loss * settings.Sicbo.RebateBPS / 10000
	if rebate < 1 {
		return SicboRebateReceipt{}, ErrSicboRebateUnavailable
	}

	rebateID := uuid.NewSHA1(sicboNamespace, []byte("rebate:"+userID.String()+":"+dayKey))
	payload, err := payloadDigest(struct {
		RebateID string `json:"rebate_id"`
		UserID   string `json:"user_id"`
		Day      string `json:"day"`
		Loss     int64  `json:"loss"`
		Rebate   int64  `json:"rebate"`
		RateBPS  int64  `json:"rate_bps"`
	}{
		rebateID.String(), userID.String(), dayKey, loss, rebate, settings.Sicbo.RebateBPS,
	})
	if err != nil {
		return SicboRebateReceipt{}, err
	}
	transaction, err := repository.economy.RecordInTransaction(ctx, tx, economy.RecordCommand{
		TransactionID:   rebateID,
		TransactionType: economy.TransactionSicboRebate,
		IdempotencyKey:  key,
		SourceReference: "sicbo-rebate:" + dayKey + ":" + compactUUID(userID),
		PolicyRevision:  sicboRebatePolicy,
		PayloadSHA256:   payload,
		OccurredAt:      now,
		RecordedAt:      now,
		Postings: []economy.PostingInput{
			{AccountID: userID, Amount: rebate},
			{AccountID: economy.MagicGameHouseID(), Amount: -rebate},
		},
	})
	if err != nil {
		return SicboRebateReceipt{}, classifyLedgerError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return SicboRebateReceipt{}, fmt.Errorf("commit sicbo rebate: %w", err)
	}
	return SicboRebateReceipt{
		Date: dayKey, Amount: rebate, BalanceAfter: balanceOf(transaction, userID), Replayed: false,
	}, nil
}
