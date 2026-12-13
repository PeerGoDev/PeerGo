package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/peergo/peergo/services/core/internal/modules/moviepilot"
	"github.com/peergo/peergo/services/core/internal/modules/personalapikey"
	"github.com/peergo/peergo/services/core/internal/modules/torrents"
)

type iyuuIndexFixture struct {
	after torrents.IYUUIndexCursor
	calls int
}

type iyuuEnclosureFixture struct {
	moviePilotCompatibilityStub
	requestedID int64
}

func (fixture *iyuuEnclosureFixture) Torrent(_ context.Context, _ personalapikey.AuthenticatedCredential, id int64) (moviepilot.TorrentDownloadDescriptor, error) {
	fixture.requestedID = id
	return moviepilot.TorrentDownloadDescriptor{
		DownloadURL: "https://rousi.pro/api/compat/moviepilot/v1/torrents/42/download?capability=fixture",
	}, nil
}

func TestIYUUEnclosureMatchesMoviePilotRequest(t *testing.T) {
	fixture := &iyuuEnclosureFixture{}
	handler := MoviePilotCompatibility(fixture, fixture)(http.NotFoundHandler())
	post := func(query, key string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, IYUUIndexPath+"/enclosure"+query, nil)
		if key != "" {
			request.Header.Set("X-Api-Key", key)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	if response := post("?id=42", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("missing member key: %d", response.Code)
	}
	if response := post("?id=42&id=43", "pgk_fixture"); response.Code != http.StatusBadRequest || fixture.requestedID != 0 {
		t.Fatalf("ambiguous ID: %d", response.Code)
	}
	response := post("?id=42", "pgk_fixture")
	var result struct {
		Code int    `json:"code"`
		Data string `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
		result.Code != 0 || !strings.HasSuffix(result.Data, "/42/download?capability=fixture") ||
		fixture.requestedID != 42 || fixture.authenticatedToken != "pgk_fixture" {
		t.Fatalf("enclosure response: %d %s", response.Code, response.Body.String())
	}
}

func (fixture *iyuuIndexFixture) IYUUIndexChanges(_ context.Context, after torrents.IYUUIndexCursor, limit int) ([]torrents.IYUUIndexChange, error) {
	fixture.after = after
	fixture.calls++
	updated := time.Date(2026, 12, 14, 9, 30, 0, 123000, time.UTC)
	return []torrents.IYUUIndexChange{
		{IYUUIndexCursor: torrents.IYUUIndexCursor{TorrentID: 42, ChangedAt: updated}, Available: true, InfoHash: strings.Repeat("a", 40)},
		{IYUUIndexCursor: torrents.IYUUIndexCursor{TorrentID: 43, ChangedAt: updated}},
		{IYUUIndexCursor: torrents.IYUUIndexCursor{TorrentID: 48, ChangedAt: updated}},
	}[:limit], nil
}

func (fixture *iyuuIndexFixture) IYUUIndexMetainfo(_ context.Context, id torrents.TorrentID, hash torrents.InfoHashV1) ([]byte, error) {
	if id != 42 || hash.Hex() != strings.Repeat("a", 40) {
		return nil, torrents.ErrTorrentDownloadNotFound
	}
	return []byte("d4:infodee"), nil
}

func TestIYUUIndexUsesDedicatedCredentialAndCursor(t *testing.T) {
	fixture := &iyuuIndexFixture{}
	if handler, err := NewIYUUIndexHandler("", fixture, fixture); handler != nil || err != nil {
		t.Fatal("an unconfigured index must stay disabled")
	}
	token := strings.Repeat("s", 43)
	handler, err := NewIYUUIndexHandler(token, fixture, fixture)
	if err != nil {
		t.Fatal(err)
	}
	mux := chi.NewRouter()
	mux.Mount(IYUUIndexPath, handler)
	get := func(path, key string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, IYUUIndexPath+path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		result := httptest.NewRecorder()
		mux.ServeHTTP(result, req)
		return result
	}
	for _, credential := range []string{"", "pgk_not_the_site_credential"} {
		resp := get("/torrents", credential)
		if resp.Code != http.StatusUnauthorized || fixture.calls != 0 {
			t.Fatalf("unauthorized status = %d, calls = %d", resp.Code, fixture.calls)
		}
	}
	resp := get("/torrents?limit=2&after_changed_at=2026-12-14T09:30:00Z&after_id=41", token)
	var page struct {
		Items   []torrents.IYUUIndexChange
		Next    torrents.IYUUIndexCursor
		HasMore bool `json:"has_more"`
	}
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &page) != nil || !page.HasMore ||
		len(page.Items) != 2 || page.Next.TorrentID != 43 || page.Items[1].Available || page.Items[1].InfoHash != "" ||
		fixture.after.TorrentID != 41 || resp.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("index response: %d %s", resp.Code, resp.Body.String())
	}
	path := "/torrents/42/metainfo?info_hash="
	if got := get(path+strings.Repeat("b", 40), token); got.Code != http.StatusNotFound {
		t.Fatalf("stale candidate status = %d", got.Code)
	}
	if got := get(path+strings.Repeat("a", 40), token); got.Code != http.StatusOK || got.Body.String() != "d4:infodee" {
		t.Fatalf("matching candidate status = %d", got.Code)
	}
}
