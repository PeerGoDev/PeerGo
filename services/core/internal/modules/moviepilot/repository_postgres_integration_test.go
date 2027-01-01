package moviepilot

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/peergo/peergo/services/core/internal/modules/torrents"
)

// Use an empty disposable database. All schemas and fixtures are rolled back.
func TestPostgresMatchTorrentHashes(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PEERGO_TEST_MOVIEPILOT_DATABASE_URL"))
	if dsn == "" {
		t.Skip("PEERGO_TEST_MOVIEPILOT_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
CREATE SCHEMA torrents;
CREATE SCHEMA catalog;
CREATE SCHEMA economy;
CREATE TABLE torrents.torrents (
    id bigint PRIMARY KEY, info_hash_v1 bytea UNIQUE NOT NULL,
    uploader_id uuid NOT NULL, state text NOT NULL, purchase_price bigint NOT NULL
);
CREATE TABLE catalog.torrents (id bigint PRIMARY KEY);
CREATE TABLE economy.torrent_purchase_entitlements (
    id uuid PRIMARY KEY, torrent_id bigint NOT NULL, user_id uuid NOT NULL
);
CREATE TABLE economy.torrent_purchase_refunds (
    id uuid PRIMARY KEY, entitlement_id uuid UNIQUE NOT NULL
);`)

	viewer, seller, other := uuid.New(), uuid.New(), uuid.New()
	hash := func(id byte) torrents.InfoHashV1 { return torrents.InfoHashV1{19: id} }
	add := func(id byte, uploader uuid.UUID, state string, price int64) {
		t.Helper()
		h := hash(id)
		exec(`INSERT INTO torrents.torrents VALUES ($1, $2, $3, $4, $5)`, int64(id), h[:], uploader, state, price)
	}
	add(1, seller, "published", 0)
	add(2, viewer, "published", 100)
	add(3, seller, "published", 100) // Purchased again after a refund.
	add(4, seller, "published", 100) // Refunded.
	add(5, seller, "published", 100) // Only another user purchased.
	add(6, seller, "pending_review", 0)
	add(7, seller, "disabled", 0)
	add(8, seller, "published", 0)    // Missing catalog projection.
	add(9, seller, "published", 0)    // Not requested.
	add(10, seller, "published", 100) // No purchases.
	add(11, seller, "deleted", 0)
	exec(`INSERT INTO catalog.torrents SELECT id FROM torrents.torrents WHERE id <> 8`)
	previous, refunded := uuid.New(), uuid.New()
	exec(`INSERT INTO economy.torrent_purchase_entitlements VALUES
    ($1, 3, $2), ($3, 3, $2), ($4, 4, $2), ($5, 5, $6)`, previous, viewer, uuid.New(), refunded, uuid.New(), other)
	exec(`INSERT INTO economy.torrent_purchase_refunds VALUES ($1, $2), ($3, $4)`, uuid.New(), previous, uuid.New(), refunded)

	repository := &PostgresRepository{pool: tx}
	misses := []torrents.InfoHashV1{hash(4), hash(5), hash(6), hash(7), hash(8), hash(10), hash(11), hash(12)}
	request := append([]torrents.InfoHashV1{hash(3), hash(1)}, misses...)
	request = append(request, hash(2))
	got, err := repository.MatchTorrentHashes(ctx, viewer, request)
	if err != nil {
		t.Fatal(err)
	}
	want := []TorrentHashMatch{
		{ID: 3, InfoHash: hash(3)},
		{ID: 1, InfoHash: hash(1)},
		{ID: 2, InfoHash: hash(2)},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("MatchTorrentHashes() = %+v, want %+v", got, want)
	}
	if got, err := repository.MatchTorrentHashes(ctx, viewer, misses); err != nil || len(got) != 0 {
		t.Fatalf("MatchTorrentHashes(misses) = %+v, %v, want no matches", got, err)
	}
}
