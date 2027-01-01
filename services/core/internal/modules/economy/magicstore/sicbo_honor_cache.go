package magicstore

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// sicboHonorCacheEntry is the full-site cumulative honor snapshot computed for
// one settled-day generation. Because the honor tiles only count settled days
// and completed months, they are constant throughout a local calendar day:
// the set of settled days is every day before today, and the set of completed
// months is every month before the current one. At local midnight a new day
// begins, yesterday's daily titles are settled, and the generation key changes
// so the snapshot automatically invalidates and is recomputed once.
type sicboHonorCacheEntry struct {
	key    string
	byUser map[string]SicboHonor
}

type sicboHonorCache struct {
	mu    sync.Mutex
	entry *sicboHonorCacheEntry
}

// read returns myUsername's honor tiles from a full-site
// snapshot keyed by (timezone, local date). compute runs at most once per day
// under the lock, so concurrent page loads never stampede the DB with the full
// history aggregation, and every user on the site shares that single result.
func (cache *sicboHonorCache) read(
	ctx context.Context, tx pgx.Tx, myUsername string,
	now time.Time, location *time.Location, timezone string,
	compute func(context.Context, pgx.Tx, time.Time, *time.Location, string) (map[string]SicboHonor, error),
) (SicboHonor, error) {
	if timezone == "" {
		timezone = "Asia/Shanghai"
	}
	if location == nil {
		location = time.UTC
	}
	day := now.In(location).Format("2006-01-02")
	key := timezone + "|" + day

	cache.mu.Lock()
	defer cache.mu.Unlock()
	if e := cache.entry; e != nil && e.key == key && e.byUser != nil {
		return e.byUser[myUsername], nil
	}

	byUser, err := compute(ctx, tx, now, location, timezone)
	if err != nil {
		return SicboHonor{}, err
	}
	cache.entry = &sicboHonorCacheEntry{key: key, byUser: byUser}
	return byUser[myUsername], nil
}
