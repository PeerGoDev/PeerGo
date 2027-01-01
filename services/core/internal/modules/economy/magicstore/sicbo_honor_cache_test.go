package magicstore

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func shanghaiLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load Asia/Shanghai: %v", err)
	}
	return loc
}

// TestSicboHonorCacheSameDayOnce verifies the full-history compute runs at most
// once per local day, and that all users share that single snapshot.
func TestSicboHonorCacheSameDayOnce(t *testing.T) {
	cachedCumulativeHonor := (&sicboHonorCache{}).read
	loc := shanghaiLocation(t)
	now := time.Date(2026, 12, 26, 9, 40, 0, 0, loc)
	var calls int32
	compute := func(_ context.Context, _ pgx.Tx, _ time.Time, _ *time.Location, _ string) (map[string]SicboHonor, error) {
		atomic.AddInt32(&calls, 1)
		return map[string]SicboHonor{
			"alice": {GodMonth: 2, KingMonth: 7, BigCharityMonth: 0, CharityMonth: 1},
			"bob":   {GodMonth: 0, KingMonth: 1, BigCharityMonth: 3, CharityMonth: 9},
		}, nil
	}
	for i := 0; i < 50; i++ {
		got, err := cachedCumulativeHonor(context.Background(), nil, "alice", now, loc, "Asia/Shanghai", compute)
		if err != nil {
			t.Fatal(err)
		}
		if got.GodMonth != 2 || got.KingMonth != 7 {
			t.Fatalf("alice honor mismatch: %+v", got)
		}
	}
	got, err := cachedCumulativeHonor(context.Background(), nil, "bob", now, loc, "Asia/Shanghai", compute)
	if err != nil {
		t.Fatal(err)
	}
	if got.BigCharityMonth != 3 || got.CharityMonth != 9 {
		t.Fatalf("bob honor mismatch: %+v", got)
	}
	if calls != 1 {
		t.Fatalf("compute called %d times for one day, want 1", calls)
	}
}

// TestSicboHonorCacheMidnightInvalidate verifies that at local midnight the
// generation key changes and the snapshot is recomputed (so yesterday's newly
// settled daily titles are picked up).
func TestSicboHonorCacheMidnightInvalidate(t *testing.T) {
	cachedCumulativeHonor := (&sicboHonorCache{}).read
	loc := shanghaiLocation(t)
	before := time.Date(2026, 12, 25, 23, 59, 59, 0, loc)
	after := time.Date(2026, 12, 26, 0, 0, 0, 0, loc)
	var calls int32
	compute := func(_ context.Context, _ pgx.Tx, _ time.Time, _ *time.Location, _ string) (map[string]SicboHonor, error) {
		n := atomic.AddInt32(&calls, 1)
		return map[string]SicboHonor{"alice": {KingMonth: int64(n)}}, nil
	}
	got, _ := cachedCumulativeHonor(context.Background(), nil, "alice", before, loc, "Asia/Shanghai", compute)
	if got.KingMonth != 1 {
		t.Fatalf("before midnight: got %+v", got)
	}
	got, _ = cachedCumulativeHonor(context.Background(), nil, "alice", before, loc, "Asia/Shanghai", compute)
	if got.KingMonth != 1 {
		t.Fatalf("same day should hit cache: got %+v", got)
	}
	got, _ = cachedCumulativeHonor(context.Background(), nil, "alice", after, loc, "Asia/Shanghai", compute)
	if got.KingMonth != 2 {
		t.Fatalf("after midnight should recompute: got %+v", got)
	}
	if calls != 2 {
		t.Fatalf("compute called %d times, want 2", calls)
	}
}

// TestSicboHonorCacheConcurrentNoStampede verifies concurrent page loads on a
// cold cache trigger exactly one compute (no DB stampede).
func TestSicboHonorCacheConcurrentNoStampede(t *testing.T) {
	cachedCumulativeHonor := (&sicboHonorCache{}).read
	loc := shanghaiLocation(t)
	now := time.Date(2026, 12, 26, 9, 40, 0, 0, loc)
	var calls int32
	compute := func(_ context.Context, _ pgx.Tx, _ time.Time, _ *time.Location, _ string) (map[string]SicboHonor, error) {
		time.Sleep(10 * time.Millisecond)
		atomic.AddInt32(&calls, 1)
		return map[string]SicboHonor{"alice": {KingMonth: 4}}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := cachedCumulativeHonor(context.Background(), nil, "alice", now, loc, "Asia/Shanghai", compute)
			if err != nil || got.KingMonth != 4 {
				t.Errorf("unexpected result: %+v %v", got, err)
			}
		}()
	}
	wg.Wait()
	if calls != 1 {
		t.Fatalf("compute called %d times under concurrency, want 1", calls)
	}
}
