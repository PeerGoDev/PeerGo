package attendance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Receipts are immutable. A later makeup can join two runs of already settled
// days, so the last receipt in calendar order is not necessarily up to date.
type attendanceCalendar struct {
	opening attendanceOpening
	grant   attendanceStreakGrant
	today   time.Time
	window  int
	dates   []string
}

func readAttendanceCalendar(ctx context.Context, q rowQuerier, userID uuid.UUID, today string, window int) (attendanceCalendar, error) {
	day, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return attendanceCalendar{}, ErrInvariant
	}
	c := attendanceCalendar{today: day, window: window}
	c.grant, err = readAttendanceStreakGrant(ctx, q, userID, today)
	if err != nil {
		return attendanceCalendar{}, err
	}
	start := max(day.AddDate(0, 0, -window).Format(time.DateOnly), c.grant.EffectiveOn)
	// total_days increases once per settlement, including backfills. Start
	// with the most recently settled receipt before the window. Its streak
	// is valid through its own date, even if it was itself a makeup.
	err = q.QueryRow(ctx, `
SELECT attendance_date::text, current_streak, total_days, longest_streak
FROM economy.attendance_records
WHERE user_id = $1 AND attendance_date < $2::date
ORDER BY total_days DESC LIMIT 1`, userID, start).Scan(
		&c.opening.LastAttendanceDate, &c.opening.CurrentStreak, &c.opening.TotalDays, &c.opening.LongestStreak)
	if errors.Is(err, pgx.ErrNoRows) {
		c.opening, _, err = readAttendanceOpening(ctx, q, userID)
	}
	if err != nil {
		return attendanceCalendar{}, fmt.Errorf("read attendance baseline: %w", err)
	}
	rows, err := q.Query(ctx, `
SELECT attendance_date::text, total_days
FROM economy.attendance_records
WHERE user_id = $1 AND attendance_date > COALESCE(NULLIF($2, '')::date, '-infinity'::date)
ORDER BY attendance_date`, userID, c.opening.LastAttendanceDate)
	if err != nil {
		return attendanceCalendar{}, fmt.Errorf("read attendance calendar: %w", err)
	}
	defer rows.Close()
	baselineTotal := c.opening.TotalDays
	for rows.Next() {
		var date string
		var total int32
		if err := rows.Scan(&date, &total); err != nil {
			return attendanceCalendar{}, fmt.Errorf("scan attendance calendar: %w", err)
		}
		c.dates = append(c.dates, date)
		// A backdated receipt may already count some of the dates that
		// follow it. Replay them for streaks without counting them twice.
		if total < baselineTotal {
			c.opening.TotalDays--
		}
	}
	return c, rows.Err()
}

func (c attendanceCalendar) claimed(date string) bool {
	return c.opening.LastAttendanceDate == date || slices.Contains(c.dates, date)
}

func (c attendanceCalendar) makeupDate() *string {
	anchor := max(c.opening.LastAttendanceDate, c.grant.EffectiveOn)
	if anchor == "" && len(c.dates) > 0 {
		anchor = c.dates[0]
	}
	if anchor == "" {
		return nil
	}
	for offset := c.window; offset > 0; offset-- {
		date := c.today.AddDate(0, 0, -offset).Format(time.DateOnly)
		if date > anchor && !c.claimed(date) {
			return &date
		}
	}
	return nil
}

// project returns the member's overall statistics and, for a new settlement,
// the streak on the day being paid. Existing rewards are never recalculated.
func (c attendanceCalendar) project(extra string) (attendanceOpening, int32, error) {
	dates := c.dates
	if extra != "" {
		index, exists := slices.BinarySearch(dates, extra)
		if exists || extra <= c.opening.LastAttendanceDate {
			return attendanceOpening{}, 0, ErrAlreadyClaimed
		}
		dates = slices.Insert(slices.Clone(dates), index, extra)
	}
	stats := c.opening
	var settledStreak int32
	grant := c.grant
	for _, date := range dates {
		if grant.Days > 0 && grant.EffectiveOn < date {
			var err error
			stats, err = applyStreakGrant(stats, grant)
			if err != nil {
				return attendanceOpening{}, 0, err
			}
			grant = attendanceStreakGrant{}
		}
		current, total, longest, err := statisticsAfterOpening(stats, date)
		if err != nil {
			return attendanceOpening{}, 0, err
		}
		if grant.EffectiveOn == date {
			current = max(current, grant.Days)
			grant = attendanceStreakGrant{}
		}
		stats = attendanceOpening{
			LastAttendanceDate: date, CurrentStreak: current, TotalDays: total, LongestStreak: max(longest, current),
		}
		if date == extra {
			settledStreak = current
		}
	}
	stats, err := applyStreakGrant(stats, grant)
	return stats, settledStreak, err
}
