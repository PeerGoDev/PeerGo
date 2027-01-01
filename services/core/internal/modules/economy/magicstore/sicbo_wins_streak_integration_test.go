package magicstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/economy"
	platformpostgres "github.com/peergo/peergo/services/core/internal/platform/postgres"
)

// TestPostgresSicboWinsCurrentStreak pins the sicbo_wins metric to the CURRENT
// consecutive winning streak (a loss resets progress to zero), not the historic
// peak streak. It inserts a controlled win/loss sequence on an isolated DB and
// checks progress after each phase.
func TestPostgresSicboWinsCurrentStreak(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("PEERGO_TEST_CORE_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("pgxpool.New() error = %v", err)
	}
	t.Cleanup(pool.Close)
	if err := platformpostgres.RequireCurrentMigration(ctx, pool); err != nil {
		t.Fatalf("RequireCurrentMigration() error = %v", err)
	}
	economyRepository, err := economy.NewPostgresRepository(pool)
	if err != nil {
		t.Fatalf("economy repository: %v", err)
	}

	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load site timezone: %v", err)
	}
	local := time.Now().In(location)
	base := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, location).UTC()
	userID := insertMagicIntegrationUser(t, ctx, pool, "win-streak", base)

	// insertSettledBet inserts one drawn round with a single settled bet of the
	// requested outcome. Each stake (and win payout) gets a balanced ledger
	// transaction to satisfy the foreign keys without touching balances.
	seq := 0
	insertSettledBet := func(win bool) {
		t.Helper()
		seq++
		ts := base.Add(time.Duration(seq) * time.Minute)
		roundID := uuid.New()
		betID := uuid.New()
		requestID := uuid.New()

		stakeTx := uuid.New()
		stakeRef := "magic-it-stake:" + strings.ReplaceAll(stakeTx.String(), "-", "")
		stakeDigest := sha256.Sum256([]byte(stakeRef))
		if _, err := economyRepository.Record(ctx, economy.RecordCommand{
			TransactionID: stakeTx, TransactionType: economy.TransactionActivityReward,
			IdempotencyKey: stakeRef, SourceReference: stakeRef,
			PolicyRevision: "magic-integration-v1", PayloadSHA256: stakeDigest,
			OccurredAt: ts, RecordedAt: ts,
			Postings: []economy.PostingInput{
				{AccountID: economy.ActivityMintAccountID(), Amount: -100},
				{AccountID: userID, Amount: 100},
			},
		}); err != nil {
			t.Fatalf("stake transaction: %v", err)
		}

		var payoutTx *uuid.UUID
		var payout int64
		if win {
			id := uuid.New()
			payoutTx = &id
			payout = 195
			payoutRef := "magic-it-payout:" + strings.ReplaceAll(id.String(), "-", "")
			payoutDigest := sha256.Sum256([]byte(payoutRef))
			if _, err := economyRepository.Record(ctx, economy.RecordCommand{
				TransactionID: id, TransactionType: economy.TransactionActivityReward,
				IdempotencyKey: payoutRef, SourceReference: payoutRef,
				PolicyRevision: "magic-integration-v1", PayloadSHA256: payoutDigest,
				OccurredAt: ts, RecordedAt: ts,
				Postings: []economy.PostingInput{
					{AccountID: economy.ActivityMintAccountID(), Amount: -195},
					{AccountID: userID, Amount: 195},
				},
			}); err != nil {
				t.Fatalf("payout transaction: %v", err)
			}
		}

		seedDigest := sha256.Sum256([]byte(fmt.Sprintf("streak-seed-%d", seq)))
		seed := sha256.Sum256([]byte(fmt.Sprintf("streak-reveal-%d", seq)))
		odds, _ := json.Marshal(map[string]int{"big_small_bps": 19500})
		if _, err := pool.Exec(ctx, `
INSERT INTO economy.sicbo_rounds (
    id, status, seed_sha256, seed, odds, opens_at, lock_at, draw_at,
    dice_small, dice_middle, dice_large, total_stake, total_payout, bet_count,
    drawn_at, created_at, updated_at
) VALUES ($1, 'drawn', $2, $3, $4::jsonb, $5, $6, $6, 1, 2, 3, 100, $7, 1, $8, $8, $8)`,
			roundID, seedDigest[:], seed[:], odds, ts.Add(-2*time.Minute), ts.Add(-time.Minute), payout, ts); err != nil {
			t.Fatalf("insert round: %v", err)
		}
		if _, err := pool.Exec(ctx, `
INSERT INTO economy.sicbo_bets (
    id, request_id, round_id, user_id, bet_type, amount, odds_bps, payout,
    is_win, stake_transaction_id, payout_transaction_id, placed_at, drawn_at
) VALUES ($1, $2, $3, $4, 'big', 100, 19500, $5, $6, $7, $8, $9, $9)`,
			betID, requestID, roundID, userID, payout, win, stakeTx, payoutTx, ts); err != nil {
			t.Fatalf("insert bet: %v", err)
		}
	}

	metric := func(want int64, phase string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback(ctx)
		got, err := readMagicTaskMetric(ctx, tx, userID, TaskMetricSicboWins, base, time.Time{})
		if err != nil {
			t.Fatalf("readMagicTaskMetric(%s): %v", phase, err)
		}
		if got != want {
			t.Fatalf("%s: sicbo_wins = %d, want %d (current streak; a loss must reset to 0)", phase, got, want)
		}
	}

	// Four wins would be the historic peak, but a following loss must reset to 0.
	for i := 0; i < 4; i++ {
		insertSettledBet(true)
	}
	metric(4, "4 consecutive wins")

	insertSettledBet(false)
	metric(0, "loss breaks the 4-win streak")

	// Two more wins count only from the last loss: 2, not 6.
	insertSettledBet(true)
	insertSettledBet(true)
	metric(2, "2 wins after the loss")

	insertSettledBet(false)
	metric(0, "another loss resets again")

	// Five in a row reaches the "连续中奖 5 次" target.
	for i := 0; i < 5; i++ {
		insertSettledBet(true)
	}
	metric(5, "5 consecutive wins reaches target")
}
