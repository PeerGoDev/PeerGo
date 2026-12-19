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

// TestPostgresRejectsWearingCommemorativeMedalUntilReinstated covers the
// administrator lifecycle: revoke -> member wear attempt rejected ->
// administrator reinstate -> member wear allowed again. The check lives in
// SetWearing (server side), not only in the disabled front-end button.
func TestPostgresRejectsWearingCommemorativeMedalUntilReinstated(t *testing.T) {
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
VALUES ($1, $2, $3, 'Commemorative wear fixture', 'active')`, id, uuid.New(), "cw-"+id.String()[:8]); err != nil {
			t.Fatal(err)
		}
	}
	var medalID int64
	if err := pool.QueryRow(ctx, `
INSERT INTO economy.medal_definitions (
    name, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus,
    is_workgroup, pool_eligible, periodic_reward_magic, inventory, created_at, updated_at
) VALUES ('纪念态佩戴校验勋章', 'purchase', 200, 7, false, 0, 250, 0, 0, 0, false, false, 0, 3, $1, $1)
RETURNING id`, now).Scan(&medalID); err != nil {
		t.Fatal(err)
	}
	actor := authz.StaffActor{Subject: authz.Subject{ID: staff, Status: authz.SubjectActive}}
	if _, err := service.Grant(ctx, actor, uuid.New(), member, medalID, "发放用于收回与恢复佩戴链路校验的普通勋章。"); err != nil {
		t.Fatal(err)
	}
	holdingVersion := func() int64 {
		t.Helper()
		var version int64
		if err := pool.QueryRow(ctx, `
SELECT version FROM economy.user_medals WHERE user_id=$1 AND medal_id=$2`, member, medalID).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	wear := func(wearing bool) (Holding, error) {
		return repository.SetWearing(ctx, WearCommand{
			UserID: member, MedalID: medalID, ExpectedVersion: holdingVersion(),
			Wearing: wearing, Now: now,
		})
	}
	overview := func() MemberOverview {
		t.Helper()
		result, err := repository.MemberOverview(ctx, member, now)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	// Baseline: an owned medal can be worn and contributes its benefit.
	if _, err := wear(true); err != nil {
		t.Fatalf("wear owned medal: %v", err)
	}
	if got := overview(); got.WearingCount != 1 || got.Benefits.UploadBonusBPS != 250 {
		t.Fatalf("owned wearing projection = +%d count %d, want 1 / 250", got.WearingCount, got.Benefits.UploadBonusBPS)
	}

	if _, err := service.Revoke(ctx, actor, uuid.New(), member, medalID, "管理员收回该勋章用于纪念态佩戴校验。"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	var state string
	if err := pool.QueryRow(ctx, `
SELECT state FROM economy.user_medals WHERE user_id=$1 AND medal_id=$2`, member, medalID).Scan(&state); err != nil || state != StateCommemorative {
		t.Fatalf("state after revoke = %s, %v", state, err)
	}
	if _, err := wear(true); !errors.Is(err, ErrCommemorative) {
		t.Fatalf("wear commemorative medal got %v, want ErrCommemorative", err)
	}
	if _, err := wear(false); !errors.Is(err, ErrCommemorative) {
		t.Fatalf("unwear commemorative medal got %v, want ErrCommemorative", err)
	}
	if got := overview(); got.WearingCount != 0 || got.Benefits.UploadBonusBPS != 0 {
		t.Fatalf("commemorative projection = %d / +%d, want 0 / 0", got.WearingCount, got.Benefits.UploadBonusBPS)
	}

	if _, err := service.Reinstate(ctx, actor, uuid.New(), member, medalID, "管理员恢复该勋章佩戴资格用于链路校验。"); err != nil {
		t.Fatalf("reinstate: %v", err)
	}
	if _, err := wear(true); err != nil {
		t.Fatalf("wear after reinstate: %v", err)
	}
	if got := overview(); got.WearingCount != 1 || got.Benefits.UploadBonusBPS != 250 {
		t.Fatalf("reinstated projection = %d / +%d, want 1 / 250", got.WearingCount, got.Benefits.UploadBonusBPS)
	}
}
