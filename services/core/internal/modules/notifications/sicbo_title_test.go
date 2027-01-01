package notifications

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSicboNotificationProjection(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	payload := &SicboTitleNotification{TitleKind: "monthly_god", Period: "2026-11",
		MedalID: 7, MedalName: "每月财神爷", NetPnL: 500, MagicBonusBPS: 50, ExpiresAt: now.AddDate(0, 1, 0)}
	item := Notification{ID: uuid.New(), CreatedAt: now, Kind: KindSicboTitle, SicboTitle: payload}
	if !validNotification(item) {
		t.Fatal("valid monthly title rejected")
	}
	payload.TitleKind = "daily_god"
	for _, invalid := range []string{"2026-11", "2026-11-31", "not-a-date"} {
		payload.Period = invalid
		if validNotification(item) {
			t.Fatalf("accepted invalid daily period %q", invalid)
		}
	}
	payload.Period = "2026-11-30"
	item.MemberGift = &MemberGiftNotification{}
	if validNotification(item) {
		t.Fatal("accepted two payloads")
	}
}

func TestPostgresSicboInbox(t *testing.T) {
	url := os.Getenv("PEERGO_TEST_CORE_DATABASE_URL")
	if url == "" {
		t.Skip("PEERGO_TEST_CORE_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo, err := NewPostgresRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	user := uuid.New()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := pool.Exec(ctx, `
INSERT INTO identity.users (id, credential_ref, username, display_name, status)
VALUES ($1, $2, $3, 'Inbox fixture', 'active')`, user, uuid.New(), "inbox-"+user.String()[:8]); err != nil {
		t.Fatal(err)
	}
	var medalID int64
	if err := pool.QueryRow(ctx, `
INSERT INTO economy.medal_definitions (
    name, acquisition_method, price, duration_days, display_on_page, priority,
    upload_bonus_bps, download_discount_bps, magic_bonus_bps, invite_bonus,
    is_workgroup, pool_eligible, periodic_reward_magic, created_at, updated_at
) VALUES ('每日散财童子', 'grant', 0, 0, false, 1, 0, 0, 200, 0, false, false, 0, $1, $1)
RETURNING id`, now).Scan(&medalID); err != nil {
		t.Fatal(err)
	}
	for _, period := range []string{"2026-12-01", "2026-12-02", "2026-12-02"} {
		if _, err := pool.Exec(ctx, `
INSERT INTO community.sicbo_title_notifications
    (recipient_user_id, title_kind, period, medal_id, net_pnl, magic_bonus_bps, expires_at, created_at)
VALUES ($1, 'daily_charity', $2, $3, -500, 200, $4, $5)
ON CONFLICT DO NOTHING`, user, period, medalID, now.Add(time.Hour), now); err != nil {
			t.Fatal(err)
		}
	}
	page, err := repo.List(ctx, user, ListQuery{Limit: 10})
	if err != nil || page.UnreadCount != 2 || len(page.Items) != 2 {
		t.Fatalf("inbox = %+v, %v", page, err)
	}
	item := page.Items[0]
	if !validNotification(item) || item.SicboTitle == nil || item.SicboTitle.NetPnL != -500 || item.SicboTitle.MedalName != "每日散财童子" {
		t.Fatalf("notification = %+v", item)
	}
	if _, err := repo.MarkRead(ctx, uuid.New(), item.ID, now); err == nil {
		t.Fatal("another user marked the notification read")
	}
	if receipt, err := repo.MarkRead(ctx, user, item.ID, now); err != nil || receipt.AlreadyRead {
		t.Fatalf("mark read = %+v, %v", receipt, err)
	}
	if receipt, err := repo.MarkAllRead(ctx, user, now); err != nil || receipt.UpdatedCount != 1 {
		t.Fatalf("mark all = %+v, %v", receipt, err)
	}
	if receipt, err := repo.ArchiveAll(ctx, user, now); err != nil || receipt.UpdatedCount != 2 {
		t.Fatalf("archive = %+v, %v", receipt, err)
	}
	if page, err := repo.List(ctx, user, ListQuery{Limit: 10}); err != nil || page.Total != 0 {
		t.Fatalf("archived inbox = %+v, %v", page, err)
	}
}
