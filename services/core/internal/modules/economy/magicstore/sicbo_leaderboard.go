package magicstore

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// SicboLeaderboardEntry is one row of the sicbo profit leaderboard.
// For month boards NetPnL/Bets are the totals accumulated ONLY on the past
// settled calendar days in the month when the user won that daily title (god /
// charity), and TitleDays is how many such days the user won. The live current
// day is excluded from month boards — it is folded in only after the day ends
// and the daily title is settled, so month boards never flicker mid-day.
// For today boards NetPnL/Bets are the live today window totals and TitleDays
// is 1 when the user is today's title holder.
type SicboLeaderboardEntry struct {
	Username  string
	NetPnL    int64
	Bets      int64
	TitleDays int64
}

// SicboLeaderboards holds the four tabs of the play page leaderboard.
// PrevMonthGod / PrevMonthCharity carry the single settled monthly champion of
// the PREVIOUS completed calendar month, shown as the red "0" champion row
// above the in-progress current-month board. The current month's board is only
// a live tally; its champion is published only after the month ends (next
// month's 1st day), matching the monthly title medal settlement.
type SicboLeaderboards struct {
	MonthGod         []SicboLeaderboardEntry
	TodayGod         []SicboLeaderboardEntry
	MonthCharity     []SicboLeaderboardEntry
	TodayCharity     []SicboLeaderboardEntry
	PrevMonthGod     []SicboLeaderboardEntry
	PrevMonthCharity []SicboLeaderboardEntry
}

// Boards are global and only change at a draw or a local day boundary. Never
// share a member's bets, task progress, balance or rebate through this cache.
type sicboBoardCache struct {
	mu        sync.Mutex
	day       string
	lastRound int64
	boards    SicboLeaderboards
	ranks     SicboRanks
}

func (cache *sicboBoardCache) read(ctx context.Context, tx pgx.Tx, settings Settings, now time.Time, recent []SicboRound) (SicboLeaderboards, SicboRanks, error) {
	location := settings.location()
	day := settings.Timezone + "|" + now.In(location).Format(time.DateOnly)
	var lastRound int64
	if len(recent) > 0 {
		lastRound = recent[0].RoundNumber
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.day == day && cache.lastRound == lastRound {
		return cache.boards, cache.ranks, nil
	}
	boards, err := readSicboLeaderboards(ctx, tx, now, location, settings.Timezone, true)
	if err != nil {
		return SicboLeaderboards{}, SicboRanks{}, err
	}
	if cache.day == day {
		boards.PrevMonthGod, boards.PrevMonthCharity = cache.boards.PrevMonthGod, cache.boards.PrevMonthCharity
	} else {
		boards.PrevMonthGod, boards.PrevMonthCharity, err = readSicboPrevMonthWinners(ctx, tx, now, location, settings.Timezone)
		if err != nil {
			return SicboLeaderboards{}, SicboRanks{}, err
		}
	}
	ranks, err := readSicboRanks(ctx, tx, now, location, settings.Timezone)
	if err != nil {
		return SicboLeaderboards{}, SicboRanks{}, err
	}
	cache.day, cache.lastRound, cache.boards, cache.ranks = day, lastRound, boards, ranks
	return boards, ranks, nil
}

type sicboDayUserStat struct {
	net  int64
	bets int64
}

type sicboUserAgg struct {
	todayNet     int64
	todayBets    int64
	godDays      int64
	godNet       int64 // sum of net pnl on past days when the user won the daily god title
	godBets      int64 // sum of bets on those same days
	charityDays  int64
	charityNet   int64 // sum of net pnl on past days when the user won the daily charity title
	charityBets  int64 // sum of bets on those same days
	todayGod     bool
	todayCharity bool
}

// sicboTitleTally is one user's daily-title wins in a calendar month together
// with the net pnl accumulated ONLY on those title-winning days. Both the
// monthly leaderboard (which decides who receives the monthly medals) and the
// cumulative honor tiles use this exact structure and
// pickSicboMonthlyTitleWinners so they can never disagree on tie-breaks.
type sicboTitleTally struct {
	godDays     int64
	godNet      int64
	charityDays int64
	charityNet  int64
}

// pickSicboMonthlyTitleWinners returns the single monthly #1 财神爷 and 散财星君
// for one completed calendar month. Ties on title-day count break by title-day
// net pnl (财神爷: higher net; 散财星君: lower net), then username ascending —
// identical to the MonthGod / MonthCharity ordering in readSicboLeaderboards.
func pickSicboMonthlyTitleWinners(tallies map[string]sicboTitleTally) (god, charity string) {
	names := make([]string, 0, len(tallies))
	for name, t := range tallies {
		if t.godDays > 0 || t.charityDays > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var bestGodDays, bestCharityDays int64
	var godNet, charityNet int64
	for _, name := range names {
		t := tallies[name]
		if t.godDays > 0 && (god == "" || t.godDays > bestGodDays ||
			(t.godDays == bestGodDays && (t.godNet > godNet || (t.godNet == godNet && name < god)))) {
			bestGodDays, godNet, god = t.godDays, t.godNet, name
		}
		if t.charityDays > 0 && (charity == "" || t.charityDays > bestCharityDays ||
			(t.charityDays == bestCharityDays && (t.charityNet < charityNet || (t.charityNet == charityNet && name < charity)))) {
			bestCharityDays, charityNet, charity = t.charityDays, t.charityNet, name
		}
	}
	return god, charity
}

// sortSicboTitleBoard orders a monthly title board by title days desc, then
// title-day net pnl (god: higher, charity: lower), then username asc. It is the
// ranking counterpart of pickSicboMonthlyTitleWinners so the #1 entry of a
// sorted board always equals the winner selected for honor / medal settlement.
func sortSicboTitleBoard(rows []SicboLeaderboardEntry, charity bool) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.TitleDays != b.TitleDays {
			return a.TitleDays > b.TitleDays
		}
		if a.NetPnL != b.NetPnL {
			if charity {
				return a.NetPnL < b.NetPnL
			}
			return a.NetPnL > b.NetPnL
		}
		return a.Username < b.Username
	})
}

