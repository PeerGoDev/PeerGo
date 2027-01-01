package moviepilot

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/catalog"
	"github.com/peergo/peergo/services/core/internal/modules/identity"
	"github.com/peergo/peergo/services/core/internal/modules/personalapikey"
	"github.com/peergo/peergo/services/core/internal/modules/torrents"
)

type hashLookupStub struct {
	Repository
	LegacyPurchaseService
	authErr error
	viewer  uuid.UUID
	hashes  []torrents.InfoHashV1
}

func (s *hashLookupStub) AuthorizeReadForIntegration(_ context.Context, user identity.User) error {
	s.viewer = user.ID
	return s.authErr
}

func (s *hashLookupStub) MatchTorrentHashes(_ context.Context, viewer uuid.UUID, hashes []torrents.InfoHashV1) ([]TorrentHashMatch, error) {
	if s.viewer == uuid.Nil || s.viewer != viewer {
		return nil, authz.ErrForbidden
	}
	s.hashes = hashes
	return []TorrentHashMatch{{ID: 42, InfoHash: hashes[0]}}, nil
}

func TestMatchTorrentHashes(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	stub := &hashLookupStub{}
	service := &Service{
		repository: stub, legacy: LegacyServices{Purchases: stub},
		now: func() time.Time { return now }, rateWindows: make(map[string]rateWindow),
	}
	key := personalapikey.AuthenticatedCredential{User: identity.User{ID: uuid.New()}}
	a, b := torrents.InfoHashV1{0xab}, torrents.InfoHashV1{0xcd}
	values := []string{strings.ToUpper(b.Hex()), a.Hex(), b.Hex()}
	if _, err := service.MatchTorrentHashes(ctx, key, values); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("missing torrent:read: %v", err)
	}
	key.Credential.Scopes = []personalapikey.Scope{personalapikey.ScopeTorrentRead}
	batch := slices.Repeat([]string{a.Hex()}, 100)
	for _, invalid := range [][]string{
		nil, {""}, {a.Hex(), ""}, {strings.Repeat("a", 39)}, {strings.Repeat("g", 40)},
		{a.Hex(), strings.Repeat("b", 64)}, {a.Hex() + " "}, append(batch, b.Hex()),
	} {
		if _, err := service.MatchTorrentHashes(ctx, key, invalid); !errors.Is(err, ErrInput) {
			t.Fatalf("invalid batch accepted: %v", err)
		}
	}
	stub.authErr = authz.ErrForbidden
	if _, err := service.MatchTorrentHashes(ctx, key, values); !errors.Is(err, authz.ErrForbidden) || stub.hashes != nil {
		t.Fatalf("disallowed projection: %v, queried %v", err, stub.hashes)
	}
	stub.authErr = nil
	now = now.Add(time.Minute)
	got, err := service.MatchTorrentHashes(ctx, key, values)
	if err != nil || len(got) != 1 || got[0].ID != 42 || got[0].InfoHash != b ||
		!slices.Equal(stub.hashes, []torrents.InfoHashV1{b, a}) || stub.viewer != key.User.ID {
		t.Fatalf("lookup: %v, %v, query=%v", got, err, stub.hashes)
	}
	for i := 1; i < 60; i++ {
		if _, err := service.MatchTorrentHashes(ctx, key, batch); err != nil {
			t.Fatalf("batch %d: %v", i, err)
		}
	}
	if _, err := service.MatchTorrentHashes(ctx, key, values); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate limit: %v", err)
	}
	key.User.ID = uuid.New()
	if _, err := service.MatchTorrentHashes(ctx, key, values); err != nil {
		t.Fatalf("other user: %v", err)
	}
}

func TestMoviePilotAdapterEnforcesSharedPersonalAPIKeyScopes(t *testing.T) {
	service := &Service{}
	credential := personalapikey.AuthenticatedCredential{
		Credential: personalapikey.Credential{Scopes: []personalapikey.Scope{personalapikey.ScopeTorrentRead}},
	}
	if _, err := service.Profile(context.Background(), credential); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("Profile() scope error = %v", err)
	}
	if _, err := service.SeedingReward(context.Background(), credential); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("SeedingReward() scope error = %v", err)
	}
	if _, err := service.Torrent(context.Background(), credential, 9830); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("Torrent() download scope error = %v", err)
	}
	if _, err := service.DownloadWithCredential(context.Background(), credential, "9830"); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("DownloadWithCredential() scope error = %v", err)
	}
	if _, err := service.Upload(context.Background(), credential, LegacyUploadInput{}); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("Upload() scope error = %v", err)
	}
	if _, err := service.PurchaseStatus(context.Background(), credential, "9830"); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("PurchaseStatus() scope error = %v", err)
	}
	if _, err := service.Purchase(context.Background(), credential, "9830", uuid.New(), nil); !errors.Is(err, personalapikey.ErrScopeDenied) {
		t.Fatalf("Purchase() scope error = %v", err)
	}
}

