package accountretention

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

type testReminders struct {
	refs []uuid.UUID
}

func (sender *testReminders) SendAccountRetentionReminder(_ context.Context, ref uuid.UUID) error {
	sender.refs = append(sender.refs, ref)
	return nil
}

type unusedDecisionRecorder struct{}

func (unusedDecisionRecorder) RecordDecision(context.Context, authz.Request, authz.Decision) error {
	return errors.New("unexpected authorization decision")
}

func TestAccountRetentionPolicyAndLifecycle(t *testing.T) {
	dsn := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if dsn == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo, err := NewRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := authz.NewService(authz.NewPostgresRepository(pool), unusedDecisionRecorder{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.ValidateCatalog(ctx); err != nil {
		t.Fatalf("catalog after migration: %v", err)
	}
	policy, err := readPolicy(ctx, pool, "")
	if err != nil || policy.Enabled || policy.ReminderDays != 30 || policy.PenaltyDays != 60 ||
		policy.DailyMagic != 5000 || policy.ProtectionPrice != 150000 || policy.ProtectionDays != 60 || !policy.DisableAtZero {
		t.Fatalf("initial policy = %+v, %v", policy, err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	account := func(amount int64) (uuid.UUID, uuid.UUID) {
		id, ref := uuid.New(), uuid.New()
		exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status,created_at,updated_at)
VALUES ($1,$2,$3,$3,'active',$4,$4)`, id, ref, id.String(), start.Add(-100*retentionDay))
		exec(`INSERT INTO identity.user_activity (user_id,last_active_at,updated_at) VALUES ($1,$2,$2)`,
			id, start.Add(-100*retentionDay))
		key := "retention-test-opening:" + id.String()
		_, err := repo.ledger.Record(ctx, economy.RecordCommand{
			TransactionID: uuid.New(), TransactionType: economy.TransactionSeedingReward,
			IdempotencyKey: key, SourceReference: key, PayloadSHA256: [32]byte{1},
			OccurredAt: start.Add(-retentionDay), RecordedAt: start.Add(-retentionDay),
			Postings: []economy.PostingInput{
				{AccountID: id, Amount: amount},
				{AccountID: economy.SeedingMintAccountID(), Amount: -amount},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return id, ref
	}
	buyer, buyerRef := account(200_000)
	dormant, dormantRef := account(6999)
	if _, err := repo.buyProtection(ctx, buyer, uuid.New(), policy.Version, start); !errors.Is(err, ErrPaused) {
		t.Fatalf("paused purchase = %v", err)
	}
	input := policy.PolicyInput
	input.Enabled = true
	enabled, err := repo.updatePolicy(ctx, buyer, uuid.New(), policy.Version, input, start)
	if err != nil || !enabled.Enabled || !enabled.EnabledSince.Equal(start) {
		t.Fatalf("enabled policy = %+v, %v", enabled, err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `UPDATE identity.account_retention_policy
SET version=$1, enabled_since=NULL, changed_by=NULL, authorization_decision_id=NULL, updated_at=now() WHERE singleton`, policy.Version)
	}()

	requestID := uuid.New()
	boughtAt := start.Add(4 * retentionDay)
	until, err := repo.buyProtection(ctx, buyer, requestID, enabled.Version, boughtAt)
	if err != nil || !until.Equal(start.Add(64*retentionDay)) {
		t.Fatalf("purchase = %s, %v", until, err)
	}
	replayed, err := repo.buyProtection(ctx, buyer, requestID, enabled.Version, boughtAt.Add(time.Minute))
	if err != nil || !replayed.Equal(until) {
		t.Fatalf("purchase retry = %s, %v", replayed, err)
	}
	if _, err := repo.buyProtection(ctx, dormant, uuid.New(), policy.Version, boughtAt); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale purchase = %v", err)
	}
	if _, err := repo.buyProtection(ctx, dormant, uuid.New(), enabled.Version, boughtAt); !errors.Is(err, economy.ErrInsufficientBalance) {
		t.Fatalf("insufficient purchase = %v", err)
	}

	sender := &testReminders{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sweep := func(day int, extra time.Duration) {
		t.Helper()
		if err := repo.sweep(ctx, start.Add(time.Duration(day)*retentionDay+extra), sender, logger); err != nil {
			t.Fatal(err)
		}
	}
	sweep(29, 0)
	if len(sender.refs) != 0 {
		t.Fatalf("initial inactivity was retroactive: %v", sender.refs)
	}
	sweep(30, 0)
	sweep(30, time.Minute)
	if len(sender.refs) != 2 ||
		!((sender.refs[0] == dormantRef && sender.refs[1] == buyerRef) ||
			(sender.refs[0] == buyerRef && sender.refs[1] == dormantRef)) {
		t.Fatalf("reminders = %v", sender.refs)
	}

	exec(`INSERT INTO identity.sessions (id,token_hash,user_id,audience,created_at,last_seen_at,expires_at)
VALUES ($1,decode(replace($1::uuid::text,'-','')||replace($1::uuid::text,'-',''),'hex'),$2,'web',$3,$3,$4)`,
		uuid.New(), dormant, start, start.Add(90*retentionDay))
	sweep(60, 0)
	sweep(60, 23*time.Hour)
	active, err := readAccount(ctx, pool, enabled, dormant)
	if err != nil || !active.active || active.balance != 1999 {
		t.Fatalf("first penalty = %+v, %v", active, err)
	}
	sweep(61, 0)
	disabled, err := readAccount(ctx, pool, enabled, dormant)
	if err != nil || disabled.active || disabled.balance != 0 {
		t.Fatalf("depleted account = %+v, %v", disabled, err)
	}
	var revoked bool
	if err := pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM identity.sessions WHERE user_id=$1`, dormant).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("disabled sessions revoked = %v, %v", revoked, err)
	}
	protected, err := readAccount(ctx, pool, enabled, buyer)
	if err != nil || !protected.active || protected.balance != 50_000 ||
		protected.protectedUntil == nil || !protected.protectedUntil.Equal(until) {
		t.Fatalf("protection = %+v, %v", protected, err)
	}
	sweep(64, 0)
	expired, err := readAccount(ctx, pool, enabled, buyer)
	if err != nil || expired.balance != 45_000 {
		t.Fatalf("expired protection = %+v, %v", expired, err)
	}
}
