package attendance

import (
	"testing"
	"time"
)

func TestMakeupDatesAcrossYearBoundary(t *testing.T) {
	t.Parallel()
	today := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		opening string
		grant   string
		dates   []string
		window  int
		want    string
	}{
		{name: "no attendance", window: 7},
		{name: "first claim today", dates: []string{"2027-01-01"}, window: 7},
		{name: "disabled", opening: "2026-12-01"},
		{name: "exactly seven days", opening: "2026-12-24", window: 7, want: "2026-12-25"},
		{name: "older gap", opening: "2026-12-01", window: 7, want: "2026-12-25"},
		{name: "between claims", dates: []string{"2026-12-29", "2027-01-01"}, window: 7, want: "2026-12-30"},
		{name: "yesterday", dates: []string{"2026-12-30", "2027-01-01"}, window: 1, want: "2026-12-31"},
		{name: "no missed day", dates: []string{"2026-12-30", "2026-12-31"}, window: 7},
		{name: "granted streak", opening: "2026-12-25", grant: "2026-12-30", window: 7, want: "2026-12-31"},
		{name: "grant before first claim", grant: "2026-12-30", dates: []string{"2027-01-01"}, window: 7, want: "2026-12-31"},
		{name: "legacy opening", opening: "2026-12-29", dates: []string{"2026-12-30"}, window: 7, want: "2026-12-31"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calendar := attendanceCalendar{
				today: today, window: test.window, dates: test.dates,
				opening: attendanceOpening{LastAttendanceDate: test.opening},
				grant:   attendanceStreakGrant{EffectiveOn: test.grant},
			}
			got := calendar.makeupDate()
			if got == nil && test.want != "" || got != nil && *got != test.want {
				t.Fatalf("makeup date = %v, want %q", got, test.want)
			}
		})
	}
}

func TestBackfillRestoresGrantedStreakThroughLaterClaims(t *testing.T) {
	t.Parallel()
	calendar := attendanceCalendar{
		opening: attendanceOpening{LastAttendanceDate: "2026-12-20", CurrentStreak: 8, TotalDays: 99, LongestStreak: 23},
		grant:   attendanceStreakGrant{EffectiveOn: "2026-12-28", Days: 730},
		dates:   []string{"2026-12-29", "2026-12-31", "2027-01-01"},
	}
	stats, atSettlement, err := calendar.project("2026-12-30")
	if err != nil || atSettlement != 732 || stats.CurrentStreak != 734 || stats.TotalDays != 103 ||
		stats.LongestStreak != 734 || stats.LastAttendanceDate != "2027-01-01" {
		t.Fatalf("projected stats = %+v, streak on makeup date = %d, error = %v", stats, atSettlement, err)
	}
}
