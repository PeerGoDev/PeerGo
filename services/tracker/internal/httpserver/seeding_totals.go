package httpserver

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/peergo/peergo/contracts/go/trackeroperationsv1"
)

type userSeedingSwarms interface {
	SeedingSwarmsByUser(context.Context, time.Time) (map[string][][20]byte, error)
}

const seedingTotalsRefreshInterval = 5 * time.Second

// Share a short-lived snapshot across member reads to avoid scanning all swarms
// for each invitation or economy request. Published maps are immutable.
type seedingTotalsSnapshot struct {
	mu         sync.Mutex
	validUntil time.Time
	totals     trackeroperationsv1.UserSeedingTotals
}

func (handler *Handler) serveOperationsSeedingTotals(response http.ResponseWriter, request *http.Request) {
	operations := handler.config.Operations
	engine, supported := handler.swarms.(userSeedingSwarms)
	if operations == nil || !supported || request.Method != http.MethodGet || request.ContentLength > 0 || len(request.TransferEncoding) != 0 {
		http.NotFound(response, request)
		return
	}
	if !operationsAuthorized(request, operations.ServiceToken) {
		handler.writeJSON(response, http.StatusForbidden, map[string]string{"code": "service_auth_failed"})
		return
	}
	query, err := url.ParseQuery(request.URL.RawQuery)
	userIDs := query["user_id"]
	ranking := len(query["rank"]) == 1 && query.Get("rank") == "1"
	if err != nil || len(query) != 1 ||
		(!ranking && (len(userIDs) == 0 || len(userIDs) > trackeroperationsv1.MaxSeedingTotalsUsers)) {
		handler.writeJSON(response, http.StatusBadRequest, map[string]string{"code": "invalid_seeding_totals_query"})
		return
	}
	totals := make(trackeroperationsv1.UserSeedingTotals, len(userIDs))
	for _, userID := range userIDs {
		if _, duplicate := totals[userID]; duplicate || !validOperationsUserID(userID) {
			handler.writeJSON(response, http.StatusBadRequest, map[string]string{"code": "invalid_seeding_totals_query"})
			return
		}
		totals[userID] = trackeroperationsv1.UserSeedingTotal{}
	}
	now := handler.now().UTC().Round(0)
	if err := handler.torrents.Ready(now, handler.config.TorrentSnapshotMaxAge); err != nil {
		handler.writeJSON(response, http.StatusServiceUnavailable, map[string]string{"code": "seeding_totals_unavailable"})
		return
	}
	allTotals, err := handler.loadSeedingTotals(request.Context(), engine, now)
	if err != nil || (ranking && len(allTotals) > trackeroperationsv1.MaxSeedingRankingUsers) {
		handler.writeJSON(response, http.StatusServiceUnavailable, map[string]string{"code": "seeding_totals_unavailable"})
		return
	}
	if ranking {
		totals = allTotals
	} else {
		for _, userID := range userIDs {
			totals[userID] = allTotals[userID]
		}
	}
	response.Header().Set("Cache-Control", "no-store")
	handler.writeJSON(response, http.StatusOK, totals)
}

func (handler *Handler) loadSeedingTotals(ctx context.Context, engine userSeedingSwarms, now time.Time) (trackeroperationsv1.UserSeedingTotals, error) {
	snapshot := &handler.seedingTotals
	snapshot.mu.Lock()
	defer snapshot.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if now.Before(snapshot.validUntil) {
		return snapshot.totals, nil
	}
	matches, err := engine.SeedingSwarmsByUser(ctx, now)
	if err != nil {
		return nil, err
	}
	totals := make(trackeroperationsv1.UserSeedingTotals, len(matches))
	for userID, hashes := range matches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var total trackeroperationsv1.UserSeedingTotal
		for _, hash := range hashes {
			admission, found := handler.torrents.LookupAdmission(hash)
			size := admission.Torrent.TotalSizeBytes
			if !found || size < 1 {
				continue
			}
			total.Count++
			total.Bytes += min(size, math.MaxInt64-total.Bytes)
		}
		if total.Count > 0 {
			totals[userID] = total
		}
	}
	snapshot.totals = totals
	snapshot.validUntil = now.Add(seedingTotalsRefreshInterval)
	return totals, nil
}