// readSicboLeaderboards aggregates all settled sicbo bets in the current local
// month grouped by local calendar day and username. Each day awards one "god"
// (highest positive net) and one "charity" (lowest negative net). month boards
// rank by the accumulated count of those daily titles over PAST settled days
// only — when excludeLiveDay is true the live current local day (now's date) is
// excluded so the "本月财神爷 / 本月散财星君" boards only update once per day after
// the day ends and its daily title is settled, never flickering mid-day; their
// NetPnL/Bets are likewise the totals of the title-winning days only (so god is
// always positive, charity negative). Today boards always rank by the live net
// pnl of now's local day.
//
// Settlement callers pass a synthetic "now" equal to the first instant of the
// completed day/month (DayStart / MonthStart) and MUST pass excludeLiveDay=false,
// because in that context "now's date" is the first day of the completed period
// and is a fully settled day, not a live day to be excluded.
func readSicboLeaderboards(ctx context.Context, tx pgx.Tx, now time.Time, location *time.Location, timezone string, excludeLiveDay bool) (SicboLeaderboards, error) {
	from, to := sicboStatWindow(now, location, "month")
	// bet.drawn_at is denormalized from the round at settlement time and
	// indexed (see 202612260001), so this range-scans settled bets directly
	// instead of full-scanning sicbo_bets and joining sicbo_rounds.
	query := `
SELECT to_char((bet.drawn_at AT TIME ZONE $1)::date, 'YYYY-MM-DD') AS day,
       u.username,
       sum(COALESCE(bet.payout, 0) - bet.amount)::bigint AS net,
       count(*)::bigint AS bets
FROM economy.sicbo_bets AS bet
JOIN identity.users AS u ON u.id = bet.user_id
WHERE bet.drawn_at IS NOT NULL AND bet.is_win IS NOT NULL
  AND bet.drawn_at >= $2 AND bet.drawn_at < $3
GROUP BY day, u.username`
	rows, err := tx.Query(ctx, query, timezone, from, to)
	if err != nil {
		return SicboLeaderboards{}, fmt.Errorf("read sicbo leaderboard rows: %w", err)
	}
	defer rows.Close()

	byDay := map[string]map[string]sicboDayUserStat{}
	for rows.Next() {
		var day, username string
		var net, bets int64
		if err := rows.Scan(&day, &username, &net, &bets); err != nil {
			return SicboLeaderboards{}, fmt.Errorf("scan sicbo leaderboard row: %w", err)
		}
		if byDay[day] == nil {
			byDay[day] = map[string]sicboDayUserStat{}
		}
		byDay[day][username] = sicboDayUserStat{net: net, bets: bets}
	}
	if err := rows.Err(); err != nil {
		return SicboLeaderboards{}, fmt.Errorf("iterate sicbo leaderboard rows: %w", err)
	}

	today := now.In(location).Format("2006-01-02")
	excludeDay := ""
	if excludeLiveDay {
		excludeDay = today
	}
	agg := map[string]*sicboUserAgg{}
	get := func(name string) *sicboUserAgg {
		if agg[name] == nil {
			agg[name] = &sicboUserAgg{}
		}
		return agg[name]
	}

	days := make([]string, 0, len(byDay))
	for day := range byDay {
		days = append(days, day)
	}
	sort.Strings(days)

	for _, day := range days {
		users := byDay[day]
		names := make([]string, 0, len(users))
		for name := range users {
			names = append(names, name)
		}
		sort.Strings(names)

		// Pick the single daily god (highest positive net) and daily charity
		// (lowest negative net). Ties break by username for determinism.
		var godName, charityName string
		var godNet int64
		var charityNet int64
		for _, name := range names {
			s := users[name]
			u := get(name)
			if day == today {
				u.todayNet = s.net
				u.todayBets = s.bets
			}
			if s.net > godNet {
				godNet, godName = s.net, name
			}
			if s.net < charityNet {
				charityNet, charityName = s.net, name
			}
		}
		// now's local day feeds the "today" boards. For live calls this is the
		// in-progress day, excluded from month boards so they never flicker; for
		// settlement calls excludeDay is empty so every day of the completed
		// period (including its first day) counts toward the month boards.
		if day == today {
			if godName != "" {
				get(godName).todayGod = true
			}
			if charityName != "" {
				get(charityName).todayCharity = true
			}
		}
		if day == excludeDay {
			continue
		}
		if godName != "" {
			u := get(godName)
			u.godDays++
			u.godNet += users[godName].net
			u.godBets += users[godName].bets
		}
		if charityName != "" {
			u := get(charityName)
			u.charityDays++
			u.charityNet += users[charityName].net
			u.charityBets += users[charityName].bets
		}
	}

	result := SicboLeaderboards{
		MonthGod:     []SicboLeaderboardEntry{},
		TodayGod:     []SicboLeaderboardEntry{},
		MonthCharity: []SicboLeaderboardEntry{},
		TodayCharity: []SicboLeaderboardEntry{},
	}
	for name, u := range agg {
		if u.godDays > 0 {
			result.MonthGod = append(result.MonthGod, SicboLeaderboardEntry{
				Username: name, NetPnL: u.godNet, Bets: u.godBets, TitleDays: u.godDays,
			})
		}
		if u.todayNet > 0 {
			days := int64(0)
			if u.todayGod {
				days = 1
			}
			result.TodayGod = append(result.TodayGod, SicboLeaderboardEntry{
				Username: name, NetPnL: u.todayNet, Bets: u.todayBets, TitleDays: days,
			})
		}
		if u.charityDays > 0 {
			result.MonthCharity = append(result.MonthCharity, SicboLeaderboardEntry{
				Username: name, NetPnL: u.charityNet, Bets: u.charityBets, TitleDays: u.charityDays,
			})
		}
		if u.todayNet < 0 {
			days := int64(0)
			if u.todayCharity {
				days = 1
			}
			result.TodayCharity = append(result.TodayCharity, SicboLeaderboardEntry{
				Username: name, NetPnL: u.todayNet, Bets: u.todayBets, TitleDays: days,
			})
		}
	}

	sortSicboTitleBoard(result.MonthGod, false)
	sort.Slice(result.TodayGod, func(i, j int) bool {
		a, b := result.TodayGod[i], result.TodayGod[j]
		if a.NetPnL != b.NetPnL {
			return a.NetPnL > b.NetPnL
		}
		return a.Username < b.Username
	})
	sortSicboTitleBoard(result.MonthCharity, true)
	sort.Slice(result.TodayCharity, func(i, j int) bool {
		a, b := result.TodayCharity[i], result.TodayCharity[j]
		if a.NetPnL != b.NetPnL {
			return a.NetPnL < b.NetPnL
		}
		return a.Username < b.Username
	})

	capRows := func(rows []SicboLeaderboardEntry) []SicboLeaderboardEntry {
		if len(rows) > 50 {
			return rows[:50]
		}
		return rows
	}
	result.MonthGod = capRows(result.MonthGod)
	result.TodayGod = capRows(result.TodayGod)
	result.MonthCharity = capRows(result.MonthCharity)
	result.TodayCharity = capRows(result.TodayCharity)
	return result, nil
}

