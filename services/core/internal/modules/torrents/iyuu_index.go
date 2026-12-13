package torrents

import (
	"context"
	"crypto/sha1"
	"time"

	"github.com/jackc/pgx/v5"
)

type IYUUIndexCursor struct {
	ChangedAt time.Time `json:"changed_at"`
	TorrentID int64     `json:"torrent_id"`
}

type IYUUIndexChange struct {
	IYUUIndexCursor
	Available bool   `json:"available"`
	InfoHash  string `json:"info_hash,omitempty"`
}

// IYUUIndexChanges projects the current state of torrents that have been
// published before. When a torrent becomes unavailable, expose only its ID
// and cursor so a partner can remove it from its index.
func (repository *PostgresTorrentDownloadRepository) IYUUIndexChanges(ctx context.Context, after IYUUIndexCursor, limit int) ([]IYUUIndexChange, error) {
	rows, err := repository.pool.Query(ctx, `
SELECT state_changed_at, id, state = 'published',
       CASE WHEN state = 'published' THEN encode(info_hash_v1, 'hex') ELSE '' END
FROM torrents.torrents
WHERE published_at IS NOT NULL
  AND (state_changed_at, id) > ($1::timestamptz, $2::bigint)
ORDER BY state_changed_at, id
LIMIT $3`, after.ChangedAt, after.TorrentID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (IYUUIndexChange, error) {
		var change IYUUIndexChange
		err := row.Scan(&change.ChangedAt, &change.TorrentID, &change.Available, &change.InfoHash)
		change.ChangedAt = change.ChangedAt.UTC()
		return change, err
	})
}

// IYUUIndexMetainfo serves only the original info dictionary for an exact
// published torrent identity. IYUU can run its native fingerprint decoder on
// it without any announce URL, passkey, or personal download capability.
func (service *TorrentDownloadService) IYUUIndexMetainfo(ctx context.Context, torrentID TorrentID, expected InfoHashV1) ([]byte, error) {
	source, err := service.repository.PublishedDownloadSource(ctx, torrentID)
	if err != nil {
		return nil, err
	}
	original, err := service.readVerifiedOriginal(ctx, source)
	if err != nil {
		return nil, err
	}
	info := original[source.InfoOffset : source.InfoOffset+source.InfoLength]
	if sha1.Sum(info) != expected {
		return nil, ErrTorrentDownloadNotFound
	}
	metainfo := make([]byte, 0, len(info)+8)
	metainfo = append(metainfo, "d4:info"...)
	metainfo = append(metainfo, info...)
	return append(metainfo, 'e'), nil
}
