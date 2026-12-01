package swarmprojection

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/peergo/peergo/services/core/internal/contracts/trackerevent"
	"github.com/peergo/peergo/services/core/internal/generated/swarmdb"
	"github.com/peergo/peergo/services/core/internal/modules/catalog"
	"github.com/peergo/peergo/services/core/internal/modules/trackercontrol"
)

const (
	firstPublicationSeedingTimeout = 48 * time.Hour
	publicationExpirationBatch     = 50
)

func recordPublicationObservation(ctx context.Context, tx pgx.Tx, observedAt, appliedAt time.Time, previous pgtype.Timestamptz, continuous bool) error {
	// Ever seeing a seeder or completion permanently exempts the release.
	if _, err := tx.Exec(ctx, `
DELETE FROM torrents.unseeded_publications AS pending
USING torrents.torrents AS torrent
LEFT JOIN catalog.torrent_swarm_stats AS swarm ON swarm.torrent_id = torrent.id
WHERE pending.torrent_id = torrent.id AND pending.expired_at IS NULL
  AND (torrent.state = 'deleted' OR (
      swarm.observed_at = $1 AND swarm.observed_at >= torrent.published_at
      AND (swarm.seeders > 0 OR swarm.completed > 0)
  ))`, observedAt); err != nil {
		return err
	}
	if observedAt.Before(appliedAt.Add(-catalog.SwarmFreshness)) || observedAt.After(appliedAt) {
		return nil
	}
	// Only consecutive, complete observations from the same Tracker epoch can
	// extend the window. Monitoring gaps and restorations restart the clock.
	_, err := tx.Exec(ctx, `
UPDATE torrents.unseeded_publications AS pending
SET zero_since = CASE
        WHEN $3 AND pending.last_observed_at = $2 AND torrent.state_changed_at <= pending.zero_since
        THEN pending.zero_since ELSE $1 END,
    last_observed_at = $1
FROM torrents.torrents AS torrent
JOIN catalog.torrent_swarm_stats AS swarm ON swarm.torrent_id = torrent.id
WHERE pending.torrent_id = torrent.id AND pending.expired_at IS NULL
  AND torrent.state = 'published' AND torrent.state_changed_at <= $1
  AND swarm.observed_at = $1 AND swarm.seeders = 0 AND swarm.completed = 0`, observedAt, previous, continuous)
	return err
}

// ExpireUnseededPublications soft-deletes a bounded batch and records the
// evidence window and Tracker removal in the same transaction.
func (repository *PostgresRepository) ExpireUnseededPublications(ctx context.Context) (int, error) {
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	state, err := swarmdb.New(tx).GetSwarmProjectionStateForUpdate(ctx)
	if err != nil {
		return 0, fmt.Errorf("lock current swarm evidence: %w", err)
	}
	now := canonicalSwarmTime(repository.now())
	observedAt := state.ObservedAt.Time
	if !state.ObservedAt.Valid || observedAt.After(now) || observedAt.Before(now.Add(-catalog.SwarmFreshness)) {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `
SELECT torrent.id, torrent.info_hash_v1, torrent.total_size_bytes
FROM torrents.unseeded_publications AS pending
JOIN torrents.torrents AS torrent ON torrent.id = pending.torrent_id
JOIN catalog.torrent_swarm_stats AS swarm ON swarm.torrent_id = torrent.id
WHERE pending.expired_at IS NULL AND pending.zero_since <= $1 AND pending.last_observed_at = $2
  AND torrent.state = 'published' AND torrent.state_changed_at <= pending.zero_since
  AND swarm.observed_at = $2 AND swarm.seeders = 0 AND swarm.completed = 0
  AND NOT EXISTS (
      SELECT 1 FROM economy.torrent_purchase_entitlements AS entitlement
      WHERE entitlement.torrent_id = torrent.id AND NOT EXISTS (
          SELECT 1 FROM economy.torrent_purchase_refunds AS refund WHERE refund.entitlement_id = entitlement.id
      )
  )
ORDER BY pending.zero_since, pending.torrent_id
LIMIT $3 FOR UPDATE OF torrent SKIP LOCKED`, observedAt.Add(-firstPublicationSeedingTimeout), observedAt, publicationExpirationBatch)
	if err != nil {
		return 0, fmt.Errorf("lock unseeded publication candidates: %w", err)
	}
	type candidate struct {
		id   int64
		hash []byte
		size int64
	}
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
		var item candidate
		err := row.Scan(&item.id, &item.hash, &item.size)
		return item, err
	})
	if err != nil {
		return 0, fmt.Errorf("read unseeded publication candidates: %w", err)
	}
	expired := 0
	outbox := trackercontrol.NewPostgresOutbox(tx)
	for _, item := range candidates {
		// A purchase may have committed between the candidate query's snapshot
		// and its torrent lock. Recheck while holding that same purchase lock.
		var version int64
		err := tx.QueryRow(ctx, `
UPDATE torrents.torrents AS torrent
SET state = 'deleted', version = version + 1, state_changed_at = $2, updated_at = $2
WHERE torrent.id = $1 AND torrent.state = 'published' AND torrent.updated_at <= $2
  AND NOT EXISTS (
      SELECT 1 FROM economy.torrent_purchase_entitlements AS entitlement
      WHERE entitlement.torrent_id = torrent.id AND NOT EXISTS (
          SELECT 1 FROM economy.torrent_purchase_refunds AS refund WHERE refund.entitlement_id = entitlement.id
      )
  )
  AND EXISTS (
      SELECT 1 FROM catalog.torrent_swarm_stats AS swarm
      WHERE swarm.torrent_id = torrent.id AND swarm.observed_at = $3 AND swarm.seeders = 0 AND swarm.completed = 0
  )
RETURNING version`, item.id, now, observedAt).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("expire unseeded publication: %w", err)
		}
		if len(item.hash) != 20 {
			return 0, ErrInvariant
		}
		var infoHash [20]byte
		copy(infoHash[:], item.hash)
		event, err := trackerevent.NewTorrentEligibilityChanged(trackerevent.TorrentEligibilityInput{
			EventID: uuid.New(), OccurredAt: now, TorrentID: item.id, InfoHashV1: infoHash,
			TotalSizeBytes: item.size, Enabled: false, TorrentVersion: version,
		})
		if err != nil {
			return 0, err
		}
		if err := outbox.Append(ctx, event); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE torrents.unseeded_publications SET expired_at = $2 WHERE torrent_id = $1`, item.id, now); err != nil {
			return 0, fmt.Errorf("record automatic torrent expiration: %w", err)
		}
		expired++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit unseeded publication expiration: %w", err)
	}
	return expired, nil
}
