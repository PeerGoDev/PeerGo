package magicstore

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSicboAwardsGroupByRecipientAndSettlement(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	first, second := uuid.New(), uuid.New()
	batches := groupSicboAwards([]SicboTitleAward{
		{Kind: SicboTitleDailyGod, UserID: first, OccurredAt: start.AddDate(0, 0, 1)},
		{Kind: SicboTitleDailyGod, UserID: first, OccurredAt: start},
		{Kind: SicboTitleDailyCharity, UserID: second, OccurredAt: start},
		{Kind: SicboTitleMonthlyGod, UserID: first, OccurredAt: start},
	})
	if len(batches) != 3 || len(batches[0]) != 2 || batches[0][1].Kind != SicboTitleMonthlyGod ||
		batches[1][0].UserID != second || !batches[2][0].OccurredAt.After(start) {
		t.Fatalf("unexpected settlement batches: %+v", batches)
	}
}

type titleAwardLog []string

func (log *titleAwardLog) SettleSicboTitleMedals(context.Context, time.Time) error {
	*log = append(*log, "grant")
	return nil
}

func TestSicboRenewalPrecedesExpiry(t *testing.T) {
	var calls titleAwardLog
	runner := &Runner{}
	runner.SetTitleMedalAwarder(&calls)
	runner.SetTitleMedalExpiry(func(context.Context, time.Time) error {
		calls = append(calls, "expire")
		return nil
	})
	now := time.Now()
	runner.runTitleMedalHook(t.Context(), now)
	runner.runTitleMedalHook(t.Context(), now.Add(10*time.Second))
	runner.SetTitleMedalAwarder(nil)
	runner.runTitleMedalHook(t.Context(), now.Add(time.Minute))
	if !slices.Equal(calls, []string{"grant", "expire", "grant", "expire"}) {
		t.Fatalf("unexpected title operations: %v", calls)
	}
}

func TestSicboSettledWindows(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	windows := sicboSettledWindows(time.Date(2026, 12, 24, 18, 30, 0, 0, loc), loc)
	if windows.DayPeriod != "2026-12-23" || windows.MonthPeriod != "2026-11" {
		t.Fatalf("periods = %s / %s, want 2026-12-23 / 2026-11", windows.DayPeriod, windows.MonthPeriod)
	}
	wantDayStart := time.Date(2026, 12, 23, 0, 0, 0, 0, loc)
	wantDaySettled := time.Date(2026, 12, 24, 0, 0, 0, 0, loc)
	wantDayExpiry := time.Date(2026, 12, 25, 0, 0, 0, 0, loc)
	if !windows.DayStart.Equal(wantDayStart) || !windows.DaySettledAt.Equal(wantDaySettled) || !windows.DayExpiresAt.Equal(wantDayExpiry) {
		t.Fatalf("day window = %+v", windows)
	}
	wantMonthStart := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	wantMonthSettled := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	wantMonthExpiry := time.Date(2027, 1, 1, 0, 0, 0, 0, loc)
	if !windows.MonthStart.Equal(wantMonthStart) || !windows.MonthSettledAt.Equal(wantMonthSettled) || !windows.MonthExpiresAt.Equal(wantMonthExpiry) {
		t.Fatalf("month window = %+v", windows)
	}
}

func TestSicboSettledWindowsAcrossYearBoundary(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	windows := sicboSettledWindows(time.Date(2027, 1, 1, 0, 0, 5, 0, loc), loc)
	if windows.DayPeriod != "2026-12-31" || windows.MonthPeriod != "2026-12" {
		t.Fatalf("periods = %s / %s, want 2026-12-31 / 2026-12", windows.DayPeriod, windows.MonthPeriod)
	}
	if !windows.MonthExpiresAt.Equal(time.Date(2027, 2, 1, 0, 0, 0, 0, loc)) {
		t.Fatalf("month expiry = %s, want 2027-02-01 00:00 CST", windows.MonthExpiresAt)
	}
}

func TestResolveSicboSettledTitleAwards(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, loc)
	windows := sicboSettledWindows(now, loc)
	daily := SicboLeaderboards{
		TodayGod:     []SicboLeaderboardEntry{{Username: "fdfoxadmin", NetPnL: 93894, TitleDays: 1}},
		TodayCharity: []SicboLeaderboardEntry{{Username: "keeper01", NetPnL: -542708, TitleDays: 1}},
	}
	monthly := SicboLeaderboards{
		MonthGod:     []SicboLeaderboardEntry{{Username: "fdfoxadmin", NetPnL: 97414, TitleDays: 3}},
		MonthCharity: []SicboLeaderboardEntry{{Username: "keeper01", NetPnL: -549558, TitleDays: 2}},
	}
	awards := ResolveSicboSettledTitleAwards(daily, monthly, windows)
	if len(awards) != 4 {
		t.Fatalf("got %d awards, want 4", len(awards))
	}
	wantKind := []SicboTitleKind{
		SicboTitleDailyGod, SicboTitleDailyCharity,
		SicboTitleMonthlyGod, SicboTitleMonthlyCharity,
	}
	wantUser := []string{"fdfoxadmin", "keeper01", "fdfoxadmin", "keeper01"}
	wantPeriod := []string{"2026-12-23", "2026-12-23", "2026-11", "2026-11"}
	wantDays := []int64{1, 1, 3, 2}
	wantOccurred := []time.Time{
		time.Date(2026, 12, 24, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 24, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 1, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 1, 0, 0, 0, 0, loc),
	}
	wantExpires := []time.Time{
		time.Date(2026, 12, 25, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 25, 0, 0, 0, 0, loc),
		time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
	}
	for i, a := range awards {
		if a.Kind != wantKind[i] || a.Username != wantUser[i] || a.Period != wantPeriod[i] || a.TitleDays != wantDays[i] {
			t.Errorf("award[%d] = %+v, want kind=%s user=%s period=%s days=%d",
				i, a, wantKind[i], wantUser[i], wantPeriod[i], wantDays[i])
		}
		if !a.OccurredAt.Equal(wantOccurred[i].UTC()) || !a.ExpiresAt.Equal(wantExpires[i].UTC()) {
			t.Errorf("award[%d] occurred=%s expires=%s, want %s / %s",
				i, a.OccurredAt, a.ExpiresAt, wantOccurred[i].UTC(), wantExpires[i].UTC())
		}
	}
}

func TestResolveSicboSettledTitleAwardsEmpty(t *testing.T) {
	windows := sicboSettledWindows(time.Now(), time.UTC)
	if awards := ResolveSicboSettledTitleAwards(SicboLeaderboards{}, SicboLeaderboards{}, windows); len(awards) != 0 {
		t.Fatalf("empty boards should yield no awards, got %d", len(awards))
	}
}

func TestSicboTitleMedalKeyIsDeterministic(t *testing.T) {
	userID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	award := SicboTitleAward{Kind: SicboTitleDailyGod, Period: "2026-12-23", UserID: userID, NetPnL: 1234, TitleDays: 1}
	if sicboTitleMedalRequestID(award) != sicboTitleMedalRequestID(award) {
		t.Fatal("request id must be deterministic")
	}
	other := award
	other.Period = "2026-12-24"
	if sicboTitleMedalRequestID(award) == sicboTitleMedalRequestID(other) {
		t.Fatal("different periods must yield different request ids")
	}
	reason := sicboTitleMedalReason(award)
	if runes := []rune(strings.TrimSpace(reason)); len(runes) < 10 || len(runes) > 500 {
		t.Fatalf("reason length %d out of medal_grants bounds: %q", len(runes), reason)
	}
}
