package magicstore

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// SicboRankEntry is one row of the full-site user ranking (躺平 style).
type SicboRankEntry struct {
	Username  string
	NetPnL    int64
	TotalBet  int64
	Rounds    int64
	WinRounds int64
	Bets      int64
}

// SicboRankPeriod holds the winner and loser boards for one period.
type SicboRankPeriod struct {
	Winners []SicboRankEntry
	Losers  []SicboRankEntry
}

// SicboRanks holds the day/week/month user ranking boards used by the
// "用户排名" tab. All windows are aggregated server-side from all settled
// bets using the site timezone (never from the browser's recent-bet window).
type SicboRanks struct {
	Day   SicboRankPeriod
	Week  SicboRankPeriod
	Month SicboRankPeriod
}

// Every (round_id, user_id) is unique. Sum by local date in PostgreSQL so
// memory and transfer costs depend on active users, not on monthly bet volume.
func readSicboRanks(ctx context.Context, tx pgx.Tx, now time.Time, location *time.Location, timezone string) (SicboRanks, error) {
	if location == nil {
		location = time.UTC
	}
	local := now.In(location)
	dayStr := local.Format("2006-01-02")
	weekLocal := local.AddDate(0, 0, -((int(local.Weekday()) + 6) % 7)) // Monday = 0
	weekStr := weekLocal.Format("2006-01-02")
	monthLocal := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, location)
	monthStr := monthLocal.Format("2006-01-02")

	// Query from the earliest window start (covers cross-month weeks).
	from := monthLocal
	weekFrom := time.Date(weekLocal.Year(), weekLocal.Month(), weekLocal.Day(), 0, 0, 0, 0, location)
	if weekFrom.Before(from) {
		from = weekFrom
	}

	// bet.drawn_at is denormalized from the round at settlement time and
	// indexed (see 202612260001), so this range-scans settled bets directly
	// instead of full-scanning sicbo_bets and joining sicbo_rounds.
	query := `
SELECT to_char((bet.drawn_at AT TIME ZONE $1)::date, 'YYYY-MM-DD') AS day,
       u.username,
       sum(COALESCE(bet.payout, 0) - bet.amount)::bigint AS net,
       sum(bet.amount)::bigint AS total_bet,
       count(*)::bigint AS bets,
       count(*) FILTER (WHERE bet.payout > bet.amount) AS winning_rounds
FROM economy.sicbo_bets AS bet
JOIN identity.users AS u ON u.id = bet.user_id
WHERE bet.drawn_at IS NOT NULL AND bet.is_win IS NOT NULL
  AND bet.drawn_at >= $2
GROUP BY day, u.username`
	rows, err := tx.Query(ctx, query, timezone, from.UTC())
	if err != nil {
		return SicboRanks{}, fmt.Errorf("read sicbo rank rows: %w", err)
	}
	defer rows.Close()

	windows := map[string]string{"day": dayStr, "week": weekStr, "month": monthStr}
	byWindow := map[string]map[string]SicboRankEntry{}
	for k := range windows {
		byWindow[k] = map[string]SicboRankEntry{}
	}
	for rows.Next() {
		var day, username string
		var net, totalBet, bets, wins int64
		if err := rows.Scan(&day, &username, &net, &totalBet, &bets, &wins); err != nil {
			return SicboRanks{}, fmt.Errorf("scan sicbo rank row: %w", err)
		}
		for k, start := range windows {
			if day < start {
				continue
			}
			users := byWindow[k]
			entry := users[username]
			entry.Username = username
			entry.NetPnL += net
			entry.TotalBet += totalBet
			entry.Bets += bets
			entry.Rounds += bets
			entry.WinRounds += wins
			users[username] = entry
		}
	}
	if err := rows.Err(); err != nil {
		return SicboRanks{}, fmt.Errorf("iterate sicbo rank rows: %w", err)
	}

	buildPeriod := func(k string) SicboRankPeriod {
		p := SicboRankPeriod{Winners: []SicboRankEntry{}, Losers: []SicboRankEntry{}}
		for _, entry := range byWindow[k] {
			if entry.NetPnL > 0 {
				p.Winners = append(p.Winners, entry)
			} else if entry.NetPnL < 0 {
				p.Losers = append(p.Losers, entry)
			}
		}
		sort.Slice(p.Winners, func(i, j int) bool {
			a, b := p.Winners[i], p.Winners[j]
			if a.NetPnL != b.NetPnL {
				return a.NetPnL > b.NetPnL
			}
			return a.Username < b.Username
		})
		sort.Slice(p.Losers, func(i, j int) bool {
			a, b := p.Losers[i], p.Losers[j]
			if a.NetPnL != b.NetPnL {
				return a.NetPnL < b.NetPnL
			}
			return a.Username < b.Username
		})
		capRows := func(rows []SicboRankEntry) []SicboRankEntry {
			if len(rows) > 20 {
				return rows[:20]
			}
			return rows
		}
		p.Winners = capRows(p.Winners)
		p.Losers = capRows(p.Losers)
		return p
	}

	return SicboRanks{
		Day:   buildPeriod("day"),
		Week:  buildPeriod("week"),
		Month: buildPeriod("month"),
	}, nil
}
