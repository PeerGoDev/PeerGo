package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/peergo/peergo/services/core/internal/modules/torrents"
)

const IYUUIndexPath = "/api/compat/iyuu/v1"

var iyuuIndexTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)

type IYUUIndexRepository interface {
	IYUUIndexChanges(context.Context, torrents.IYUUIndexCursor, int) ([]torrents.IYUUIndexChange, error)
}

type IYUUIndexMetadataReader interface {
	IYUUIndexMetainfo(context.Context, torrents.TorrentID, torrents.InfoHashV1) ([]byte, error)
}

func NewIYUUIndexHandler(token string, repository IYUUIndexRepository, metadata IYUUIndexMetadataReader) (http.Handler, error) {
	if token == "" {
		return nil, nil
	}
	if !iyuuIndexTokenPattern.MatchString(token) {
		return nil, errors.New("PEERGO_IYUU_INDEX_TOKEN must be a 43–128 character base64url token")
	}
	if repository == nil || metadata == nil {
		return nil, errors.New("IYUU index dependencies are required")
	}
	tokenDigest := sha256.Sum256([]byte(token))
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			scheme, credential, _ := strings.Cut(r.Header.Get("Authorization"), " ")
			digest := sha256.Sum256([]byte(credential))
			if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(tokenDigest[:], digest[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="peergo-iyuu-index"`)
				WriteProblem(w, r, http.StatusUnauthorized, "iyuu_index_unauthorized", "需要索引访问凭据", "请使用单独配置的站点索引凭据。")
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	router.Get("/torrents", func(w http.ResponseWriter, r *http.Request) {
		cursor, limit, err := readIYUUIndexPage(r)
		if err != nil {
			WriteProblem(w, r, http.StatusBadRequest, "iyuu_index_input_invalid", "索引分页参数无效", "请使用上一次返回的游标，单页最多 100 条。")
			return
		}
		items, err := repository.IYUUIndexChanges(r.Context(), cursor, limit+1)
		if err != nil {
			writeIYUUIndexUnavailable(w, r)
			return
		}
		more := len(items) > limit
		if more {
			items = items[:limit]
		}
		if len(items) > 0 {
			cursor = items[len(items)-1].IYUUIndexCursor
		} else {
			items = []torrents.IYUUIndexChange{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Items   []torrents.IYUUIndexChange `json:"items"`
			Next    torrents.IYUUIndexCursor   `json:"next"`
			HasMore bool                       `json:"has_more"`
		}{Items: items, Next: cursor, HasMore: more})
	})

	router.Get("/torrents/{id}/metainfo", func(w http.ResponseWriter, r *http.Request) {
		id, idErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		hashBytes, hashErr := hex.DecodeString(r.URL.Query().Get("info_hash"))
		var hash torrents.InfoHashV1
		if idErr != nil || id <= 0 || hashErr != nil || len(hashBytes) != len(hash) {
			WriteProblem(w, r, http.StatusBadRequest, "iyuu_index_input_invalid", "种子索引参数无效", "需要站内种子 ID 和完整的 v1 info_hash。")
			return
		}
		copy(hash[:], hashBytes)
		data, err := metadata.IYUUIndexMetainfo(r.Context(), torrents.TorrentID(id), hash)
		if errors.Is(err, torrents.ErrTorrentDownloadNotFound) {
			WriteProblem(w, r, http.StatusNotFound, "iyuu_index_torrent_not_found", "索引种子不可用", "请重新同步站点索引。")
			return
		}
		if err != nil {
			writeIYUUIndexUnavailable(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-bittorrent")
		_, _ = w.Write(data)
	})
	return router, nil
}

func readIYUUIndexPage(r *http.Request) (torrents.IYUUIndexCursor, int, error) {
	params := r.URL.Query()
	cursor := torrents.IYUUIndexCursor{}
	limit := 50
	var err error
	if raw := params.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			return cursor, 0, errors.New("invalid limit")
		}
	}
	rawTime, rawID := params.Get("after_changed_at"), params.Get("after_id")
	if rawTime == "" && rawID == "" {
		return cursor, limit, nil
	}
	changedAt, timeErr := time.Parse(time.RFC3339Nano, rawTime)
	id, idErr := strconv.ParseInt(rawID, 10, 64)
	if timeErr != nil || idErr != nil || id < 0 || (id == 0 && !changedAt.IsZero()) || changedAt.Year() < 1 {
		return cursor, 0, errors.New("invalid cursor")
	}
	return torrents.IYUUIndexCursor{ChangedAt: changedAt.UTC(), TorrentID: id}, limit, nil
}

func writeIYUUIndexUnavailable(w http.ResponseWriter, r *http.Request) {
	WriteProblem(w, r, http.StatusServiceUnavailable, "iyuu_index_unavailable", "站点索引暂时不可用", "请稍后重试并保留当前游标。")
}
