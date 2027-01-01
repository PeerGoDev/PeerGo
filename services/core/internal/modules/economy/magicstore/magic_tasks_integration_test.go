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

// TestPostgresMagicTasks drives growth tasks end to end on an isolated
// database: accept, live progress from sicbo bets, claim, replay, refusal
// paths and the balanced ledger credit from the game house account.
func TestPostgresMagicTasks(t *testing.T) {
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

	erin := insertMagicIntegrationUser(t, ctx, pool, "task-erin", base)
	creditMagicIntegrationUser(t, ctx, economyRepository, erin, 5000, base)

	if _, err := repository.AcceptMagicTask(ctx, erin, "no-such-task", base); !errors.Is(err, ErrMagicTaskNotFound) {
		t.Fatalf("AcceptMagicTask(unknown) error = %v, want ErrMagicTaskNotFound", err)
	}
	if _, err := repository.ClaimMagicTask(ctx, erin, "first-bet", base); !errors.Is(err, ErrMagicTaskNotAccepted) {
		t.Fatalf("ClaimMagicTask(before accept) error = %v, want ErrMagicTaskNotAccepted", err)
	}

	// first-bet is monthly, ten-bets is monthly, hundred-bets is one-time.
	accepted, err := repository.AcceptMagicTask(ctx, erin, "first-bet", base)
	if err != nil || accepted.State != MagicTaskInProgress || accepted.Progress != 0 || accepted.Target != 1 || accepted.Reward != 100 {
		t.Fatalf("AcceptMagicTask() = %+v, %v", accepted, err)
	}
	again, err := repository.AcceptMagicTask(ctx, erin, "first-bet", base.Add(time.Second))
	if err != nil || !again.Replayed || again.State != MagicTaskInProgress {
		t.Fatalf("AcceptMagicTask(replay) = %+v, %v", again, err)
	}
	if _, err := repository.AcceptMagicTask(ctx, erin, "ten-bets", base); err != nil {
		t.Fatalf("AcceptMagicTask(ten-bets) error = %v", err)
	}
	if _, err := repository.ClaimMagicTask(ctx, erin, "ten-bets", base); !errors.Is(err, ErrMagicTaskIncomplete) {
		t.Fatalf("ClaimMagicTask(incomplete) error = %v, want ErrMagicTaskIncomplete", err)
	}

	// Placing one sicbo bet after accepting completes "first-bet".
	command := SicboCommand{RequestID: uuid.New(), RoundID: round.ID, UserID: erin, BetType: SicboBig, Amount: 10, Now: base}
	stale := command
	stale.RoundID = uuid.New()
	if _, err := repository.PlaceSicboBet(ctx, stale); !errors.Is(err, ErrSicboClosed) {
		t.Fatalf("stale round accepted: %v", err)
	}
	locked := command
	locked.Now = round.LockAt
	if _, err := repository.PlaceSicboBet(ctx, locked); !errors.Is(err, ErrSicboClosed) {
		t.Fatalf("locked round accepted: %v", err)
	}
	first, err := repository.PlaceSicboBet(ctx, command)
	if err != nil {
		t.Fatalf("PlaceSicboBet() error = %v", err)
	}
	if _, err := repository.PlaceSicboBet(ctx, stale); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("reused request ID for different round: %v", err)
	}
	duplicate := command
	duplicate.RequestID = uuid.New()
	if _, err := repository.PlaceSicboBet(ctx, duplicate); !errors.Is(err, ErrSicboBetLimit) {
		t.Fatalf("second bet in same round: %v", err)
	}
	if drawn, err := repository.DrawDueSicboRound(ctx, base.Add(2*time.Minute)); err != nil || !drawn.Drawn {
		t.Fatalf("DrawDueSicboRound() = %v, %v", drawn, err)
	}
	command.Now = base.Add(2 * time.Minute)
	if receipt, err := repository.PlaceSicboBet(ctx, command); err != nil || !receipt.Replayed || receipt.Bet.ID != first.Bet.ID || receipt.Bet.Payout == nil {
		t.Fatalf("replay after settlement = %+v, %v", receipt, err)
	}

	overview, err := repository.GamesOverview(ctx, erin, base.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("GamesOverview() error = %v", err)
	}
	byCode := make(map[string]MagicTaskProgress, len(overview.MagicTasks))
	for _, task := range overview.MagicTasks {
		byCode[task.Code] = task
	}
	if len(overview.MagicTasks) != len(defaultMagicTasks()) {
		t.Fatalf("magic tasks count = %d, want %d", len(overview.MagicTasks), len(defaultMagicTasks()))
	}
	if task := byCode["first-bet"]; task.State != MagicTaskClaimable || task.Progress != 1 || task.Cycle != TaskCycleMonthly {
		t.Fatalf("first-bet progress = %+v, want claimable at 1 (monthly)", task)
	}
	if task := byCode["ten-bets"]; task.State != MagicTaskInProgress || task.Progress != 1 || task.Target != 10 {
		t.Fatalf("ten-bets progress = %+v, want in_progress at 1/10", task)
	}
	if task := byCode["hundred-bets"]; task.Cycle != TaskCycleOnce {
		t.Fatalf("hundred-bets cycle = %s, want once", task.Cycle)
	}
	// Accept the one-time task so we can prove it does not reset next month.
	if _, err := repository.AcceptMagicTask(ctx, erin, "hundred-bets", base); err != nil {
		t.Fatalf("AcceptMagicTask(hundred-bets) error = %v", err)
	}
	if task := byCode["stake-1k"]; task.State != MagicTaskAvailable || task.Progress != 0 {
		t.Fatalf("stake-1k progress = %+v, want available at 0", task)
	}

	houseBefore := gameHouseBalance(t, ctx, pool)
	balanceBefore := overview.MagicBalance
	receipt, err := repository.ClaimMagicTask(ctx, erin, "first-bet", base.Add(3*time.Minute))
	if err != nil || receipt.Replayed || receipt.State != MagicTaskCompleted || receipt.Reward != 100 || receipt.BalanceAfter != balanceBefore+100 {
		t.Fatalf("ClaimMagicTask() = %+v, %v; want reward 100 balance %d", receipt, err, balanceBefore+100)
	}
	replay, err := repository.ClaimMagicTask(ctx, erin, "first-bet", base.Add(4*time.Minute))
	if err != nil || !replay.Replayed || replay.Reward != 100 || replay.BalanceAfter != receipt.BalanceAfter {
		t.Fatalf("ClaimMagicTask(replay) = %+v, %v", replay, err)
	}
	if houseAfter := gameHouseBalance(t, ctx, pool); houseAfter != houseBefore-100 {
		t.Fatalf("game house balance = %d, want %d", houseAfter, houseBefore-100)
	}

	after, err := repository.GamesOverview(ctx, erin, base.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("GamesOverview(after claim) error = %v", err)
	}
	for _, task := range after.MagicTasks {
		if task.Code == "first-bet" && (task.State != MagicTaskCompleted || task.Progress != 1) {
			t.Fatalf("first-bet after claim = %+v, want completed at 1/1", task)
		}
	}
	if after.MagicBalance != balanceBefore+100 {
		t.Fatalf("balance after claim = %d, want %d", after.MagicBalance, balanceBefore+100)
	}

	// ---- Cross-month behavior ----
	// "first-bet" is monthly: next month it resets to available and can be
	// accepted and claimed again. "hundred-bets" is one-time: it keeps its
	// accepted progress into next month instead of resetting to available.
	nextMonth := base.AddDate(0, 1, 0)
	nextOverview, err := repository.GamesOverview(ctx, erin, nextMonth)
	if err != nil {
		t.Fatalf("GamesOverview(next month) error = %v", err)
	}
	nextByCode := make(map[string]MagicTaskProgress, len(nextOverview.MagicTasks))
	for _, task := range nextOverview.MagicTasks {
		nextByCode[task.Code] = task
	}
	if task := nextByCode["first-bet"]; task.State != MagicTaskAvailable || task.Progress != 0 {
		t.Fatalf("first-bet next month = %+v, want available/0 (monthly reset)", task)
	}
	if task := nextByCode["hundred-bets"]; task.State != MagicTaskInProgress || task.Progress != 1 {
		t.Fatalf("hundred-bets next month = %+v, want in_progress/1 (one-time keeps progress)", task)
	}

	// Re-accept monthly task in the new month: fresh progress, not a replay.
	reaccepted, err := repository.AcceptMagicTask(ctx, erin, "first-bet", nextMonth)
	if err != nil || reaccepted.State != MagicTaskInProgress || reaccepted.Progress != 0 {
		t.Fatalf("AcceptMagicTask(next month) = %+v, %v", reaccepted, err)
	}
	// Re-accepting a one-time task in a later month is a no-op replay: it keeps
	// the original progress row (empty period) instead of starting a new cycle.
	onceReplay, err := repository.AcceptMagicTask(ctx, erin, "hundred-bets", nextMonth)
	if err != nil || onceReplay.State != MagicTaskInProgress || onceReplay.Progress != 1 {
		t.Fatalf("AcceptMagicTask(one-time, next month) = %+v, %v; want replayed progress 1", onceReplay, err)
	}

	// The month boundary must produce a distinct period/key so a claim in a
	// later month is a brand-new ledger transaction rather than a replay.
	thisPeriod, _ := magicTaskPeriod(base, location, TaskCycleMonthly)
	nextPeriod, _ := magicTaskPeriod(nextMonth, location, TaskCycleMonthly)
	if thisPeriod == "" || nextPeriod == "" || thisPeriod == nextPeriod {
		t.Fatalf("month periods = %q / %q, want two distinct non-empty YYYY-MM keys", thisPeriod, nextPeriod)
	}
	if keyThis := magicTaskKey(erin, "first-bet", thisPeriod); keyThis == magicTaskKey(erin, "first-bet", nextPeriod) {
		t.Fatalf("monthly idempotency keys must differ across months: %s", keyThis)
	}
	// One-time tasks always use an empty period and a permanent key.
	oncePeriod, _ := magicTaskPeriod(nextMonth, location, TaskCycleOnce)
	if oncePeriod != "" {
		t.Fatalf("one-time period = %q, want empty", oncePeriod)
	}
}
