package medals

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

func TestSicboGrantRequiresCalendarExpiry(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	end := now.AddDate(0, 0, 1)
	cmd := GrantCommand{RequestID: uuid.New(), UserID: uuid.New(), ActorID: uuid.New(), MedalID: 182, OccurredAt: now,
		SicboSlot: "daily", ExpiresAt: &end, Reason: "自动颁发骰宝称号测试勋章。"}
	if !validSicboGrant(cmd) {
		t.Fatal("valid title command rejected")
	}
	for _, expiry := range []*time.Time{nil, &now} {
		cmd.ExpiresAt = expiry
		if validSicboGrant(cmd) {
			t.Fatalf("accepted invalid expiry %v", expiry)
		}
	}
	cmd.ExpiresAt = &end
	cmd.SicboSlot = "weekly"
	if validSicboGrant(cmd) {
		t.Fatal("accepted unknown title slot")
	}
}

func TestSicboGrantBatchRequiresOneMemberAndBoundary(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	dayEnd, monthEnd := now.AddDate(0, 0, 1), now.AddDate(0, 1, 0)
	daily := GrantCommand{RequestID: uuid.New(), UserID: uuid.New(), ActorID: uuid.New(), MedalID: 101, OccurredAt: now,
		SicboSlot: "daily", ExpiresAt: &dayEnd, Reason: "自动颁发骰宝称号测试勋章。"}
	monthly := daily
	monthly.SicboSlot, monthly.MedalID, monthly.RequestID, monthly.ExpiresAt = "monthly", 102, uuid.New(), &monthEnd
	if !validSicboBatch([]GrantCommand{daily, monthly}) || !validSicboBatch([]GrantCommand{monthly}) {
		t.Fatal("valid batch rejected")
	}
	alsoMonthly := monthly
	alsoMonthly.MedalID, alsoMonthly.RequestID = 103, uuid.New()
	thirdMonthly := monthly
	thirdMonthly.MedalID, thirdMonthly.RequestID = 104, uuid.New()
	if !validSicboBatch([]GrantCommand{daily, monthly, alsoMonthly}) {
		t.Fatal("a member can win both monthly titles")
	}
	if validSicboBatch(nil) || validSicboBatch([]GrantCommand{monthly, alsoMonthly, thirdMonthly}) {
		t.Fatal("invalid batch size accepted")
	}
	for field, mutate := range map[string]func(*GrantCommand){
		"recipient": func(c *GrantCommand) { c.UserID = uuid.New() },
		"actor":     func(c *GrantCommand) { c.ActorID = uuid.New() },
		"boundary":  func(c *GrantCommand) { c.OccurredAt = now.Add(time.Microsecond) },
		"slot":      func(c *GrantCommand) { c.SicboSlot = "invalid" },
		"medal":     func(c *GrantCommand) { c.MedalID = daily.MedalID },
		"request":   func(c *GrantCommand) { c.RequestID = daily.RequestID },
	} {
		invalid := monthly
		mutate(&invalid)
		if validSicboBatch([]GrantCommand{daily, invalid}) {
			t.Fatalf("invalid %s accepted", field)
		}
	}
}

func TestPostgresSicboSlotsAndExpiry(t *testing.T) {
	t.Run("daily and monthly", func(t *testing.T) { testSicboSlotsAndExpiry(t, false) })
	t.Run("daily and both monthly", func(t *testing.T) { testSicboSlotsAndExpiry(t, true) })
}

