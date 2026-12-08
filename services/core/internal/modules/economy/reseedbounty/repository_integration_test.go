package reseedbounty

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/peergo/peergo/services/core/internal/modules/economy"
)

func TestReseedBountyLifecycle(t *testing.T) {
	dsn := os.Getenv("PEERGO_TEST_RESEED_BOUNTY_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a fresh, migrated disposable Core database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo, err := NewRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	actor, uploader, first, winner, sameIP, invitee := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []uuid.UUID{actor, uploader, first, winner, sameIP, invitee} {
		exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status,email_verified_at,
created_at,updated_at,password_changed_at) VALUES ($1,$2,$3,$3,'active',$4,$4,$4,$4)`, user, uuid.New(), "bounty-"+user.String()[:8], now)
	}
	for _, user := range []uuid.UUID{actor, sameIP} {
		exec(`INSERT INTO identity.user_network_observations
(user_id,ip_address,first_seen_at,last_seen_at,web_login_seen_count,updated_at)
VALUES ($1,'192.0.2.4',$2,$2,1,$2)`, user, now)
	}
	invitation := uuid.New()
	digest := sha256.Sum256(invitation[:])
	exec(`INSERT INTO identity.registration_invitations (id,token_sha256,expires_at,created_at)
VALUES ($1,$2,$3::timestamptz+interval '1 day',$3)`, invitation, digest[:], now)
	exec(`INSERT INTO identity.invitation_relationships (invitee_user_id,inviter_user_id,invitation_id,source_kind,
source_reference,established_at,recorded_at) VALUES ($1,$2,$3,'registration',$4,$5,$5)`,
		invitee, actor, invitation, "bounty:"+invitation.String(), now)
	cat := "bounty-" + uuid.NewString()[:8]
	exec(`INSERT INTO catalog.categories (id,name,display_order,enabled,created_at,updated_at) VALUES ($1,$1,1000000,true,$2,$2)`, cat, now)
	torrent := func(at time.Time) int64 {
		t.Helper()
		object := uuid.New()
		digest := sha256.Sum256(object[:])
		exec(`INSERT INTO torrents.torrent_objects (id,content_sha256,byte_length,parser_version,
validation_profile,compatibility_flags,info_offset,info_length,created_at)
VALUES ($1,$2,256,'integration-v1','strict_upload',ARRAY[]::text[],0,128,$3)`, object, digest[:], at)
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO torrents.torrents (uploader_id,category_id,object_id,info_hash_v1,
content_name,title,subtitle,total_size_bytes,payload_size_bytes,file_count,padding_file_count,piece_length_bytes,piece_count,
state,version,submitted_at,published_at,state_changed_at,updated_at)
VALUES ($1,$2,$3,$4,'integration.bin','Integration fixture','',4096,4096,1,0,16384,1,'published',2,$5,$5,$5,$5)
RETURNING id`, uploader, cat, object, digest[:20], at).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO catalog.torrents (id,category_id,name,subtitle,size_bytes,promotion,published_at,created_at)
VALUES ($1,$2,'Integration fixture','',4096,'none',$3,$3)`, id, cat, at)
		exec(`INSERT INTO catalog.torrent_swarm_stats (torrent_id,seeders,leechers,completed,observed_at)
VALUES ($1,0,0,2,$2)`, id, at)
		return id
	}
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	balance := func(user uuid.UUID, want int64) {
		t.Helper()
		var got int64
		require(pool.QueryRow(ctx, `SELECT balance FROM economy.magic_accounts WHERE id=$1`, user).Scan(&got))
		if got != want {
			t.Fatalf("account %s balance = %d, want %d", user, got, want)
		}
	}
	settle := func(at time.Time) {
		t.Helper()
		changed, err := repo.SettleNext(ctx, at)
		require(err)
		if !changed {
			t.Fatalf("wanted a settlement step at %s", at)
		}
	}
	recordHour := func(hour time.Time, seeder uuid.UUID, torrentID int64) {
		t.Helper()
		hash := make([]byte, 32)
		exec(`INSERT INTO economy.seeding_reward_evidence_windows (window_start,window_end,built_at,window_evidence_sha256,
projection_sha256,snapshot_id,snapshot_sequence,snapshot_observed_at,item_count,chunk_count,created_at)
VALUES ($1,$2,$2,$3,$3,$4,1,$1,1,1,$2)`, hour, hour.Add(time.Hour), hash, uuid.New())
		exec(`INSERT INTO economy.seeding_reward_evidence_items VALUES ($1,$2,$3,3600,0,1,0,$4)`, hour, seeder, torrentID, hash)
		exec(`UPDATE economy.seeding_reward_evidence_windows SET received_chunk_count=1,status='complete',completed_at=window_end
