package magicstore

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SicboStatBucket is one window of a member's settled sicbo performance.
// Bets counts settled bets (rounds already drawn), Wins/Losses split by the
// payout outcome, and NetPnL is payout minus stake for that window.
type SicboStatBucket struct {
	Bets   int64
	Wins   int64
	Losses int64
	NetPnL int64
}

// SicboStats is the member's personal record shown on the play page, using
// the site timezone (Asia/Shanghai) for the today/month calendar windows.
type SicboStats struct {
	Today SicboStatBucket
	Month SicboStatBucket
	Total SicboStatBucket
}

// sicboStatWindow returns [from, to) UTC bounds for a local calendar window
// starting at the first day of the given scope.
func sicboStatWindow(now time.Time, location *time.Location, scope string) (time.Time, time.Time) {
	if location == nil {
		location = time.UTC
	}
	local := now.In(location)
	var from time.Time
	switch scope {
	case "today":
		from = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
		return from.UTC(), from.AddDate(0, 0, 1).UTC()
	case "month":
		from = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, location)
		return from.UTC(), from.AddDate(0, 1, 0).UTC()
	default:
		return time.Time{}, time.Time{}
	}
}

// readSicboStatBucket aggregates one member's settled bets whose round was
// drawn in [from, to). When from is zero the window is unbounded (all time).
// readSicboTodayBets counts all bets placed by a member during the site-local
// calendar day (by placed_at, including pending rounds). This is the single
// source of truth for both the daily bet limit check and the UI counter.
func readSicboTodayBets(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time, location *time.Location) (int64, error) {
	from, to := sicboStatWindow(now, location, "today")
	var count int64
	err := tx.QueryRow(ctx,
		`SELECT COALESCE(count(*), 0)::bigint FROM economy.sicbo_bets
         WHERE user_id = $1 AND placed_at >= $2 AND placed_at < $3`,
		userID, from, to).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("read sicbo today bets: %w", err)
	}
	return count, nil
}

func readSicboStatBucket(ctx context.Context, tx pgx.Tx, userID uuid.UUID, from, to time.Time) (SicboStatBucket, error) {
	query := `
SELECT COALESCE(count(*), 0)::bigint,
       COALESCE(count(*) FILTER (WHERE bet.is_win), 0)::bigint,
       COALESCE(count(*) FILTER (WHERE bet.is_win = false), 0)::bigint,
       COALESCE(sum(COALESCE(bet.payout, 0) - bet.amount), 0)::bigint
FROM economy.sicbo_bets AS bet
WHERE bet.user_id = $1 AND bet.drawn_at IS NOT NULL AND bet.is_win IS NOT NULL`
	args := []any{userID}
	if !from.IsZero() {
		query += ` AND bet.drawn_at >= $2 AND bet.drawn_at < $3`
		args = append(args, from, to)
	}
	var bucket SicboStatBucket
	if err := tx.QueryRow(ctx, query, args...).Scan(&bucket.Bets, &bucket.Wins, &bucket.Losses, &bucket.NetPnL); err != nil {
		return SicboStatBucket{}, fmt.Errorf("read sicbo stats: %w", err)
	}
	return bucket, nil
}

// readSicboStats computes today / month / total buckets for a member.
func readSicboStats(ctx context.Context, tx pgx.Tx, userID uuid.UUID, now time.Time, location *time.Location) (SicboStats, error) {
	var stats SicboStats
	tf, tt := sicboStatWindow(now, location, "today")
	mf, mt := sicboStatWindow(now, location, "month")
	var err error
	if stats.Today, err = readSicboStatBucket(ctx, tx, userID, tf, tt); err != nil {
		return SicboStats{}, err
	}
	if stats.Month, err = readSicboStatBucket(ctx, tx, userID, mf, mt); err != nil {
		return SicboStats{}, err
	}
	if stats.Total, err = readSicboStatBucket(ctx, tx, userID, time.Time{}, time.Time{}); err != nil {
		return SicboStats{}, err
	}
	return stats, nil
}