// readSicboPrevMonthWinners returns the single settled 财神爷 and 散财星君
// champion of the PREVIOUS completed calendar month, using the exact same
// window / daily-title / tie-break rules as monthly medal settlement (calling
// readSicboLeaderboards with the previous month's first instant and
// excludeLiveDay=false). This is the "0" champion row shown above the
// in-progress current-month board on the play page; because it reuses the
// settlement query verbatim, the displayed champion can never disagree with
// the member who actually receives the monthly title medal.
func readSicboPrevMonthWinners(ctx context.Context, tx pgx.Tx, now time.Time, location *time.Location, timezone string) (god, charity []SicboLeaderboardEntry, err error) {
	if location == nil {
		location = time.UTC
	}
	local := now.In(location)
	prevMonthStart := time.Date(local.Year(), local.Month()-1, 1, 0, 0, 0, 0, location)
	prev, err := readSicboLeaderboards(ctx, tx, prevMonthStart, location, timezone, false)
	if err != nil {
		return nil, nil, err
	}
	god, charity = []SicboLeaderboardEntry{}, []SicboLeaderboardEntry{}
	if len(prev.MonthGod) > 0 {
		god = append(god, prev.MonthGod[0])
	}
	if len(prev.MonthCharity) > 0 {
		charity = append(charity, prev.MonthCharity[0])
	}
	return god, charity, nil
}
