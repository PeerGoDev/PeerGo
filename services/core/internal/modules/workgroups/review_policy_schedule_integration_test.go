package workgroups

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReviewPolicyScheduledEditsKeepMonthAndHistory(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repository := NewPostgresRepository(pool)
	staff := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO identity.users (id,credential_ref,username,display_name,status)
VALUES ($1,$2,$3,'Schedule test','active')`, staff, uuid.New(), "schedule-"+staff.String()[:8]); err != nil {
		t.Fatal(err)
	}

	now := canonicalTime(time.Now())
	currentMonth := calendarMonthStart(now)
	before, err := repository.contributionPolicy(ctx, GroupReview, currentMonth)
	if err != nil {
		t.Fatal(err)
	}
	var latestMonth *time.Time
	if err := pool.QueryRow(ctx, `SELECT max(effective_from) FILTER (WHERE isfinite(effective_from))
FROM workgroups.contribution_policy_revisions WHERE group_kind='review'`).Scan(&latestMonth); err != nil {
		t.Fatal(err)
	}
	firstMonth := currentMonth.AddDate(0, 1, 0)
	if latestMonth != nil && !latestMonth.Before(firstMonth) {
		firstMonth = calendarMonthStart(*latestMonth).AddDate(0, 1, 0)
	}
	secondMonth := firstMonth.AddDate(0, 1, 0)
	newCommand := func(month time.Time, votes int64, replaces int64, terms *ReviewPayrollTerms) IssueContributionPolicyCommand {
		return IssueContributionPolicyCommand{
			GroupKind: GroupReview, EffectiveFrom: month, TargetValue: votes, ReplacesRevision: replaces,
			ReviewPayroll: terms, ActorID: staff, RequestID: uuid.New(), AuthorizationDecisionID: uuid.New(),
			Reason: "scheduled policy integration fixture", OccurredAt: now,
		}
	}
	schedule := func(command IssueContributionPolicyCommand) ContributionPolicy {
		t.Helper()
		policy, err := repository.IssueContributionPolicy(ctx, command)
		if err != nil {
			t.Fatal(err)
		}
		return policy
	}
	firstTerms := ReviewPayrollTerms{AccuracyPercent: 90, BonusPerVote: 500}
	secondTerms := ReviewPayrollTerms{AccuracyPercent: 95, BonusPerVote: 600}
	first := schedule(newCommand(firstMonth, 27, 0, &firstTerms))
	second := schedule(newCommand(secondMonth, 29, 0, &secondTerms))
	attempts := []IssueContributionPolicyCommand{
		newCommand(firstMonth, 31, first.Revision, nil),
		newCommand(firstMonth, 32, first.Revision, nil),
	}
	type attempt struct {
		command IssueContributionPolicyCommand
		policy  ContributionPolicy
		err     error
	}
	results := make(chan attempt, len(attempts))
	for _, command := range attempts {
		go func() {
			policy, err := repository.IssueContributionPolicy(ctx, command)
			results <- attempt{command: command, policy: policy, err: err}
		}()
	}
	var winner attempt
	var conflicts int
	for range attempts {
		result := <-results
		if errors.Is(result.err, ErrContributionPolicyConflict) {
			conflicts++
		} else if result.err != nil {
			t.Fatal(result.err)
		} else {
			winner = result
		}
	}
	edit := winner.policy
	if conflicts != 1 || edit.Revision != second.Revision+1 || edit.ReplacesRevision != first.Revision ||
		edit.EffectiveFrom == nil || !edit.EffectiveFrom.Equal(firstMonth) ||
		edit.ReviewPayrollTerms != firstTerms {
		t.Fatalf("concurrent edit returned %+v with %d conflicts", edit, conflicts)
	}
	replay := schedule(winner.command)
	if !replay.Replayed || replay.Revision != edit.Revision {
		t.Fatalf("edit retry returned %+v", replay)
	}

	page, err := repository.ListContributionPolicies(ctx, GroupReview, 20, 0, now)
	if err != nil || len(page.Items) < 3 || page.Items[0].Revision != second.Revision ||
		page.Items[1].Revision != edit.Revision || !page.MinimumEffectiveFrom.Equal(secondMonth.AddDate(0, 1, 0)) {
		t.Fatalf("timeline after edit = %+v, error = %v", page, err)
	}
	foundOriginal := false
	for _, policy := range page.Items {
		if policy.Revision == first.Revision {
			if policy.TimelineState != ContributionPolicySuperseded || policy.TargetValue != first.TargetValue ||
				policy.ReviewPayrollTerms != firstTerms {
				t.Fatalf("original revision = %+v", policy)
			}
			foundOriginal = true
			break
		}
	}
	if !foundOriginal {
		t.Fatal("original revision missing from history")
	}
	for _, expected := range []struct {
		month  time.Time
		policy ContributionPolicy
	}{{currentMonth, before}, {firstMonth, edit}, {secondMonth, second}} {
		actual, err := repository.contributionPolicy(ctx, GroupReview, expected.month)
		if err != nil || actual.Revision != expected.policy.Revision || actual.TargetValue != expected.policy.TargetValue ||
			actual.ReviewPayrollTerms != expected.policy.ReviewPayrollTerms {
			t.Fatalf("policy at %s = %+v, error = %v", expected.month, actual, err)
		}
	}
	expired := newCommand(firstMonth, 35, edit.Revision, nil)
	expired.OccurredAt = firstMonth
	if _, err := repository.IssueContributionPolicy(ctx, expired); !errors.Is(err, ErrContributionPolicyConflict) {
		t.Fatalf("edit at exact activation time = %v", err)
	}
	if _, err := repository.IssueContributionPolicy(ctx, newCommand(secondMonth, 35, edit.Revision, nil)); !errors.Is(err, ErrContributionPolicyConflict) {
		t.Fatalf("attempt to move an existing revision = %v", err)
	}
	third := schedule(newCommand(secondMonth.AddDate(0, 1, 0), 30, 0, nil))
	if third.ReviewPayrollTerms != secondTerms || third.Revision != edit.Revision+1 {
		t.Fatalf("new later month inherited wrong terms: %+v", third)
	}
}

func TestWorkgroupPolicyImmediateAndScheduledEditsAcrossGroups(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repository := NewPostgresRepository(pool)
	staff := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO identity.users (id,credential_ref,username,display_name,status)
VALUES ($1,$2,$3,'Settings test','active')`, staff, uuid.New(), "rule-edit-"+staff.String()[:8]); err != nil {
		t.Fatal(err)
	}

	now := canonicalTime(time.Now())
	month := calendarMonthStart(now)
	lastMonth := month.AddDate(0, -1, 0)
	for _, group := range []GroupKind{GroupReview, GroupRetention, GroupReseed} {
		t.Run(string(group), func(t *testing.T) {
			prior, err := repository.contributionPolicy(ctx, group, lastMonth)
			if err != nil {
				t.Fatal(err)
			}
			page, err := repository.ListContributionPolicies(ctx, group, 20, 0, now)
			if err != nil || page.Current == nil {
				t.Fatalf("read current settings: %+v, %v", page, err)
			}
			previous, scheduledMonth := *page.Current, page.MinimumEffectiveFrom
			write := func(command IssueContributionPolicyCommand) ContributionPolicy {
				t.Helper()
				policy, err := repository.IssueContributionPolicy(ctx, command)
				if err != nil {
					t.Fatal(err)
				}
				return policy
			}
			command := IssueContributionPolicyCommand{
				GroupKind: group, TargetValue: max(previous.TargetValue, page.Items[0].TargetValue) + 10,
				ActorID: staff, RequestID: uuid.New(), AuthorizationDecisionID: uuid.New(),
				Reason: "change workgroup contribution settings", OccurredAt: now,
				EffectiveFrom: scheduledMonth,
			}
			oldSchedule := write(command)
			command.RequestID = uuid.New()
			command.TargetValue++
			command.ReplacesRevision = oldSchedule.Revision
			newSchedule := write(command)

			command.RequestID = uuid.New()
			command.TargetValue++
			command.EffectiveFrom = month
			command.ReplacesRevision = previous.Revision
			command.EditCurrent = true
			current := write(command)
			if current.TimelineState != ContributionPolicyActive || !current.EffectiveFrom.Equal(month) {
				t.Fatalf("immediate settings = %+v", current)
			}
			replay := write(command)
			if !replay.Replayed || replay.Revision != current.Revision {
				t.Fatalf("immediate edit replay = %+v", replay)
			}

			command.RequestID = uuid.New()
			command.TargetValue++
			if _, err := repository.IssueContributionPolicy(ctx, command); !errors.Is(err, ErrContributionPolicyConflict) {
				t.Fatalf("stale immediate edit error = %v", err)
			}
			for _, expected := range []struct {
				month    time.Time
				revision int64
			}{{lastMonth, prior.Revision}, {month, current.Revision}, {scheduledMonth, newSchedule.Revision}} {
				actual, err := repository.contributionPolicy(ctx, group, expected.month)
				if err != nil || actual.Revision != expected.revision {
					t.Fatalf("rule for %s = %+v, %v, expected revision %d", expected.month, actual, err, expected.revision)
				}
			}
		})
	}
}
