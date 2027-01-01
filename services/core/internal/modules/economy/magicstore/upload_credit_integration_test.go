package magicstore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/traffic"
)

func TestPostgresMagicShopUploadCredit(t *testing.T) {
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
	projection, err := traffic.NewPostgresRepository(pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	current, err := repository.AdminOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	original := current.Settings
	now := time.Now().UTC().Truncate(time.Microsecond)
	userID := insertMagicIntegrationUser(t, ctx, pool, "upload", now)
	creditMagicIntegrationUser(t, ctx, repository.economy, userID, 200_000, now)
	update := func(settings Settings) {
		t.Helper()
		next, err := repository.UpdateSettings(ctx, UpdateSettingsCommand{
			Settings: settings, ExpectedVersion: current.Version, Reason: "集成测试魔力兑换有效上传量",
			ActorID: userID, DecisionID: uuid.New(), OccurredAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		current = next
	}
	reject := func(command PurchaseCommand, want error) {
		t.Helper()
		if _, err := repository.Purchase(ctx, command); !errors.Is(err, want) {
			t.Fatalf("purchase returned %v, want %v", err, want)
		}
	}
	checkTraffic := func(want int64) {
		t.Helper()
		summary, err := projection.Overview(ctx, userID, 20)
		if err != nil || summary.Totals.CreditedUploaded != want || summary.Totals.RawUploaded != 0 ||
			summary.Totals.EntryCount != 0 || summary.Totals.LastSettledAt != nil ||
			len(summary.Entries) != 0 || len(summary.TorrentActivity) != 0 {
			t.Fatalf("effective upload should be %d with no tracker activity: %+v, %v", want, summary, err)
		}
	}

	price, gib := int64(1000), 1024
	command := PurchaseCommand{
		RequestID: uuid.New(), UserID: userID, Now: now, ItemKey: ItemUploadCredit,
		Quantity: 2, ExpectedUnitPrice: &price, ExpectedUploadGiB: &gib,
	}
	reject(command, ErrShopDisabled)
	settings := original
	settings.UploadCredit = UploadCreditItem{Enabled: true, Price: price, GiB: gib, MonthlyLimit: 3}
	update(settings)
	defer update(original)

	stalePrice, staleGiB := price-1, gib-1
	stale := command
	stale.ExpectedUnitPrice = &stalePrice
	reject(stale, ErrShopPriceChanged)
	stale = command
	stale.ExpectedUploadGiB = &staleGiB
	reject(stale, ErrShopPriceChanged)
	first, err := repository.Purchase(ctx, command)
	if err != nil || first.Replayed || first.Order.UploadGiB == nil || *first.Order.UploadGiB != 2048 ||
		first.Order.TotalPrice != 2000 || first.BalanceAfter != 198_000 {
		t.Fatalf("purchase: %+v, %v", first, err)
	}
	reject(stale, ErrIdempotencyConflict)
	checkTraffic(2 << 40)
	var after, amount int64
	if err := pool.QueryRow(ctx, `
SELECT orders.credited_uploaded_after, ledger.amount
FROM economy.magic_shop_orders AS orders
JOIN economy.magic_ledger_entries AS ledger ON ledger.transaction_id = orders.magic_transaction_id
    AND ledger.user_id = orders.user_id
WHERE orders.id = $1`, first.Order.ID).Scan(&after, &amount); err != nil || after != 2<<40 || amount != -2000 {
		t.Fatalf("order and ledger: upload after = %d, debit = %d, err = %v", after, amount, err)
	}

	// Only one credit remains this month, even for simultaneous distinct orders.
	results := make(chan error, 4)
	for range cap(results) {
		next := command
		next.RequestID, next.Quantity = uuid.New(), 1
		go func() {
			_, err := repository.Purchase(ctx, next)
			results <- err
		}()
	}
	var accepted int
	for range cap(results) {
		if err := <-results; err == nil {
			accepted++
		} else if !errors.Is(err, ErrMonthlyLimit) {
			t.Errorf("concurrent purchase: %v", err)
		}
	}
	shop, err := repository.ShopOverview(ctx, userID, now)
	if err != nil || accepted != 1 || shop.UploadCreditsPurchasedThisMonth != 3 ||
		len(shop.RecentOrders) != 2 || shop.MagicBalance != 197_000 {
		t.Fatalf("monthly limit: accepted=%d, shop=%+v, err=%v", accepted, shop, err)
	}
	checkTraffic(3 << 40)
	zone := settings.location()
	nextMonth := monthStart(now, zone).In(zone).AddDate(0, 1, 0).UTC()
	if shop, err := repository.ShopOverview(ctx, userID, nextMonth); err != nil || shop.UploadCreditsPurchasedThisMonth != 0 {
		t.Fatalf("site-local month rollover: %+v, %v", shop, err)
	}

	settings.UploadCredit.GiB = maximumUploadGiB
	settings.UploadCredit.MonthlyLimit = 0
	update(settings)
	replay, err := repository.Purchase(ctx, command)
	if err != nil || !replay.Replayed || replay.Order.ID != first.Order.ID || replay.Order.UploadGiB == nil || *replay.Order.UploadGiB != 2048 {
		t.Fatalf("replay after reconfiguration: %+v, %v", replay, err)
	}
	command.RequestID, command.Quantity = uuid.New(), 100
	command.ExpectedUploadGiB = &settings.UploadCredit.GiB
	bulk, err := repository.Purchase(ctx, command)
	if err != nil || bulk.Order.UploadGiB == nil || *bulk.Order.UploadGiB != 104_857_600 || bulk.BalanceAfter != 97_000 {
		t.Fatalf("largest allowed purchase: %+v, %v", bulk, err)
	}
	command.RequestID = uuid.New()
	reject(command, ErrInsufficientMagic)
	checkTraffic((3 << 40) + (100 << 50))

	// A credit failure after recording the payment must roll back all effects.
	full := insertMagicIntegrationUser(t, ctx, pool, "full", now)
	creditMagicIntegrationUser(t, ctx, repository.economy, full, 1000, now)
	if _, err := pool.Exec(ctx, `
INSERT INTO traffic.user_totals (user_id, credited_uploaded, updated_at)
VALUES ($1, 9223372036854775807, $2)`, full, now); err != nil {
		t.Fatal(err)
	}
	command.UserID, command.Quantity = full, 1
	reject(command, ErrUploadCreditLimit)
	if shop, err := repository.ShopOverview(ctx, full, now); err != nil || shop.MagicBalance != 1000 || len(shop.RecentOrders) != 0 {
		t.Fatalf("partial purchase after credit overflow: %+v, %v", shop, err)
	}
}
