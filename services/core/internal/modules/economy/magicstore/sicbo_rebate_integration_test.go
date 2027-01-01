package magicstore

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/economy"
	platformpostgres "github.com/peergo/peergo/services/core/internal/platform/postgres"
)

// TestPostgresSicboRebate drives the "comeback" daily rebate end to end on an
// isolated database: place bets in the local midday round, let it draw, then
// claim the rebate "tomorrow" and verify the ledger, replay and refusal paths.
func TestPostgresSicboRebate(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("PEERGO_TEST_CORE_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	repository, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresRepository() error = %v", err)
	}

	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load site timezone: %v", err)
	}
	local := time.Now().In(location)
	base, round := openSicboTestRound(t, ctx, repository, time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, location).UTC())
	const sicboRebateRateBPS = int64(3000)

	alice := insertMagicIntegrationUser(t, ctx, pool, "rebate-alice", base)
	bob := insertMagicIntegrationUser(t, ctx, pool, "rebate-bob", base)
	carol := insertMagicIntegrationUser(t, ctx, pool, "rebate-carol", base)
	outsider := insertMagicIntegrationUser(t, ctx, pool, "rebate-outsider", base)
	creditMagicIntegrationUser(t, ctx, economyRepository, alice, 10000, base)
	creditMagicIntegrationUser(t, ctx, economyRepository, bob, 10000, base)
	creditMagicIntegrationUser(t, ctx, economyRepository, carol, 10000, base)
	creditMagicIntegrationUser(t, ctx, economyRepository, outsider, 10000, base)
	// The rebate is a workgroup perk: alice, bob and carol are active members
	// (保种组), while outsider stays outside every workgroup.
	for _, member := range []uuid.UUID{alice, bob, carol} {
		grantMagicIntegrationMembership(t, ctx, pool, member, "retention", base)
	}

	// Non-members are refused before any loss is even considered.
	if _, err := repository.ClaimSicboRebate(ctx, outsider, base); !errors.Is(err, ErrSicboRebateGroupOnly) {
		t.Fatalf("ClaimSicboRebate(outsider) error = %v, want ErrSicboRebateGroupOnly", err)
	}

	// Same-day claim before any settled loss: unavailable.
	if _, err := repository.ClaimSicboRebate(ctx, carol, base); !errors.Is(err, ErrSicboRebateUnavailable) {
		t.Fatalf("ClaimSicboRebate(same day) error = %v, want ErrSicboRebateUnavailable", err)
	}

	// Alice bets big, Bob bets small in the same round: one of them loses
	// (or both lose on a triple), which guarantees a rebate candidate.
	aliceBet, err := repository.PlaceSicboBet(ctx, SicboCommand{
		RequestID: uuid.New(), RoundID: round.ID, UserID: alice, BetType: SicboBig, Amount: 1000, Now: base,
	})
	if err != nil {
		t.Fatalf("PlaceSicboBet(alice) error = %v", err)
	}
	bobBet, err := repository.PlaceSicboBet(ctx, SicboCommand{
		RequestID: uuid.New(), RoundID: round.ID, UserID: bob, BetType: SicboSmall, Amount: 1000, Now: base.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("PlaceSicboBet(bob) error = %v", err)
	}
	if aliceBet.Bet.RoundID != bobBet.Bet.RoundID {
		t.Fatalf("expected both bets in one round, got %s and %s", aliceBet.Bet.RoundID, bobBet.Bet.RoundID)
	}
	if drawn, err := repository.DrawDueSicboRound(ctx, base.Add(2*time.Minute)); err != nil || !drawn.Drawn {
		t.Fatalf("DrawDueSicboRound() = %v, %v", drawn, err)
	}

	houseBefore := gameHouseBalance(t, ctx, pool)
	nextDay := base.Add(24 * time.Hour)

	type candidate struct {
		user   uuid.UUID
		loss   int64
		rebate int64
	}
	candidates := make([]candidate, 0, 2)
	profitable := make([]uuid.UUID, 0, 2)
	for _, bet := range []SicboBet{aliceBet.Bet, bobBet.Bet} {
		var payout int64
		if err := pool.QueryRow(ctx, `
SELECT COALESCE(payout, 0) FROM economy.sicbo_bets WHERE id = $1`, bet.ID).Scan(&payout); err != nil {
			t.Fatalf("read settled payout: %v", err)
		}
		loss := bet.Amount - payout
		if loss > 0 {
			candidates = append(candidates, candidate{user: bet.UserID, loss: loss, rebate: loss * sicboRebateRateBPS / 10000})
		} else {
			profitable = append(profitable, bet.UserID)
		}
	}
	if len(candidates) == 0 {
		t.Fatalf("expected at least one losing side in the round")
	}

	// Profitable members cannot claim.
	// Non-members never see a loss or an amount, even after a losing night.
	if status, err := repository.GamesOverview(ctx, outsider, nextDay); err != nil {
		t.Fatalf("GamesOverview(outsider) error = %v", err)
	} else if status.SicboRebate.Eligible || status.SicboRebate.Loss != 0 || status.SicboRebate.Amount != 0 || status.SicboRebate.Claimed {
		t.Fatalf("outsider SicboRebate status = %+v, want ineligible with zeroed loss/amount", status.SicboRebate)
	}
	for _, user := range profitable {
		if _, err := repository.ClaimSicboRebate(ctx, user, nextDay); !errors.Is(err, ErrSicboRebateUnavailable) {
			t.Fatalf("ClaimSicboRebate(profitable) error = %v, want ErrSicboRebateUnavailable", err)
		}
	}

	var totalRebate int64
	for _, c := range candidates {
		overview, err := repository.GamesOverview(ctx, c.user, nextDay)
		if err != nil {
			t.Fatalf("GamesOverview() error = %v", err)
		}
		status := overview.SicboRebate
		if !status.Eligible || status.Loss != c.loss || status.Amount != c.rebate || status.RateBPS != sicboRebateRateBPS || status.Claimed {
			t.Fatalf("SicboRebate status = %+v, want eligible loss=%d amount=%d", status, c.loss, c.rebate)
		}
		balanceBefore := overview.MagicBalance
		receipt, err := repository.ClaimSicboRebate(ctx, c.user, nextDay)
		if err != nil || receipt.Replayed || receipt.Amount != c.rebate || receipt.BalanceAfter != balanceBefore+c.rebate {
			t.Fatalf("ClaimSicboRebate() = %+v, %v; want amount=%d balance=%d", receipt, err, c.rebate, balanceBefore+c.rebate)
		}
		if receipt.Date != sicboRebateDayKey(nextDay, location) {
			t.Fatalf("ClaimSicboRebate date = %q", receipt.Date)
		}
		replay, err := repository.ClaimSicboRebate(ctx, c.user, nextDay.Add(time.Hour))
		if err != nil || !replay.Replayed || replay.Amount != c.rebate || replay.BalanceAfter != receipt.BalanceAfter {
			t.Fatalf("ClaimSicboRebate(replay) = %+v, %v", replay, err)
		}
		after, err := repository.GamesOverview(ctx, c.user, nextDay.Add(time.Hour))
		if err != nil || !after.SicboRebate.Claimed || after.SicboRebate.ClaimedAmount != c.rebate {
			t.Fatalf("overview after claim rebate = %+v, %v", after.SicboRebate, err)
		}
		totalRebate += c.rebate
	}
	if houseAfter := gameHouseBalance(t, ctx, pool); houseAfter != houseBefore-totalRebate {
		t.Fatalf("game house balance = %d, want %d (rebates %d)", houseAfter, houseBefore-totalRebate, totalRebate)
	}
}

