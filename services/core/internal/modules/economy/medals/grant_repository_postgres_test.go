package medals

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
)

func TestPostgresGrantsExistingMedalAndKeepsOneReceiptPerRequest(t *testing.T) {
	databaseURL := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	authorization, err := authz.NewService(authz.NewPostgresRepository(pool), catalogTestRecorder{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := authorization.ValidateCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	var canGrant bool
	if err := pool.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM authz.role_permissions
    WHERE role_id = 'site_admin' AND action = 'economy.medal.grant'
)`).Scan(&canGrant); err != nil || !canGrant {
		t.Fatalf("site administrator medal grant permission = %v, %v", canGrant, err)
	}

	repository, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	staff, recipient := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{staff, recipient} {
		if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status)
VALUES ($1, $2, $3, 'Medal grant fixture', 'active')`, id, uuid.New(), "medal-"+id.String()[:8]); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	var medalID int64
	// Legacy grants can target a definition imported before any staff edits.
	if err := pool.QueryRow(ctx, `
INSERT INTO economy.medal_definitions (
    name, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus,
    is_workgroup, pool_eligible, periodic_reward_magic, inventory, created_at, updated_at
) VALUES ('旧站活动勋章', 'purchase', 200, 7, false, 0, 0, 0, 0, 0, false, false, 0, 3, $1, $1)
RETURNING id`, now).Scan(&medalID); err != nil {
		t.Fatal(err)
	}
	authorizer := &medalAuthorizerStub{}
	service, err := NewService(repository, authorizer, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	actor := authz.StaffActor{Subject: authz.Subject{ID: staff, Status: authz.SubjectActive}}
	requestId := uuid.New()
	const reason = "向参加社区活动的用户发放纪念勋章。"
	receipt, err := service.Grant(ctx, actor, requestId, recipient, medalID, reason)
	if err != nil || receipt.UserMedalID < 1 || receipt.ExpiresAt == nil || !receipt.ExpiresAt.Equal(now.AddDate(0, 0, 7)) {
		t.Fatalf("grant = %+v, %v", receipt, err)
	}
	if authorizer.requests[0].Action != authz.ActionEconomyMedalGrant {
		t.Fatalf("grant used action %s", authorizer.requests[0].Action)
	}
	replayed, err := service.Grant(ctx, actor, requestId, recipient, medalID, reason)
	if err != nil || replayed.UserMedalID != receipt.UserMedalID || !replayed.GrantedAt.Equal(receipt.GrantedAt) {
		t.Fatalf("replay = %+v, %v", replayed, err)
	}
	if _, err := service.Grant(ctx, actor, requestId, recipient, medalID, reason+"原因变更"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed request should conflict: %v", err)
	}
	if _, err := service.Grant(ctx, actor, uuid.New(), recipient, medalID, reason); !errors.Is(err, ErrAlreadyOwned) {
		t.Fatalf("duplicate grant error = %v", err)
	}
	var showcaseID int64
	if err := pool.QueryRow(ctx, `
INSERT INTO economy.medal_definitions (
    name, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus,
    is_workgroup, pool_eligible, periodic_reward_magic, created_at, updated_at
) VALUES ('社区荣誉勋章', 'grant', 0, 0, true, 0, 0, 0, 0, 0, false, false, 0, $1, $1)
RETURNING id`, now).Scan(&showcaseID); err != nil {
		t.Fatal(err)
	}
	overview, err := repository.MemberOverview(ctx, recipient, now)
	if err != nil || overview.OwnedCount != 1 || overview.WearingCount != 0 {
		t.Fatalf("member ownership projection = %+v, %v", overview, err)
	}
	ownedIndex := slices.IndexFunc(overview.Items, func(item MemberMedal) bool { return item.ID == medalID })
	if ownedIndex < 0 || overview.Items[ownedIndex].Holding == nil || overview.Items[ownedIndex].ShopVisible || overview.Items[ownedIndex].Purchasable {
		t.Fatal("hidden medal must remain in the owner's collection without appearing in the shop")
	}
	visibleIndex := slices.IndexFunc(overview.Items, func(item MemberMedal) bool { return item.ID == showcaseID })
	if visibleIndex < 0 || !overview.Items[visibleIndex].ShopVisible || overview.Items[visibleIndex].Purchasable || overview.Items[visibleIndex].Holding != nil {
		t.Fatal("displayed grant medal must be visible to a member without being purchasable or owned")
	}
	now = now.AddDate(0, 0, 7)
	renewed, err := service.Grant(ctx, actor, uuid.New(), recipient, medalID, reason)
	if err != nil || renewed.UserMedalID != receipt.UserMedalID || renewed.ExpiresAt == nil || !renewed.ExpiresAt.Equal(now.AddDate(0, 0, 7)) {
		t.Fatalf("renew expired holding = %+v, %v", renewed, err)
	}
	var inventory, grants, purchases, version int
	var grantedBy uuid.UUID
	if err := pool.QueryRow(ctx, `
SELECT definition.inventory, holding.version, holding.granted_by,
       (SELECT count(*) FROM economy.medal_grants WHERE medal_id = definition.id),
       (SELECT count(*) FROM economy.medal_purchases WHERE medal_id = definition.id)
FROM economy.medal_definitions definition
JOIN economy.user_medals holding ON holding.medal_id = definition.id
WHERE definition.id = $1 AND holding.user_id = $2`, medalID, recipient,
	).Scan(&inventory, &version, &grantedBy, &grants, &purchases); err != nil {
		t.Fatal(err)
	}
	if inventory != 1 || version != 2 || grantedBy != staff || grants != 2 || purchases != 0 {
		t.Fatalf("inventory %d, holding v%d by %s, grants %d, purchases %d", inventory, version, grantedBy, grants, purchases)
	}
}

type catalogTestRecorder struct{}

func (catalogTestRecorder) RecordDecision(context.Context, authz.Request, authz.Decision) error {
	return errors.New("unexpected authorization during catalog validation")
}
