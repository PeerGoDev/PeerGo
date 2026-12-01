package httpapi

import (
	"context"
	"encoding/xml"
	"mime"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	generated "github.com/peergo/peergo/services/core/internal/generated/api"
	"github.com/peergo/peergo/services/core/internal/modules/authz"
	"github.com/peergo/peergo/services/core/internal/modules/economy/torrentpurchase"
	"github.com/peergo/peergo/services/core/internal/modules/rss"
	"github.com/peergo/peergo/services/core/internal/modules/torrents"
)

type rssServiceFixture struct {
	downloadError error
	feedDocument  rss.FeedDocument
}

func (rssServiceFixture) List(context.Context, string) ([]rss.Subscription, error) {
	return nil, nil
}
func (rssServiceFixture) Create(context.Context, string, string, rss.SubscriptionInput) (rss.IssuedSubscription, error) {
	return rss.IssuedSubscription{}, nil
}
func (rssServiceFixture) Update(context.Context, string, string, rss.UpdateSubscriptionInput) (rss.Subscription, error) {
	return rss.Subscription{}, nil
}
func (rssServiceFixture) Rotate(context.Context, string, string, rss.SubscriptionVersionInput) (rss.IssuedSubscription, error) {
	return rss.IssuedSubscription{}, nil
}
func (rssServiceFixture) Revoke(context.Context, string, string, rss.SubscriptionVersionInput) error {
	return nil
}
func (service rssServiceFixture) Feed(context.Context, string) (rss.FeedDocument, error) {
	return service.feedDocument, nil
}
func (service rssServiceFixture) Download(context.Context, string, int64) (torrents.TorrentDownloadResult, error) {
	return torrents.TorrentDownloadResult{}, service.downloadError
}
func (rssServiceFixture) Settings(context.Context, authz.StaffActor) (rss.Settings, error) {
	return rss.Settings{}, nil
}
func (rssServiceFixture) UpdateSettings(context.Context, authz.StaffActor, rss.UpdateSettingsInput) (rss.Settings, error) {
	return rss.Settings{}, nil
}

func TestGetRSSFeedDeclaresUTF8AndPreservesChineseText(t *testing.T) {
	const title = "最新发布的电影"
	document := rss.FeedDocument{
		Data:         []byte(xml.Header + `<rss version="2.0"><channel><title>` + title + `</title></channel></rss>`),
		ETag:         `"feed-revision"`,
		LastModified: time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC),
	}
	handler := &Handler{rss: rssServiceFixture{feedDocument: document}}
	response, err := handler.GetRSSFeed(context.Background(), generated.GetRSSFeedRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	if err := response.VisitGetRSSFeedResponse(recorder); err != nil {
		t.Fatal(err)
	}
	mediaType, params, err := mime.ParseMediaType(recorder.Header().Get("Content-Type"))
	if err != nil || recorder.Code != http.StatusOK || mediaType != "application/rss+xml" || params["charset"] != "utf-8" {
		t.Fatalf("RSS response status=%d headers=%v", recorder.Code, recorder.Header())
	}
	var parsed struct {
		Title string `xml:"channel>title"`
	}
	if err := xml.Unmarshal(recorder.Body.Bytes(), &parsed); err != nil || parsed.Title != title {
		t.Fatalf("RSS title = %q, error = %v", parsed.Title, err)
	}
}

func TestDownloadTorrentFromRSSMapsMemberFacingErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want any
	}{
		{name: "purchase required", err: torrentpurchase.ErrPurchaseRequired, want: generated.DownloadTorrentFromRSS402ApplicationProblemPlusJSONResponse{}},
		{name: "download restricted", err: torrents.ErrTorrentDownloadRestricted, want: generated.DownloadTorrentFromRSS403ApplicationProblemPlusJSONResponse{}},
		{name: "torrent missing", err: torrents.ErrTorrentDownloadNotFound, want: generated.DownloadTorrentFromRSS404ApplicationProblemPlusJSONResponse{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := &Handler{rss: rssServiceFixture{downloadError: test.err}}
			response, err := handler.DownloadTorrentFromRSS(context.Background(), generated.DownloadTorrentFromRSSRequestObject{RssToken: "token", TorrentId: 1234})
			if err != nil {
				t.Fatalf("DownloadTorrentFromRSS() error = %v", err)
			}
			if !sameType(response, test.want) {
				t.Fatalf("response type = %T, want %T", response, test.want)
			}
		})
	}
}

func TestPrivateResponseHeadersProtectRSSFailures(t *testing.T) {
	next := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		http.Error(response, "not found", http.StatusNotFound)
	})
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/rss/private-token", nil)
	PrivateResponseHeaders(next).ServeHTTP(response, request)
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("RSS security headers = %#v", response.Header())
	}
}

func sameType(left, right any) bool {
	return reflect.TypeOf(left) == reflect.TypeOf(right)
}
