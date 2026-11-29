package httpserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/peergo/peergo/contracts/go/trackerruntimepolicyv1"
	"github.com/peergo/peergo/services/tracker/internal/announceevent"
	"github.com/peergo/peergo/services/tracker/internal/control"
)

// The isolated browser generates its private test torrent at runtime.
type browserTestAdmission struct{ torrentAdmissionFixture }

func (f browserTestAdmission) LookupAdmission(hash [20]byte) (control.Admission, bool) {
	f.hash = hash
	return f.torrentAdmissionFixture.LookupAdmission(hash)
}

func TestNativeWebTorrentFileTransfer(t *testing.T) {
	python := os.Getenv("PEERGO_TEST_LIBTORRENT_PYTHON")
	if python == "" {
		t.Skip("requires Python with libtorrent 2.1 WebTorrent support")
	}
	s := newSignalTestServer(t)
	s.handler.torrents = browserTestAdmission{torrentAdmissionFixture{ready: true}}
	work := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "testdata/webtorrent_libtorrent.py", s.url, work)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.log.mu.Lock()
		defer s.log.mu.Unlock()
		t.Fatalf("%d accepted announces; %s: %v", len(s.log.events), out, err)
	}
	t.Log(strings.TrimSpace(string(out)))
}

// Set PEERGO_TEST_CHROMIUM and PEERGO_TEST_WEBTORRENT_JS to a Chromium binary and
// the ES module from webtorrent@3.0.21/dist. No STUN, web seeds or public trackers.
func TestBrowserWebTorrentFileTransfer(t *testing.T) {
	browser, bundle := os.Getenv("PEERGO_TEST_CHROMIUM"), os.Getenv("PEERGO_TEST_WEBTORRENT_JS")
	if browser == "" || bundle == "" {
		t.Skip("requires Chromium and a WebTorrent browser bundle")
	}
	handler, log := testHandler(t, [20]byte{}, testSignalKey, true)
	handler.eventFactory = announceevent.NewFactory(nil)
	policy := handler.policy.(*staticRuntimePolicy)
	policy.policy.ClientMode = trackerruntimepolicyv1.ClientModeAllowList
	policy.policy.AllowedClients = []trackerruntimepolicyv1.ClientRule{{Family: trackerruntimepolicyv1.ClientFamilyWebTorrent, MinVersion: "3.0"}}
	handler.torrents = browserTestAdmission{torrentAdmissionFixture{ready: true}}
	result := make(chan string, 1)
	mux := http.NewServeMux()
	mux.Handle("/tracker/", handler)
	mux.HandleFunc("/webtorrent.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		http.ServeFile(w, r, bundle)
	})
	mux.HandleFunc("/result", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
		select {
		case result <- string(body):
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self' blob:; script-src 'self' 'unsafe-inline' blob:; connect-src 'self' wss://"+r.Host+" blob:")
		http.ServeFile(w, r, "testdata/webtorrent.html")
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	defer handler.CloseWebSockets()
	pin := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	profile := t.TempDir()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run", "--no-proxy-server", "--remote-debugging-port=0", "--user-data-dir="+profile, "--ignore-certificate-errors-spki-list="+base64.StdEncoding.EncodeToString(pin[:]), server.URL)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		closeCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		data, _ := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		lines := strings.Fields(string(data))
		if len(lines) == 2 {
			if c, _, err := websocket.Dial(closeCtx, "ws://127.0.0.1:"+lines[0]+lines[1], nil); err == nil {
				_ = c.Write(closeCtx, websocket.MessageText, []byte(`{"id":1,"method":"Browser.close"}`))
				_, _, _ = c.Read(closeCtx)
				c.CloseNow()
			}
		}
		timer := time.AfterFunc(5*time.Second, cancel)
		defer timer.Stop()
		_ = cmd.Wait()
	}()
	select {
	case msg := <-result:
		if strings.TrimSpace(msg) != "verified 65536 bytes" {
			t.Fatal(msg)
		}
	case <-ctx.Done():
		log.mu.Lock()
		defer log.mu.Unlock()
		t.Fatalf("browser transfer timed out after %d accepted announces", len(log.events))
	}
}
