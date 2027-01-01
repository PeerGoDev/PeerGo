package attendance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	platformpostgres "github.com/peergo/peergo/services/core/internal/platform/postgres"
)

func TestPostgresMakeupFillsOnlyTheNextMissedDay(t *testing.T) {
	databaseURL := strings.TrimSpace(os.Getenv("PEERGO_TEST_CORE_DATABASE_URL"))
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("pgxpool.New() error = %v", err)
	}
	t.Cleanup(pool.Close)
	if err := platformpostgres.RequireCurrentMigration(ctx, pool); err != nil {
		t.Fatalf("RequireCurrentMigration() error = %v", err)
	}
	repository, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresRepository() error = %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	userID := uuid.New()
	if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $3, $3, 'active', $4, $4)`, userID, uuid.New(), fmt.Sprintf("makeup-it-%s", userID.String()[:8]), now.AddDate(0, 0, -30)); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	if _, err := repository.Claim(ctx, ClaimCommand{RequestID: uuid.New(), UserID: userID, Mode: ModeFixed, Now: now.AddDate(0, 0, -3)}); err != nil {
		t.Fatalf("Claim(three days ago) error = %v", err)
	}
	overview, err := repository.Overview(ctx, userID, now, 10)
	if err != nil || overview.MakeupDate == nil || overview.MakeupCards != 0 {
		t.Fatalf("Overview() makeup = %v cards=%d, %v", overview.MakeupDate, overview.MakeupCards, err)
	}
	firstGap := *overview.MakeupDate
	if _, err := repository.Makeup(ctx, ClaimCommand{RequestID: uuid.New(), UserID: userID, Now: now}); !errors.Is(err, ErrNoMakeupCard) {
		t.Fatalf("Makeup(without card) error = %v, want ErrNoMakeupCard", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO economy.member_item_balances
(user_id,item_key,quantity,version,updated_at) VALUES ($1,'makeup_card',2,1,$2)`, userID, now); err != nil {
		t.Fatalf("seed existing makeup cards: %v", err)
	}

	request := uuid.New()
	type result struct {
		record Record
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			record, err := repository.Makeup(ctx, ClaimCommand{RequestID: request, UserID: userID, Now: now})
			results <- result{record, err}
		}()
	}
	close(start)
	first, retry := <-results, <-results
	for _, outcome := range []result{first, retry} {
		if outcome.err != nil || !outcome.record.Makeup || outcome.record.AttendanceDate != firstGap || outcome.record.CurrentStreak != 2 {
			t.Fatalf("Makeup(concurrent request) = %+v, %v", outcome.record, outcome.err)
		}
	}
	if first.record.ID != retry.record.ID || first.record.Replayed == retry.record.Replayed {
		t.Fatalf("expected one makeup receipt and one replay, got %+v and %+v", first.record, retry.record)
	}
	if _, err := repository.Claim(ctx, ClaimCommand{RequestID: request, UserID: userID, Mode: ModeFixed, Now: now}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("Claim(reusing makeup request) error = %v, want ErrIdempotencyConflict", err)
	}
	second, err := repository.Makeup(ctx, ClaimCommand{RequestID: uuid.New(), UserID: userID, Now: now})
	if err != nil || second.CurrentStreak != 3 {
		t.Fatalf("Makeup(second) = %+v, %v", second, err)
	}
	overview, err = repository.Overview(ctx, userID, now, 10)
	if err != nil || overview.MakeupDate != nil || overview.MakeupCards != 0 || overview.CurrentStreak != 3 {
		t.Fatalf("Overview(after makeups) date=%v cards=%d streak=%d, %v", overview.MakeupDate, overview.MakeupCards, overview.CurrentStreak, err)
	}
	today, err := repository.Claim(ctx, ClaimCommand{RequestID: uuid.New(), UserID: userID, Mode: ModeFixed, Now: now})
	if err != nil || today.CurrentStreak != 4 || today.Makeup {
		t.Fatalf("Claim(today) = %+v, %v", today, err)
	}
	if _, err := repository.Makeup(ctx, ClaimCommand{RequestID: uuid.New(), UserID: userID, Now: now}); !errors.Is(err, ErrMakeupUnavailable) {
		t.Fatalf("Makeup(after today) error = %v, want ErrMakeupUnavailable", err)
	}
	var events int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FROM economy.member_item_events WHERE user_id = $1 AND delta = -1`, userID).Scan(&events); err != nil || events != 2 {
		t.Fatalf("makeup card events = %d, %v", events, err)
	}

	t.Run("makeups after today's claim restore gaps in order", func(t *testing.T) {
		member := uuid.New()
		if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $3, $3, 'active', $4, $4)`,
			member, uuid.New(), fmt.Sprintf("gaps-it-%s", member.String()[:8]), now.AddDate(0, 0, -30)); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO economy.member_item_balances