// grantMagicIntegrationMembership inserts an active staff-granted workgroup
// membership so the user counts as 组里人 for the rebate perk.
func grantMagicIntegrationMembership(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID, groupKind string, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
INSERT INTO workgroups.memberships (id, group_kind, user_id, status, source, version, started_at, updated_at)
VALUES ($1, $2, $3, 'active', 'staff', 1, $4, $4)`, uuid.New(), groupKind, userID, at); err != nil {
		t.Fatalf("grant workgroup membership: %v", err)
	}
}

// Integration tests share one database. Finish an earlier test's open round
// and begin with a full, known betting window.
func openSicboTestRound(t *testing.T, ctx context.Context, repository *PostgresRepository, base time.Time) (time.Time, SicboRound) {
	t.Helper()
	if err := repository.pool.QueryRow(ctx, `SELECT GREATEST($1::timestamptz, max(draw_at)) FROM economy.sicbo_rounds WHERE status = 'open'`, base).Scan(&base); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.DrawDueSicboRound(ctx, base); err != nil {
		t.Fatal(err)
	}
	round, err := scanSicboRound(repository.pool.QueryRow(ctx, `SELECT `+sicboRoundColumns+` FROM economy.sicbo_rounds WHERE status = 'open'`))
	if err != nil {
		t.Fatal(err)
	}
	return base, round
}

func sicboRebateDayKey(now time.Time, location *time.Location) string {
	dayKey, _, _ := sicboRebateWindow(now, location)
	return dayKey
}

func gameHouseBalance(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int64 {
	t.Helper()
	var balance int64
	if err := pool.QueryRow(ctx, `SELECT balance FROM economy.magic_accounts WHERE id = $1`, economy.MagicGameHouseID()).Scan(&balance); err != nil {
		t.Fatalf("read game house balance: %v", err)
	}
	return balance
}

func TestPostgresSicboSettings(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("PEERGO_TEST_CORE_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := platformpostgres.RequireCurrentMigration(ctx, pool); err != nil {
		t.Fatal(err)
	}
	repo, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	original, version, _, err := readSettings(ctx, pool, false)
	if err != nil {
		t.Fatal(err)
	}
	local := time.Now().In(original.location())
	base, round := openSicboTestRound(t, ctx, repo, time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, local.Location()).UTC())
	member := insertMagicIntegrationUser(t, ctx, pool, "settings", base)
	creditMagicIntegrationUser(t, ctx, repo.economy, member, 1000, base)
	save := func(settings Settings) {
		t.Helper()
		next, err := repo.UpdateSettings(ctx, UpdateSettingsCommand{
			Settings: settings, ExpectedVersion: version, Reason: "Sicbo integration settings test",
			ActorID: member, DecisionID: uuid.New(), OccurredAt: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		version = next.Version
	}
	cfg := original
	cfg.Sicbo.MinimumBet, cfg.Sicbo.MaximumBet, cfg.Sicbo.DailyBetLimit = 20, 99, 1
	cfg.Sicbo.RebateBPS, cfg.Sicbo.RebateWorkgroupOnly = 2500, false
	cfg.Sicbo.RoundSeconds, cfg.Sicbo.LockSeconds = 30, 5
	cfg.Sicbo.Odds.NumberTripleBPS = 80000
	cfg.Tasks = []TaskDefinition{{
		Code: "config-bet", Title: "配置任务", Icon: "试", Description: "完成一次下注",
		Metric: TaskMetricSicboBets, Target: 1, Reward: 123, Cycle: TaskCycleOnce,
	}}
	save(cfg)
	defer save(original)
	if _, err := repo.AcceptMagicTask(ctx, member, "config-bet", base); err != nil {
		t.Fatal(err)
	}
	// Choose a losing pick deterministically using the test database's seed.
	pick := "111"
	if DrawSicboDice(round.Seed, round.ID) == (SicboDice{1, 1, 1}) {
		pick = "222"
	}
	bet := SicboCommand{RequestID: uuid.New(), RoundID: round.ID, UserID: member, BetType: SicboNumber, BetNumber: pick, Now: base}
	for _, amount := range []int64{19, 100} {
		bet.Amount = amount
		if _, err := repo.PlaceSicboBet(ctx, bet); !errors.Is(err, ErrInput) {
			t.Fatalf("bet %d outside configured range: %v", amount, err)
		}
	}
	bet.Amount = 40
	receipt, err := repo.PlaceSicboBet(ctx, bet)
	if err != nil || receipt.Bet.OddsBPS != round.Odds.NumberTripleBPS {
		t.Fatalf("in-flight odds changed: %+v %v", receipt, err)
	}
	if _, err := repo.ClaimMagicTask(ctx, member, "config-bet", base); err != nil {
		t.Fatal(err)
	}
	cfg.Tasks[0].Reward = 456
	save(cfg)
	if old, err := repo.ClaimMagicTask(ctx, member, "config-bet", base); err != nil || !old.Replayed || old.Reward != 123 {
		t.Fatalf("task replay after reward change: %+v %v", old, err)
	}
	if drawn, err := repo.DrawDueSicboRound(ctx, round.DrawAt); err != nil || !drawn.Drawn || !drawn.NextDrawAt.Equal(round.DrawAt.Add(30*time.Second)) {
		t.Fatalf("draw: %v %v", drawn, err)
	}
	view, err := repo.GamesOverview(ctx, member, round.DrawAt)
	if err != nil {
		t.Fatal(err)
	}
	next := view.SicboCurrentRound
	if len(view.MagicTasks) != 1 || view.MagicTasks[0].Reward != 123 || view.MagicTasks[0].State != MagicTaskCompleted {
		t.Fatalf("task history after reward change = %+v", view.MagicTasks)
	}
	if next == nil || len(next.Seed) != 0 || next.LockAt.Sub(next.OpensAt) != 25*time.Second ||
		next.DrawAt.Sub(next.OpensAt) != 30*time.Second || next.Odds != cfg.Sicbo.Odds {
		t.Fatal("new round did not snapshot the updated timing and odds, or revealed its seed early")
	}
	bet.Now, bet.RequestID = round.DrawAt, uuid.New()
	if _, err := repo.PlaceSicboBet(ctx, bet); !errors.Is(err, ErrSicboClosed) {
		t.Fatalf("old round accepted after rollover: %v", err)
	}
	bet.RoundID = next.ID
	if _, err := repo.PlaceSicboBet(ctx, bet); !errors.Is(err, ErrSicboDailyBetLimit) {
		t.Fatalf("daily limit: %v", err)
	}
	cfg.Sicbo.Enabled = false
	save(cfg)
	if _, err := repo.PlaceSicboBet(ctx, bet); !errors.Is(err, ErrGameDisabled) {
		t.Fatalf("disabled bet: %v", err)
	}
	if drawn, err := repo.DrawDueSicboRound(ctx, next.DrawAt); err != nil || !drawn.Drawn || !drawn.NextDrawAt.IsZero() {
		t.Fatalf("open round must still settle while disabled: %v %v", drawn, err)
	}
	var rounds int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM economy.sicbo_rounds WHERE status = 'open'`).Scan(&rounds); err != nil || rounds != 0 {
		t.Fatalf("disabled game opened another round: %d %v", rounds, err)
	}
	cfg.Sicbo.Enabled = true
	rate := cfg.Sicbo.RebateBPS
	cfg.Sicbo.RebateBPS = 0
	save(cfg)
	tomorrow := base.Add(24 * time.Hour)
	if _, err := repo.ClaimSicboRebate(ctx, member, tomorrow); !errors.Is(err, ErrGameDisabled) {
		t.Fatalf("disabled rebate: %v", err)
	}
	cfg.Sicbo.RebateBPS = rate
	save(cfg)
	if rebate, err := repo.ClaimSicboRebate(ctx, member, tomorrow); err != nil || rebate.Amount != 10 {
		t.Fatalf("25%% rebate for non-workgroup member: %+v %v", rebate, err)
	}
	cfg.Sicbo.RebateWorkgroupOnly = true
	save(cfg)
	history, err := repo.GamesOverview(ctx, member, tomorrow)
	if err != nil || history.SicboRebate.Eligible || !history.SicboRebate.Claimed || history.SicboRebate.ClaimedAmount != 10 {
		t.Fatalf("rebate history after eligibility change = %+v %v", history.SicboRebate, err)
	}
}
