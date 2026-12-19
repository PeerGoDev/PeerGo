package medals

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

// TestPostgresRevokeReplayAfterReinstatementKeepsRestoredState covers the audit
// idempotency of a staff revoke. The lifecycle event id is the request id, so a
// replayed revoke returns the original receipt even after an administrator has
// reinstated the medal; a delayed retry must never revoke it a second time.
func TestPostgresRevokeReplayAfterReinstatementKeepsRestoredState(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	repository, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(repository, &medalAuthorizerStub{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	staff, member := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{staff, member} {
		if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status)
VALUES ($1, $2, $3, 'Revoke replay fixture', 'active')`, id, uuid.New(), "rr-"+id.String()[:8]); err != nil {
			t.Fatal(err)
		}
	}
	var medalID int64
	if err := pool.QueryRow(ctx, `
INSERT INTO economy.medal_definitions (
    name, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus,
    is_workgroup, pool_eligible, periodic_reward_magic, inventory, created_at, updated_at
) VALUES ('收回幂等回放校验勋章', 'purchase', 200, 7, false, 0, 250, 0, 0, 0, false, false, 0, 3, $1, $1)
RETURNING id`, now).Scan(&medalID); err != nil {
		t.Fatal(err)
	}
	actor := authz.StaffActor{Subject: authz.Subject{ID: staff, Status: authz.SubjectActive}}
	if _, err := service.Grant(ctx, actor, uuid.New(), member, medalID, "发放用于收回幂等回放校验的普通勋章。"); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var value string
		if err := pool.QueryRow(ctx, `
SELECT state FROM economy.user_medals WHERE user_id=$1 AND medal_id=$2`, member, medalID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	eventCount := func(kind string) int {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `
SELECT count(*) FROM economy.medal_lifecycle_events
WHERE user_id=$1 AND medal_id=$2 AND event_kind=$3`, member, medalID, kind).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}

	revokeReason := "管理员收回该勋章用于幂等回放校验。"
	revokeRequestID := uuid.New()
	receipt, err := service.Revoke(ctx, actor, revokeRequestID, member, medalID, revokeReason)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got := state(); got != StateCommemorative {
		t.Fatalf("state after revoke = %s, want commemorative", got)
	}
	if got := eventCount("staff_revoke"); got != 1 {
		t.Fatalf("staff_revoke events after revoke = %d, want 1", got)
	}

	// A replay of the same request returns the stored receipt unchanged.
	replay, err := service.Revoke(ctx, actor, revokeRequestID, member, medalID, revokeReason)
	if err != nil {
		t.Fatalf("replay revoke: %v", err)
	}
	if replay.UserMedalID != receipt.UserMedalID || !replay.RevokedAt.Equal(receipt.RevokedAt) {
		t.Fatalf("replay receipt = %+v, want %+v", replay, receipt)
	}
	if got := eventCount("staff_revoke"); got != 1 {
		t.Fatalf("staff_revoke events after replay = %d, want 1", got)
	}

	// The existing receipt parameter check still rejects a reused request id
	// with different arguments.
	if _, err := service.Revoke(ctx, actor, revokeRequestID, member, medalID, "不同的收回原因用于校验幂等参数冲突。"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("revoke replay with changed reason got %v, want ErrIdempotencyConflict", err)
	}

	// A second administrator action can arrive after the first has already
	// moved the medal to commemorative, for example from a stale browser tab.
	noopRequestID := uuid.New()
	noopReason := "再次提交这枚已经收回的勋章。"
	noop, err := service.Revoke(ctx, actor, noopRequestID, member, medalID, noopReason)
	if err != nil {
		t.Fatalf("revoke already-commemorative medal: %v", err)
	}
	if noop.UserMedalID != receipt.UserMedalID || !noop.RevokedAt.Equal(receipt.RevokedAt) {
		t.Fatalf("no-op receipt = %+v, want %+v", noop, receipt)
	}

	if _, err := service.Reinstate(ctx, actor, uuid.New(), member, medalID, "管理员恢复该勋章用于幂等回放校验。"); err != nil {
		t.Fatalf("reinstate: %v", err)
	}
	if got := state(); got != StateOwned {
		t.Fatalf("state after reinstate = %s, want owned", got)
	}
	if got := eventCount("medal_reinstate"); got != 1 {
		t.Fatalf("medal_reinstate events = %d, want 1", got)
	}

	// The stale revoke arrives after the reinstatement: it must return the old
	// receipt, leave the restored state alone and append no second revoke.
	stale, err := service.Revoke(ctx, actor, revokeRequestID, member, medalID, revokeReason)
	if err != nil {
		t.Fatalf("stale revoke replay: %v", err)
	}
	if stale.UserMedalID != receipt.UserMedalID || !stale.RevokedAt.Equal(receipt.RevokedAt) {
		t.Fatalf("stale replay receipt = %+v, want %+v", stale, receipt)
	}
	noopReplay, err := service.Revoke(ctx, actor, noopRequestID, member, medalID, noopReason)
	if err != nil {
		t.Fatalf("stale no-op replay: %v", err)
	}
	if noopReplay.UserMedalID != noop.UserMedalID || !noopReplay.RevokedAt.Equal(noop.RevokedAt) {
		t.Fatalf("stale no-op receipt = %+v, want %+v", noopReplay, noop)
	}
	if got := state(); got != StateOwned {
		t.Fatalf("state after stale replays = %s, want owned", got)
	}
	if got := eventCount("staff_revoke_noop"); got != 1 {
		t.Fatalf("staff_revoke_noop events after stale replay = %d, want 1", got)
	}
	if got := eventCount("staff_revoke"); got != 1 {
		t.Fatalf("staff_revoke events after stale replay = %d, want 1", got)
	}
}