// SicboHonor holds the four "我的荣誉" tiles for a member, accumulated over
// ALL SETTLED history using the exact same title rules as the site-wide
// leaderboards (盈亏榜按月统计，我的荣誉为历史累计，永不清零):
//   - GodMonth: how many COMPLETED calendar months the user was the single
//     monthly #1 财神爷 (top daily 财神 title days of that month).
//   - KingMonth: total daily 财神 titles earned over all settled days.
//   - BigCharityMonth: how many COMPLETED calendar months the user was the
//     single monthly #1 散财星君 (top daily 散财童子 title days of that month).
//   - CharityMonth: total daily 散财童子 titles earned over all settled days.
//
// Only settled days/months count, matching when the daily and
// monthly title medals are actually granted: the in-progress local day (daily
// titles settle at next midnight) and the in-progress local month (monthly
// titles settle at the 1st of the following month) are both excluded.
type SicboHonor struct {
	GodMonth        int64 // 财神爷：历史累计当过「财神」月榜榜首的月数（已结束自然月）
	KingMonth       int64 // 财神：历史累计获得每日「财神」称号的天数（已结算自然日）
	BigCharityMonth int64 // 散财星君：历史累计当过「散财童子」月榜榜首的月数（已结束自然月）
	CharityMonth    int64 // 散财童子：历史累计获得每日「散财童子」称号的天数（已结算自然日）
}

// The daily snapshot contains at most two winning rows per date. Use bytewise
// username ordering in SQL to match Go's deterministic leaderboard tie-break.
func computeSicboHonorSnapshot(ctx context.Context, tx pgx.Tx, now time.Time, location *time.Location, timezone string) (map[string]SicboHonor, error) {
	today, _ := sicboStatWindow(now, location, "today")
	currentMonth := now.In(location).Format(magicTaskMonthFmt)
	rows, err := tx.Query(ctx, `
WITH totals AS (
    SELECT (bet.drawn_at AT TIME ZONE $1)::date AS day, u.username,
           sum(bet.payout - bet.amount)::bigint AS net
    FROM economy.sicbo_bets AS bet
    JOIN identity.users AS u ON u.id = bet.user_id
    WHERE bet.drawn_at < $2
    GROUP BY day, u.username
), ranked AS (
    SELECT day, username, net,
           row_number() OVER (
               PARTITION BY day, net > 0
               ORDER BY abs(net) DESC, username COLLATE "C"
           ) AS position
    FROM totals WHERE net <> 0
)
SELECT to_char(day, 'YYYY-MM'), username, net
FROM ranked WHERE position = 1`, timezone, today)
	if err != nil {
		return nil, fmt.Errorf("read cumulative honor rows: %w", err)
	}
	defer rows.Close()

	honors := map[string]SicboHonor{}
	months := map[string]map[string]sicboTitleTally{}
	for rows.Next() {
		var month, username string
		var net int64
		if err := rows.Scan(&month, &username, &net); err != nil {
			return nil, fmt.Errorf("scan cumulative honor row: %w", err)
		}
		if months[month] == nil {
			months[month] = map[string]sicboTitleTally{}
		}
		honor, tally := honors[username], months[month][username]
		if net > 0 {
			honor.KingMonth++
			tally.godDays++
			tally.godNet += net
		} else {
			honor.CharityMonth++
			tally.charityDays++
			tally.charityNet += net
		}
		honors[username], months[month][username] = honor, tally
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cumulative honor rows: %w", err)
	}
	for month, tallies := range months {
		if month == currentMonth {
			continue
		}
		god, charity := pickSicboMonthlyTitleWinners(tallies)
		if god != "" {
			honor := honors[god]
			honor.GodMonth++
			honors[god] = honor
		}
		if charity != "" {
			honor := honors[charity]
			honor.BigCharityMonth++
			honors[charity] = honor
		}
	}
	return honors, nil
}
