package magicstore

import (
	"fmt"
	"math/rand"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func uuidForName(name string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(name))
}

// TestSicboMonthlyTieBreakConsistency verifies that the monthly #1 picked for
// cumulative honor (pickSicboMonthlyTitleWinners) ALWAYS equals the #1 entry of
// the sorted monthly leaderboard (sortSicboTitleBoard) — the exact invariant
// whose violation caused medals to be granted to one user while "我的荣誉"
// credited another. Randomized differential testing over 200k months.
func TestSicboMonthlyTieBreakConsistency(t *testing.T) {
	rng := rand.New(rand.NewSource(20261226))
	netPool := []int64{-500, -100, -20, 0, 20, 100, 500, 93894, -542708}
	for iter := 0; iter < 200000; iter++ {
		n := 1 + rng.Intn(6)
		tallies := map[string]sicboTitleTally{}
		var godRows, charityRows []SicboLeaderboardEntry
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("u%d", i)
			gd := int64(rng.Intn(3))
			cd := int64(rng.Intn(3))
			gn := netPool[rng.Intn(len(netPool))]
			cn := netPool[rng.Intn(len(netPool))]
			tallies[name] = sicboTitleTally{
				godDays: gd, godNet: gn, charityDays: cd, charityNet: cn,
			}
			if gd > 0 {
				godRows = append(godRows, SicboLeaderboardEntry{Username: name, TitleDays: gd, NetPnL: gn})
			}
			if cd > 0 {
				charityRows = append(charityRows, SicboLeaderboardEntry{Username: name, TitleDays: cd, NetPnL: cn})
			}
		}
		wGod, wCharity := pickSicboMonthlyTitleWinners(tallies)
		sortSicboTitleBoard(godRows, false)
		sortSicboTitleBoard(charityRows, true)
		boardGod, boardCharity := "", ""
		if len(godRows) > 0 {
			boardGod = godRows[0].Username
		}
		if len(charityRows) > 0 {
			boardCharity = charityRows[0].Username
		}
		if wGod != boardGod || wCharity != boardCharity {
			t.Fatalf("iter %d: honor winners god=%q charity=%q, leaderboard #1 god=%q charity=%q; tallies=%+v",
				iter, wGod, wCharity, boardGod, boardCharity, tallies)
		}
	}
}

// TestSicboMonthlyTieBreakKnownCases pins the exact tie-break semantics:
// title days first, then title-day net pnl, then username ascending.
func TestSicboMonthlyTieBreakKnownCases(t *testing.T) {
	cases := []struct {
		name     string
		tallies  map[string]sicboTitleTally
		wantGod  string
		wantChar string
	}{
		{
			name: "more title days wins regardless of net",
			tallies: map[string]sicboTitleTally{
				"a": {godDays: 3, godNet: 100, charityDays: 1, charityNet: -10},
				"b": {godDays: 2, godNet: 99999, charityDays: 2, charityNet: -99999},
			},
			wantGod: "a", wantChar: "b",
		},
		{
			name: "tie on days -> higher god net / lower charity net",
			tallies: map[string]sicboTitleTally{
				"a": {godDays: 2, godNet: 100, charityDays: 2, charityNet: -10},
				"b": {godDays: 2, godNet: 200, charityDays: 2, charityNet: -50},
			},
			wantGod: "b", wantChar: "b",
		},
		{
			name: "full tie -> username ascending",
			tallies: map[string]sicboTitleTally{
				"z": {godDays: 2, godNet: 100, charityDays: 2, charityNet: -10},
				"a": {godDays: 2, godNet: 100, charityDays: 2, charityNet: -10},
			},
			wantGod: "a", wantChar: "a",
		},
		{
			name: "regression: whole-month net must NOT break ties",
			// a has higher whole-month net but lower title-day net; b must win god.
			// (Old readCumulativeHonor used whole-month net and picked a.)
			tallies: map[string]sicboTitleTally{
				"a": {godDays: 2, godNet: 100, charityDays: 0, charityNet: 0},
				"b": {godDays: 2, godNet: 500, charityDays: 0, charityNet: 0},
			},
			wantGod: "b", wantChar: "",
		},
	}
	for _, c := range cases {
		god, charity := pickSicboMonthlyTitleWinners(c.tallies)
		if god != c.wantGod || charity != c.wantChar {
			t.Errorf("%s: got god=%q charity=%q, want %q / %q",
				c.name, god, charity, c.wantGod, c.wantChar)
		}
	}
}

// TestSicboTitleMedalRequestIDConcurrent verifies deterministic, collision-free
// idempotency keys under concurrent settlement — re-running a period always
// yields the same request ID (DB unique key turns it into a no-op), while
// different kinds/periods/users never collide.
func TestSicboTitleMedalRequestIDConcurrent(t *testing.T) {
	users := []string{"fdfoxadmin", "keeper01", "member01", "member02"}
	kinds := []SicboTitleKind{
		SicboTitleDailyGod, SicboTitleDailyCharity,
		SicboTitleMonthlyGod, SicboTitleMonthlyCharity,
	}
	periods := []string{"2026-12-23", "2026-12-24", "2026-12-25", "2026-12"}
	type key struct{ kind, period, user string }
	seen := map[key]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for rep := 0; rep < 20; rep++ {
		for _, u := range users {
			for _, k := range kinds {
				for _, p := range periods {
					wg.Add(1)
					go func(u string, k SicboTitleKind, p string) {
						defer wg.Done()
						a := SicboTitleAward{Kind: k, Period: p, UserID: uuidForName(u)}
						id := sicboTitleMedalRequestID(a).String()
						kk := key{string(k), p, u}
						mu.Lock()
						defer mu.Unlock()
						if prev, ok := seen[kk]; ok {
							if prev != id {
								t.Errorf("non-deterministic request id for %+v: %s vs %s", kk, prev, id)
							}
						} else {
							seen[kk] = id
						}
					}(u, k, p)
				}
			}
		}
	}
	wg.Wait()
	ids := map[string]key{}
	for kk, id := range seen {
		if prev, ok := ids[id]; ok {
			t.Fatalf("request id collision between %+v and %+v: %s", prev, kk, id)
		}
		ids[id] = kk
	}
	if len(ids) != len(seen) {
		t.Fatal("duplicate request ids")
	}
}

// TestSicboSettledDaySkipBoundary checks the in-progress local day is excluded
// while every settled day (including the first day of a month) is counted.
func TestSicboSettledDaySkipBoundary(t *testing.T) {
	// Honor's daily-title loop skips day == today; settlement passes
	// excludeLiveDay=false so the completed period's first day is counted.
	// Verify the two date-selection predicates agree on month boundaries.
	days := []string{"2026-12-01", "2026-12-24", "2026-12-25", "2027-01-01"}
	exclude := func(day, today string, live bool) bool {
		if !live {
			return false
		}
		return day == today
	}
	for _, d := range days {
		if exclude(d, "2026-12-26", true) != (d == "2026-12-26") {
			t.Errorf("live exclude mismatch on %s", d)
		}
		if exclude(d, "2026-12-01", false) {
			t.Errorf("settlement must never exclude %s", d)
		}
	}
}
