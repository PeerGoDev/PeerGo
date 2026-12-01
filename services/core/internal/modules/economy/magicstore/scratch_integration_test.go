package magicstore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
	"github.com/peergo/peergo/services/core/internal/modules/economy/medals"
)

func TestPostgresScratchRewardsAndFrozenPool(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repository, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := economy.NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	userID := insertMagicIntegrationUser(t, ctx, pool, "scratch-rewards", now)
	creditMagicIntegrationUser(t, ctx, ledger, userID, 100_000, now)
	current, err := repository.AdminOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	original := current.Settings
	update := func(settings Settings) {
		t.Helper()
		var err error
		current, err = repository.UpdateSettings(ctx, UpdateSettingsCommand{
			Settings: settings, ExpectedVersion: current.Version, Reason: "验证刮刮乐规则和权益发放",
			ActorID: userID, DecisionID: uuid.New(), OccurredAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	settings := original
	settings.Scratch.Prizes = []ScratchPrize{
		{Label: "补签卡", Kind: ScratchMakeup, Payout: 2_000, Weight: 10_000},
		{Label: "谢谢参与", Kind: ScratchNone},
	}
	settings.Scratch.Price = 5_000
	update(settings)
	defer update(original)
	pack, err := repository.BuyScratchPack(ctx, uuid.New(), userID, 1, current.Version, now)
	if err != nil || pack.Cost != 5_000 {
		t.Fatalf("purchase frozen makeup pool: %+v, %v", pack, err)
	}

	settings.Scratch.Prizes = []ScratchPrize{
		{Label: "万里挑一勋章", Kind: ScratchMedal, Payout: 1, Weight: 9_999},
		{Label: "谢谢参与", Kind: ScratchNone, Weight: 1},
	}
	settings.Scratch.Price = 1_000
	update(settings)
	card, err := repository.PlayScratch(ctx, uuid.New(), userID, now)
	if err != nil || card.Card.RewardKind != ScratchMakeup || card.Card.Price != 5_000 || card.Card.Prize != 0 {
		t.Fatalf("draw preserved purchased prize pool: %+v, %v", card, err)
	}
	if held, err := itemQuantity(ctx, pool, userID, ItemMakeupCard); err != nil || held != 1 {
		t.Fatalf("makeup inventory = %d, %v", held, err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := adjustItem(ctx, tx, userID, ItemMakeupCard, 6, "scratch-test:"+uuid.NewString(), now); err != nil {
		t.Fatal(err)
	}
	if err := writeNameStyle(ctx, tx, userID, NameStyleSolid, "teal", now.AddDate(0, 0, 29), now); err != nil {
		t.Fatal(err)
	}
	award := func(prize ScratchPrize) ScratchCard {
		t.Helper()
		card := ScratchCard{ID: uuid.New(), RewardKind: prize.Kind}
		if err := applyScratchReward(ctx, tx, userID, &card, prize, now); err != nil {
			t.Fatal(err)
		}
		return card
	}
	if card := award(ScratchPrize{Kind: ScratchMakeup, Payout: 2_000}); card.RewardKind != ScratchMagic || card.Prize != 2_000 {
		t.Fatalf("makeup cap fallback: %+v", card)
	}
	name := ScratchPrize{Kind: ScratchName, Days: 7, Payout: 45_000}
	if card := award(name); card.RewardUntil == nil || !card.RewardUntil.Equal(now.AddDate(0, 0, 30)) {
		t.Fatalf("solid capped at 30 days: %+v", card)
	}
	if card := award(name); card.RewardKind != ScratchMagic || card.Prize != 45_000 {
		t.Fatalf("full solid cap fallback: %+v", card)
	}
	if err := writeNameStyle(ctx, tx, userID, NameStyleGradient, "aurora", now.AddDate(0, 0, 1), now); err != nil {
		t.Fatal(err)
	}
	if card := award(ScratchPrize{Kind: ScratchName, Days: 1, Payout: 6_500}); card.RewardKind != ScratchMagic || card.Prize != 6_500 {
		t.Fatalf("gradient fallback: %+v", card)
	}
	if card := award(ScratchPrize{Kind: ScratchVIP, Days: 1, Payout: 16_000}); card.RewardUntil == nil || !card.RewardUntil.Equal(now.AddDate(0, 0, 1)) {
		t.Fatalf("VIP from scratch: %+v", card)
	}
	if err := medals.GrantScratchMedal(ctx, tx, userID, now); err != nil {
		t.Fatal(err)
	}
	if err := medals.GrantScratchMedal(ctx, tx, userID, now); !errors.Is(err, medals.ErrAlreadyOwned) {
		t.Fatalf("duplicate medal: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := repository.BuyScratchPack(ctx, uuid.New(), userID, 1, current.Version, now); err != nil {
		t.Fatal(err)
	}
	card, err = repository.PlayScratch(ctx, uuid.New(), userID, now)
	if err != nil || card.Card.RewardKind != ScratchNone || card.Card.Prize != 0 {
		t.Fatalf("owned medal must resolve to remaining pool: %+v, %v", card, err)
	}
}
