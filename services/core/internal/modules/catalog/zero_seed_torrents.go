package catalog

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/peergo/peergo/services/core/internal/generated/catalogdb"
)

type ZeroSeedTorrent struct {
	TorrentID  int64
	Title      string
	Category   string
	Uploader   string
	SizeBytes  int64
	Leechers   int
	Completed  int
	ZeroSince  time.Time
	ObservedAt time.Time
}

type ZeroSeedTorrentPage struct {
	Items  []ZeroSeedTorrent
	Total  int
	Limit  int
	Offset int
}

func (s *Service) ListZeroSeedTorrents(ctx context.Context, limit, offset *int, excludeNSFW, sizeFirst bool) (ZeroSeedTorrentPage, error) {
	pageLimit, pageOffset, err := torrentPageBounds(limit, offset)
	if err != nil {
		return ZeroSeedTorrentPage{}, err
	}
	items, total, err := s.repository.ListZeroSeedTorrents(ctx, pageLimit, pageOffset, excludeNSFW, sizeFirst, s.now().UTC().Add(-SwarmFreshness))
	if err != nil {
		return ZeroSeedTorrentPage{}, err
	}
	return ZeroSeedTorrentPage{Items: items, Total: total, Limit: pageLimit, Offset: pageOffset}, nil
}

func (r *PostgresRepository) ListZeroSeedTorrents(ctx context.Context, limit, offset int, excludeNSFW, sizeFirst bool, freshAfter time.Time) ([]ZeroSeedTorrent, int, error) {
	rows, err := r.queries.ListZeroSeedTorrents(ctx, catalogdb.ListZeroSeedTorrentsParams{
		PageLimit: int32(limit), PageOffset: int32(offset), ExcludeNsfw: excludeNSFW, SizeFirst: sizeFirst,
		FreshAfter: pgtype.Timestamptz{Time: freshAfter, Valid: true},
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list zero-seed torrents: %w", err)
	}
	if len(rows) == 0 || rows[0].Total < 0 || rows[0].Total > math.MaxInt {
		return nil, 0, errCatalogProjectionInvalid
	}
	items := make([]ZeroSeedTorrent, 0, len(rows))
	for _, row := range rows {
		if row.TorrentID == 0 {
			continue
		}
		if row.TorrentID < 0 || !row.ObservedAt.Valid || !row.ZeroSince.Valid {
			return nil, 0, errCatalogProjectionInvalid
		}
		items = append(items, ZeroSeedTorrent{
			TorrentID: row.TorrentID, Title: row.Title, Category: row.Category, Uploader: row.Uploader,
			SizeBytes: row.SizeBytes, Leechers: int(row.Leechers), Completed: int(row.Completed), ZeroSince: row.ZeroSince.Time.UTC(), ObservedAt: row.ObservedAt.Time.UTC(),
		})
	}
	return items, int(rows[0].Total), nil
}

func (r *MemoryRepository) ListZeroSeedTorrents(context.Context, int, int, bool, bool, time.Time) ([]ZeroSeedTorrent, int, error) {
	return []ZeroSeedTorrent{}, 0, nil
}