WHERE window_start=$1`, hour)
	}
	policy, err := repo.Policy(ctx)
	require(err)
	policy.Enabled, policy.SeedingHours, policy.ContinuationDays = true, 2, 1
	policy.RescueEnabled = true
	require(repo.SavePolicy(ctx, policy, actor, uuid.New(), now))
	require(repo.SavePolicy(ctx, policy, actor, uuid.New(), now))
	balance(poolAccount, 30_000)
	tx, err := pool.Begin(ctx)
	require(err)
	defer tx.Rollback(ctx)
	_, err = repo.transfer(ctx, tx, uuid.New(), "fixture", economy.TransactionReseedBountyFund, now,
		economy.PostingInput{AccountID: economy.ReseedMintAccountID(), Amount: -2_000},
		economy.PostingInput{AccountID: actor, Amount: 2_000})
	require(err)
	require(tx.Commit(ctx))

	expiring := Publish{ID: uuid.New(), UserID: actor, DecisionID: uuid.New(), TorrentID: torrent(now), Amount: 750}
	require(repo.Publish(ctx, expiring, now))
	require(repo.Publish(ctx, expiring, now))
	balance(actor, 1_250)
	balance(escrowAccount, 750)
	if err := repo.Accept(ctx, expiring.ID, sameIP, uuid.New(), now); !errors.Is(err, ErrRelated) {
		t.Fatalf("same address got %v, want ErrRelated", err)
	}
	if err := repo.Accept(ctx, expiring.ID, invitee, uuid.New(), now); !errors.Is(err, ErrRelated) {
		t.Fatalf("invited account got %v, want ErrRelated", err)
	}
	rescueID := torrent(now)
	require(repo.ClaimRescue(ctx, rescueID, winner, uuid.New(), now))
	require(repo.ClaimRescue(ctx, rescueID, winner, uuid.New(), now))
	if err := repo.ClaimRescue(ctx, rescueID, first, uuid.New(), now); !errors.Is(err, ErrRescueClaimed) {
		t.Fatalf("already assigned rescue got %v, want ErrRescueClaimed", err)
	}
	now = now.AddDate(0, 0, 7)
	settle(now)
	balance(actor, 2_000)
	balance(escrowAccount, 0)

	official := Publish{ID: uuid.New(), UserID: actor, DecisionID: uuid.New(), TorrentID: torrent(now), Amount: 1000, Official: true}
	require(repo.Publish(ctx, official, now))
	balance(poolAccount, 29_000)
	if err := repo.Accept(ctx, official.ID, uploader, uuid.New(), now); !errors.Is(err, ErrUploader) {
		t.Fatalf("official uploader got %v, want ErrUploader", err)
	}
	require(repo.Accept(ctx, official.ID, first, uuid.New(), now))
	require(repo.Accept(ctx, official.ID, winner, uuid.New(), now.Add(time.Minute)))
	policy.FeePercent, policy.SeedingHours, policy.ContinuationDays = 20, 48, 2
	require(repo.SavePolicy(ctx, policy, actor, uuid.New(), now.Add(time.Minute)))
	exec(`UPDATE economy.seeding_reward_evidence_packing_control SET enabled=true`)
	for i := 0; i <= 26; i++ {
		hour := now.Add(time.Duration(i) * time.Hour)
		seeder := winner
		if i == 0 {
			seeder = first
		}
		recordHour(hour, seeder, official.TorrentID)
		if i == 1 {
			var packed int64
			require(pool.QueryRow(ctx, `SELECT economy.seeding_reward_evidence_pack_batch(128)`).Scan(&packed))
			if packed != 1 {
				t.Fatalf("packed evidence rows = %d, want 1", packed)
			}
			require(pool.QueryRow(ctx, `SELECT economy.seeding_reward_evidence_pack_batch(128)`).Scan(&packed))
			if packed != 1 {
				t.Fatalf("packed winning evidence rows = %d, want 1", packed)
			}
		}
		settle(hour.Add(time.Hour))
		if i == 2 {
			offers, err := repo.List(ctx, winner, nil)
			require(err)
			if len(offers) != 1 || offers[0].State != "open" || offers[0].MyHours != 2 {
				t.Fatalf("offer must remain open through the continuation: %+v", offers)
			}
		}
	}
	balance(winner, 920)
	balance(poolAccount, 29_080)
	balance(escrowAccount, 0)
	items, err := repo.List(ctx, winner, nil)
	require(err)
	if len(items) != 1 || items[0].State != "paid" || items[0].SeedingHours != 2 ||
		items[0].ContinuationDays != 1 || items[0].Payout != 920 {
		t.Fatalf("winner claim list = %+v", items)
	}
	items, err = repo.List(ctx, first, nil)
	require(err)
	if len(items) != 1 || items[0].MyClaim != "failed" {
		t.Fatalf("interrupted claim list = %+v", items)
	}
	monthEnd := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	midMonth := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
	firstTier := torrent(midMonth)
	require(repo.ClaimRescue(ctx, firstTier, uploader, uuid.New(), midMonth))
	recordHour(midMonth, uploader, firstTier)
	recordHour(midMonth.Add(time.Hour), uploader, firstTier)
	recordHour(monthEnd.Add(-2*time.Hour), winner, rescueID)
	recordHour(monthEnd.Add(-time.Hour), winner, rescueID)
	settle(monthEnd)
	settle(monthEnd)
	balance(winner, 10_920)
	balance(uploader, 4_000)
	rescues, err := repo.ListRescues(ctx, winner, nil, monthEnd)
	require(err)
	if len(rescues) != 1 || rescues[0].Reward != 10_000 || rescues[0].SettledAt == nil {
		t.Fatalf("highest rescue tier = %+v", rescues)
	}
	exec(`UPDATE catalog.torrent_swarm_stats SET seeders=1,observed_at=$2 WHERE torrent_id=$1`, rescueID, monthEnd)
	if err := repo.ClaimRescue(ctx, rescueID, first, uuid.New(), monthEnd); !errors.Is(err, ErrRescueIneligible) {
		t.Fatalf("different user renewing a one-seeder rescue got %v, want ErrRescueIneligible", err)
	}
	require(repo.ClaimRescue(ctx, rescueID, winner, uuid.New(), monthEnd))

	now = now.AddDate(0, 0, 30).Add(time.Hour)
	exec(`UPDATE catalog.torrent_swarm_stats SET seeders=1,observed_at=$2 WHERE torrent_id=$1`, official.TorrentID, now)
	settle(now)
	stats, err := repo.Administration(ctx)
	require(err)
	if stats.Completed != 1 || stats.Evaluated != 2 || stats.Surviving != 1 || stats.SurvivalEvaluated != 1 {
		t.Fatalf("trial figures = %+v", stats)
	}

	self := Publish{ID: uuid.New(), UserID: actor, DecisionID: uuid.New(), TorrentID: torrent(now), Amount: 500}
	require(repo.Publish(ctx, self, now))
	if err := repo.Accept(ctx, self.ID, actor, uuid.New(), now); !errors.Is(err, ErrSelfClaim) {
		t.Fatalf("publisher claiming own bounty got %v, want ErrSelfClaim", err)
	}
	items, err = repo.List(ctx, actor, []int64{self.TorrentID})
	require(err)
	if len(items) != 1 || items[0].SelfClaim || items[0].SeedingHours != 48 || items[0].ContinuationDays != 2 || items[0].Payout != 400 {
		t.Fatalf("edited policy snapshot = %+v", items)
	}
}