func TestLegacyFacetSelectionsAcceptKeysLabelsAndPtYesSourceAlias(t *testing.T) {
	facets := []catalog.CategoryFacet{
		{
			ID: "source-medium", Name: "来源", SelectionMode: catalog.FacetSelectionSingle,
			Options: []catalog.CategoryFacetOption{{Key: "bluray", Label: "Blu-ray"}},
		},
		{
			ID: "genre", Name: "类型", SelectionMode: catalog.FacetSelectionMulti,
			Options: []catalog.CategoryFacetOption{{Key: "action", Label: "动作"}, {Key: "comedy", Label: "喜剧"}},
		},
	}
	result, err := legacyFacetSelections(facets, map[string][]string{
		"source": {"Blu-ray"},
		"类型":     {"喜剧", "action"},
	})
	if err != nil {
		t.Fatalf("legacyFacetSelections() error = %v", err)
	}
	if len(result) != 2 || result[0].FacetID != "genre" || result[1].FacetID != "source-medium" ||
		len(result[0].OptionKeys) != 2 || result[0].OptionKeys[0] != "comedy" || result[0].OptionKeys[1] != "action" ||
		result[1].OptionKeys[0] != "bluray" {
		t.Fatalf("legacyFacetSelections() = %+v", result)
	}
	if _, err := legacyFacetSelections(facets, map[string][]string{"disabled-facet": {"value"}}); !errors.Is(err, ErrInput) {
		t.Fatalf("disabled facet error = %v", err)
	}
	if !markdownImagePattern.MatchString("![cover](https://example.test/a.jpg)") || !markdownImagePattern.MatchString("<IMG src=x>") {
		t.Fatal("legacy upload description image guard did not detect an image")
	}
}

func TestDownloadCapabilityIsShortLivedAndBoundToTorrent(t *testing.T) {
	now := time.Date(2026, 8, 26, 10, 0, 0, 0, time.UTC)
	service := &Service{
		signingKey: bytes.Repeat([]byte{0x3c}, 32),
		now:        func() time.Time { return now },
	}
	userID := uuid.MustParse("0198f20a-6da8-7e51-9c64-111111111111")
	raw, err := service.issueDownloadCapability(userID, 9830, 7, now)
	if err != nil {
		t.Fatalf("issueDownloadCapability() error = %v", err)
	}
	resolvedUserID, version, err := service.validateDownloadCapability(raw, 9830)
	if err != nil || resolvedUserID != userID || version != 7 {
		t.Fatalf("validateDownloadCapability() = %s, %d, %v", resolvedUserID, version, err)
	}
	if _, _, err := service.validateDownloadCapability(raw, 9831); !errors.Is(err, ErrCapabilityInvalid) {
		t.Fatalf("torrent-bound capability error = %v", err)
	}
	replacement := "A"
	if raw[len(raw)-1:] == replacement {
		replacement = "B"
	}
	tampered := raw[:len(raw)-1] + replacement
	if _, _, err := service.validateDownloadCapability(tampered, 9830); !errors.Is(err, ErrCapabilityInvalid) {
		t.Fatalf("tampered capability error = %v", err)
	}
	now = now.Add(downloadCapabilityTTL + time.Second)
	if _, _, err := service.validateDownloadCapability(raw, 9830); !errors.Is(err, ErrCapabilityInvalid) {
		t.Fatalf("expired capability error = %v", err)
	}
}

func TestMoviePilotCategoryAndPromotionCompatibility(t *testing.T) {
	if value, ok := peerGoCategory("movie"); !ok || value != "movies" {
		t.Fatalf("peerGoCategory(movie) = %q, %v", value, ok)
	}
	if value, ok := peerGoCategory("animation"); !ok || value != "anime" {
		t.Fatalf("peerGoCategory(animation) = %q, %v", value, ok)
	}
	if value, ok := peerGoCategory("ebook"); !ok || value != "ebooks" {
		t.Fatalf("peerGoCategory(ebook) = %q, %v", value, ok)
	}
	if value := moviePilotCategory("games"); value != "game" {
		t.Fatalf("moviePilotCategory(games) = %q", value)
	}
	if _, ok := peerGoCategory("not-a-category"); ok {
		t.Fatal("peerGoCategory() accepted an unknown category")
	}
	result := promotion(catalog.PromotionDoubleUploadHalfDownload, nil)
	if !result.Active || result.Type != 6 || result.TimeType != 1 || result.UploadFactor != 2 || result.DownloadFactor != 0.5 {
		t.Fatalf("promotion() = %+v", result)
	}
}