(user_id,item_key,quantity,version,updated_at) VALUES ($1,'makeup_card',4,1,$2)`, member, now); err != nil {
			t.Fatal(err)
		}
		var original Record
		for _, offset := range []int{-10, -6, -5, -3, -2, 0} {
			original, err = repository.Claim(ctx, ClaimCommand{
				RequestID: uuid.New(), UserID: member, Mode: ModeFixed, Now: now.AddDate(0, 0, offset),
			})
			if err != nil {
				t.Fatalf("claim on offset %d: %v", offset, err)
			}
		}
		date, err := time.Parse(time.DateOnly, original.AttendanceDate)
		if err != nil {
			t.Fatal(err)
		}
		for i, offset := range []int{-7, -4, -1} {
			want := date.AddDate(0, 0, offset).Format(time.DateOnly)
			// Even a one-row history must not hide earlier gaps.
			before, err := repository.Overview(ctx, member, now, 1)
			if err != nil || !before.ClaimedToday || before.MakeupDate == nil || *before.MakeupDate != want ||
				before.MakeupCards != int32(4-i) || before.CurrentStreak != 1 || before.TotalDays != int32(6+i) {
				t.Fatalf("overview before making up %s = %+v, %v", want, before, err)
			}
			record, err := repository.Makeup(ctx, ClaimCommand{RequestID: uuid.New(), UserID: member, Now: now})
			if err != nil || !record.Makeup || record.AttendanceDate != want || record.TotalDays != int32(7+i) ||
				record.CurrentStreak != int32(1+3*i) || record.LongestStreak != []int32{3, 6, 8}[i] {
				t.Fatalf("make up %s = %+v, %v", want, record, err)
			}
		}
		if _, err := repository.Makeup(ctx, ClaimCommand{RequestID: uuid.New(), UserID: member, Now: now}); !errors.Is(err, ErrMakeupUnavailable) {
			t.Fatalf("make up outside the window: %v", err)
		}
		after, err := repository.Overview(ctx, member, now, 10)
		if err != nil || after.MakeupDate != nil || after.MakeupCards != 1 || after.CurrentStreak != 8 ||
			after.TotalDays != 9 || after.LongestStreak != 8 || after.TodayRecord == nil ||
			after.TodayRecord.ID != original.ID || after.TodayRecord.CurrentStreak != 1 ||
			after.TodayRecord.TotalReward != original.TotalReward {
			t.Fatalf("overview after filling gaps = %+v, %v", after, err)
		}
		// Yesterday's backfilled receipt is now before the lookback window.
		later, err := repository.Overview(ctx, member, now.AddDate(0, 0, 7), 1)
		if err != nil || later.TotalDays != 9 || later.LongestStreak != 8 || later.CurrentStreak != 0 {
			t.Fatalf("streak and totals after the window moves = %+v, %v", later, err)
		}
		next, err := repository.Claim(ctx, ClaimCommand{
			RequestID: uuid.New(), UserID: member, Mode: ModeFixed, Now: now.AddDate(0, 0, 1),
		})
		if err != nil || next.CurrentStreak != 9 || next.TotalDays != 10 || next.LongestStreak != 9 {
			t.Fatalf("claim after filling gaps = %+v, %v", next, err)
		}
	})

	t.Run("granted streaks preserve daily claims", func(t *testing.T) {
		newMember := uuid.New()
		if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $3, $3, 'active', $4, $4)`,
			newMember, uuid.New(), fmt.Sprintf("streak-it-%s", newMember.String()[:8]), now); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
INSERT INTO economy.attendance_streak_grants (user_id, effective_on, streak_days, reason, granted_at)
VALUES ($1, $3::date, 730, 'integration test grant', $4),
       ($2, $3::date, 730, 'integration test grant', $4)`,
			userID, newMember, today.AttendanceDate, now); err != nil {
			t.Fatal(err)
		}

		alreadyClaimed, err := repository.Overview(ctx, userID, now, 10)
		if err != nil || !alreadyClaimed.ClaimedToday || alreadyClaimed.TotalDays != 4 ||
			alreadyClaimed.CurrentStreak != 730 || alreadyClaimed.StreakGrantDays != 730 ||
			alreadyClaimed.TodayRecord == nil || alreadyClaimed.TodayRecord.CurrentStreak != 4 {
			t.Fatalf("grant with existing claim = %+v, %v", alreadyClaimed, err)
		}
		unclaimed, err := repository.Overview(ctx, newMember, now, 10)
		if err != nil || unclaimed.ClaimedToday || unclaimed.TotalDays != 0 ||
			unclaimed.CurrentStreak != 730 || len(unclaimed.History) != 0 {
			t.Fatalf("grant without any claim = %+v, %v", unclaimed, err)
		}
		firstReal, err := repository.Claim(ctx, ClaimCommand{
			RequestID: uuid.New(), UserID: newMember, Mode: ModeFixed, Now: now,
		})
		if err != nil || firstReal.CurrentStreak != 730 || firstReal.TotalDays != 1 {
			t.Fatalf("first real claim on grant day = %+v, %v", firstReal, err)
		}
		next, err := repository.Claim(ctx, ClaimCommand{
			RequestID: uuid.New(), UserID: userID, Mode: ModeFixed, Now: now.AddDate(0, 0, 1),
		})
		if err != nil || next.CurrentStreak != 731 || next.TotalDays != 5 {
			t.Fatalf("first claim after grant = %+v, %v", next, err)
		}
		afterMiss, err := repository.Overview(ctx, userID, now.AddDate(0, 0, 3), 10)
		if err != nil || afterMiss.CurrentStreak != 0 || afterMiss.LongestStreak != 731 ||
			afterMiss.MakeupDate == nil || *afterMiss.MakeupDate <= next.AttendanceDate {
			t.Fatalf("overview after a missed day = %+v, %v", afterMiss, err)
		}
	})
}