func testSicboSlotsAndExpiry(t *testing.T, bothMonthly bool) {
	url := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if url == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	authorizer := &medalAuthorizerStub{}
	granter, err := NewSicboTitleGranter(repo, authorizer)
	if err != nil {
		t.Fatal(err)
	}
	staff, user := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{staff, user} {
		if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status)
VALUES ($1, $2, $3, 'Title fixture', 'active')`, id, uuid.New(), "title-"+id.String()[:8]); err != nil {
			t.Fatal(err)
		}
	}
	// Keep the sweep well before any current fixtures in a shared test database.
	now := time.Date(2001, time.April, 1, 0, 0, 0, 0, time.UTC)
	makeAward := func(slot string, days int) GrantCommand {
		t.Helper()
		var id int64
		if err := pool.QueryRow(ctx, `
INSERT INTO economy.medal_definitions (
    name, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus,
    is_workgroup, pool_eligible, periodic_reward_magic, created_at, updated_at
) VALUES ('骰宝称号', 'grant', 0, 0, false, 1, 0, 0, 100, 0, false, false, 0, $1, $1)
RETURNING id`, now).Scan(&id); err != nil {
			t.Fatal(err)
		}
		expiry := now.AddDate(0, 0, days)
		return GrantCommand{RequestID: uuid.New(), UserID: user, ActorID: staff, MedalID: id, OccurredAt: now,
			SicboSlot: slot, ExpiresAt: &expiry, Reason: "自动颁发骰宝称号测试勋章。"}
	}
	daily, monthly := makeAward("daily", 1), makeAward("monthly", 30)
	soldOut := makeAward("monthly", 30)
	if _, err := pool.Exec(ctx, `UPDATE economy.medal_definitions SET inventory = 0 WHERE id = $1`, soldOut.MedalID); err != nil {
		t.Fatal(err)
	}
	var unavailable *SicboTitleGrantError
	if err := granter.GrantSicboTitles(ctx, []GrantCommand{daily, monthly, soldOut}); !errors.Is(err, ErrOutOfStock) ||
		!errors.As(err, &unavailable) || unavailable.MedalID != soldOut.MedalID {
		t.Fatalf("sold-out title = %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM economy.medal_grants WHERE user_id = $1`, user).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial batch receipts = %d, %v", count, err)
	}
	first, replay := []GrantCommand{daily, monthly}, []GrantCommand{monthly, daily}
	if bothMonthly {
		// This one has a higher ID. Input order must win over lock order.
		extra := makeAward("monthly", 30)
		first = []GrantCommand{daily, extra, monthly}
		replay = []GrantCommand{monthly, extra, daily}
	}
	for _, batch := range [][]GrantCommand{first, replay} {
		if err := granter.GrantSicboTitles(ctx, batch); err != nil {
			t.Fatalf("batch grant = %v", err)
		}
		var atBoundary int64
		if err := pool.QueryRow(ctx, `
SELECT count(*), COALESCE(max(medal_bonus_bps) FILTER (WHERE effective_from = $2), 0)
FROM identity.user_reward_benefit_revisions
WHERE user_id = $1 AND source_kind = 'runtime'`, user, now).Scan(&count, &atBoundary); err != nil || count != 1 || atBoundary != 200 {
			t.Fatalf("expected one complete revision at midnight, got %d revisions and %d bps: %v", count, atBoundary, err)
		}
	}
	if len(authorizer.requests) != 3+2*len(first) || authorizer.requests[0].Action != authz.ActionEconomyMedalGrant {
		t.Fatal("wrong grant action")
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM economy.medal_grants WHERE user_id = $1`, user).Scan(&count); err != nil || count != len(first) {
		t.Fatalf("unexpected receipt count = %d, %v", count, err)
	}
	last := makeAward("daily", 1)
	last.OccurredAt = now.Add(time.Minute)
	if err := granter.GrantSicboTitles(ctx, []GrantCommand{last}); err != nil {
		t.Fatalf("replace daily = %v", err)
	}
	if err := granter.GrantSicboTitles(ctx, replay); err != nil {
		t.Fatalf("replay older grants = %v", err)
	}
	overview, err := repo.MemberOverview(ctx, user, last.OccurredAt)
	if err != nil || overview.WearingCount != 0 || overview.Benefits.MagicBonusBPS != 200 {
		t.Fatalf("special slots = %+v, %v", overview, err)
	}
	var version int64
	var monthlyWorn bool
	for _, item := range overview.Items {
		if item.ID == monthly.MedalID && item.Holding != nil && item.Holding.State == StateWearing {
			monthlyWorn = true
		}
		if item.ID == last.MedalID && item.Holding != nil && item.Holding.SicboSlot != nil && *item.Holding.SicboSlot == "daily" &&
			item.Holding.State == StateWearing && item.Holding.ExpiresAt != nil && item.Holding.ExpiresAt.Equal(*last.ExpiresAt) {
			version = item.Holding.Version
		}
	}
	if !monthlyWorn {
		t.Fatal("monthly title changed after replay")
	}
	if _, err := repo.SetWearing(ctx, WearCommand{UserID: user, MedalID: last.MedalID, ExpectedVersion: version, Now: last.OccurredAt}); !errors.Is(err, ErrSicboManaged) {
		t.Fatalf("manual title change = %v", err)
	}
	for _, days := range []int{1, 1, 30} {
		if err := repo.ExpireSicboTitles(ctx, now.AddDate(0, 0, days).Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		var bonus int64
		var effective time.Time
		if err := pool.QueryRow(ctx, `
SELECT medal_bonus_bps, effective_from FROM identity.user_reward_benefit_revisions
WHERE user_id = $1 ORDER BY revision DESC LIMIT 1`, user).Scan(&bonus, &effective); err != nil {
			t.Fatal(err)
		}
		if !effective.Equal(now.AddDate(0, 0, days)) || (days == 1 && bonus != 100) || (days == 30 && bonus != 0) {
			t.Fatalf("expiry after %d days = %v bonus %d", days, effective, bonus)
		}
	}
}
