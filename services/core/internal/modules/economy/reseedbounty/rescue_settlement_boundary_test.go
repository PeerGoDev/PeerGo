package reseedbounty

import (
	"context"
	"crypto/sha256"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// rescueSettlementFixture sets up one 0-seed rescue claimed at a non-hour
// boundary, which is where completeness checks used to compare an integer
// window count against a fractional 575.5-hour span.
type rescueSettlementFixture struct {
	t         *testing.T
	ctx       context.Context
	pool      *pgxpool.Pool
	repo      *Repository
	winner    uuid.UUID
	torrentID int64
	claimedAt time.Time
	startsAt  time.Time
	monthEnd  time.Time
}

func newRescueSettlementFixture(t *testing.T, claimedAt time.Time) *rescueSettlementFixture {
	t.Helper()
	dsn := os.Getenv("PEERGO_TEST_RESEED_BOUNTY_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a fresh, migrated disposable Core database")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	repo, err := NewRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Keep this fixture isolated: SettleNext processes the earliest month_end
	// first, so any rescue left over from another test would absorb the step.
	exec(`UPDATE economy.zero_seed_rescues SET settled_at=$1, reward=0
WHERE settled_at IS NULL AND cancelled_at IS NULL`, claimedAt)
	actor, winner := uuid.New(), uuid.New()
	for _, user := range []uuid.UUID{actor, winner} {
		exec(`INSERT INTO identity.users (id,credential_ref,username,display_name,status,email_verified_at,
created_at,updated_at,password_changed_at) VALUES ($1,$2,$3,$3,'active',$4,$4,$4,$4)`,
			user, uuid.New(), "rescue-"+user.String()[:8], claimedAt)
	}
	policy, err := repo.Policy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.Enabled, policy.RescueEnabled = true, true
	policy.RescueWindowDays, policy.RescueIdleGraceHours = 24, 72
	policy.RescueFirstHours, policy.RescueTopHours = 280, 480
	policy.RescueFirstMagic, policy.RescueTopMagic = 2_000, 5_000
	if err := repo.SavePolicy(ctx, policy, actor, uuid.New(), claimedAt); err != nil {
		t.Fatal(err)
	}
	category := "rescue-" + uuid.NewString()[:8]
	exec(`INSERT INTO catalog.categories (id,name,display_order,enabled,created_at,updated_at)
VALUES ($1,$1,1000000,true,$2,$2)`, category, claimedAt)
	object := uuid.New()
	digest := sha256.Sum256(object[:])
	exec(`INSERT INTO torrents.torrent_objects (id,content_sha256,byte_length,parser_version,
validation_profile,compatibility_flags,info_offset,info_length,created_at)
VALUES ($1,$2,256,'integration-v1','strict_upload',ARRAY[]::text[],0,128,$3)`, object, digest[:], claimedAt)
	var torrentID int64
	if err := pool.QueryRow(ctx, `
INSERT INTO torrents.torrents (uploader_id,category_id,object_id,info_hash_v1,content_name,title,subtitle,
total_size_bytes,payload_size_bytes,file_count,padding_file_count,piece_length_bytes,piece_count,
state,version,submitted_at,published_at,state_changed_at,updated_at)
VALUES ($1,$2,$3,$4,'rescue.bin','Rescue fixture','',4096,4096,1,0,16384,1,'published',3,$5,$5,$5,$5)
RETURNING id`, actor, category, object, digest[:20], claimedAt).Scan(&torrentID); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO catalog.torrents (id,category_id,name,subtitle,size_bytes,promotion,published_at,created_at)
VALUES ($1,$2,'Rescue fixture','',4096,'none',$3,$3)`, torrentID, category, claimedAt)
	exec(`INSERT INTO catalog.torrent_swarm_stats (torrent_id,seeders,leechers,completed,observed_at)
VALUES ($1,0,0,2,$2)`, torrentID, claimedAt)
	startsAt := claimedAt.Truncate(time.Hour).Add(time.Hour)
	if err := repo.ClaimRescue(ctx, torrentID, winner, uuid.New(), claimedAt); err != nil {
		t.Fatalf("claim rescue: %v", err)
	}
	return &rescueSettlementFixture{
		t: t, ctx: ctx, pool: pool, repo: repo, winner: winner, torrentID: torrentID,
		claimedAt: claimedAt, startsAt: startsAt, monthEnd: claimedAt.AddDate(0, 0, policy.RescueWindowDays),
	}
}

// fillWindows creates every hourly window in [from, to] as complete. Missing
// windows are indistinguishable from not-yet-arrived evidence to the settler.
func (f *rescueSettlementFixture) fillWindows(from, to time.Time) {
	f.t.Helper()
	digest := make([]byte, 32)
	if _, err := f.pool.Exec(f.ctx, `
INSERT INTO economy.seeding_reward_evidence_windows (window_start,window_end,built_at,window_evidence_sha256,
projection_sha256,snapshot_id,snapshot_sequence,snapshot_observed_at,item_count,chunk_count,created_at)
SELECT g,g+interval '1 hour',g+interval '1 hour',$3,$3,$4,1,g,1,1,g+interval '1 hour'
FROM generate_series($1::timestamptz,$2::timestamptz,interval '1 hour') g
WHERE NOT EXISTS (SELECT 1 FROM economy.seeding_reward_evidence_windows w WHERE w.window_start=g)`,
		from, to, digest, uuid.New()); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `
UPDATE economy.seeding_reward_evidence_windows SET received_chunk_count=1,status='complete',completed_at=window_end
WHERE window_start>=$1 AND window_start<=$2`, from, to); err != nil {
		f.t.Fatal(err)
	}
}

// seedWindows records one full seeding hour on the first count windows that
// have no item yet; all other windows stay complete with zero active seconds.
func (f *rescueSettlementFixture) seedWindows(from, to time.Time, count int) {
	f.t.Helper()
	digest := make([]byte, 32)
	if _, err := f.pool.Exec(f.ctx, `
INSERT INTO economy.seeding_reward_evidence_items
SELECT g,$4,$5,3600,0,1,0,$6
FROM (
    SELECT g FROM generate_series($1::timestamptz,$2::timestamptz,interval '1 hour') g
    ORDER BY g LIMIT $3::int
) s
WHERE NOT EXISTS (SELECT 1 FROM economy.seeding_reward_evidence_items i
                  WHERE i.window_start=s.g AND i.user_id=$4 AND i.torrent_id=$5)`,
		from, to, count, f.winner, f.torrentID, digest); err != nil {
		f.t.Fatal(err)
	}
}

func (f *rescueSettlementFixture) status() (settled, cancelled bool, reward int64) {
	f.t.Helper()
	var settledAt, cancelledAt *time.Time
	if err := f.pool.QueryRow(f.ctx, `
SELECT settled_at,cancelled_at,reward FROM economy.zero_seed_rescues WHERE torrent_id=$1`, f.torrentID,
	).Scan(&settledAt, &cancelledAt, &reward); err != nil {
		f.t.Fatal(err)
	}
	return settledAt != nil, cancelledAt != nil, reward
}

func (f *rescueSettlementFixture) settle(at time.Time) {
	f.t.Helper()
	if _, err := f.repo.SettleNext(f.ctx, at); err != nil {
		f.t.Fatal(err)
	}
}

// TestRescueSettlesWhenEvidenceCompleteAfterPartialHour covers a 12:30 claim:
// starts_at is 13:00 and month_end is 24 days later at 12:30, a 575.5-hour
// span. A complete but below-threshold evidence set must still settle at 0.
func TestRescueSettlesWhenEvidenceCompleteAfterPartialHour(t *testing.T) {
	f := newRescueSettlementFixture(t, time.Date(2026, 10, 5, 12, 30, 0, 0, time.UTC))
	lastHour := f.monthEnd.Truncate(time.Hour)
	f.fillWindows(f.startsAt, lastHour)
	// One active hour keeps the idle guard from cancelling; it is far below the
	// 280-hour first tier, so the settlement reward must be zero.
	f.seedWindows(f.startsAt, lastHour, 1)
	f.settle(f.monthEnd)
	settled, cancelled, reward := f.status()
	if !settled || cancelled || reward != 0 {
		t.Fatalf("partial-hour below-threshold settlement = settled %v cancelled %v reward %d, want true/false/0",
			settled, cancelled, reward)
	}
}

// TestRescueWaitsForWindowsThatMayReachTopTier covers the opposite case: the
// first tier is already met but most windows have not arrived yet. The settler
// must wait, and after the remaining windows arrive it must pay the top tier
// exactly once.
func TestRescueWaitsForWindowsThatMayReachTopTier(t *testing.T) {
	// A different year keeps this fixture's hourly windows from overlapping the
	// other rescues in the same disposable database.
	f := newRescueSettlementFixture(t, time.Date(2027, 10, 6, 12, 30, 0, 0, time.UTC))
	firstTierEnd := f.startsAt.Add(280*time.Hour - time.Hour)
	f.fillWindows(f.startsAt, firstTierEnd)
	f.seedWindows(f.startsAt, firstTierEnd, 280)
	for i := 0; i < 3; i++ {
		f.settle(f.monthEnd.Add(time.Duration(i) * time.Hour))
		if settled, cancelled, _ := f.status(); settled || cancelled {
			t.Fatalf("settled at first tier while %d windows are still missing", 576-280)
		}
	}
	// The late windows arrive; 200 of them carry seeding time, taking the total
	// to 480 hours (the top tier).
	lastHour := f.monthEnd.Truncate(time.Hour)
	f.fillWindows(firstTierEnd.Add(time.Hour), lastHour)
	f.seedWindows(firstTierEnd.Add(time.Hour), lastHour, 200)
	f.settle(f.monthEnd.Add(3 * time.Hour))
	settled, cancelled, reward := f.status()
	if !settled || cancelled || reward != 5_000 {
		t.Fatalf("late top-tier settlement = settled %v cancelled %v reward %d, want true/false/5000",
			settled, cancelled, reward)
	}
	// A second pass must not pay again.
	f.settle(f.monthEnd.Add(4 * time.Hour))
	if _, _, paid := f.status(); paid != 5_000 {
		t.Fatalf("reward after replay = %d, want 5000", paid)
	}
}

func TestLegacyRescueKeepsItsWindowDespiteIdleGrace(t *testing.T) {
	f := newRescueSettlementFixture(t, time.Date(2028, 10, 6, 12, 30, 0, 0, time.UTC))
	monthEnd := rescueMonth(f.claimedAt).AddDate(0, 1, 0)
	if _, err := f.pool.Exec(f.ctx, `
UPDATE economy.zero_seed_rescues
SET rule_version=1, month_end=$2, minimum_hours=168
WHERE torrent_id=$1`, f.torrentID, monthEnd); err != nil {
		t.Fatal(err)
	}
	graceEnd := f.startsAt.Add(72 * time.Hour)
	f.fillWindows(f.startsAt, graceEnd.Add(-time.Hour))
	f.settle(graceEnd)
	if settled, cancelled, _ := f.status(); settled || cancelled {
		t.Fatalf("legacy rescue was closed during the new idle grace period")
	}

	lastSeededHour := graceEnd.Add(167 * time.Hour)
	f.fillWindows(graceEnd, lastSeededHour)
	f.seedWindows(graceEnd, lastSeededHour, 168)
	f.settle(monthEnd)
	if settled, cancelled, reward := f.status(); !settled || cancelled || reward != 5_000 {
		t.Fatalf("legacy rescue = settled %v cancelled %v reward %d, want true/false/5000",
			settled, cancelled, reward)
	}
}
