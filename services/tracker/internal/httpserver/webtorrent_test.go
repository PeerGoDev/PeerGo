package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/peergo/peergo/services/tracker/internal/announceevent"
)

const testSignalKey = "00112233445566778899aabbccddeeff"

type signalTestServer struct {
	*httptest.Server
	url     string
	handler *Handler
	log     *eventAppenderFixture
	hash    string
}

func newSignalTestServer(t *testing.T) signalTestServer {
	t.Helper()
	wireHash := "\x00\u0080\u00ff" + strings.Repeat("h", 17)
	hash, _ := webTorrentID(wireHash)
	handler, log := testHandler(t, hash, testSignalKey, true)
	handler.eventFactory = announceevent.NewFactory(nil)
	server := httptest.NewTLSServer(handler)
	t.Cleanup(func() { handler.CloseWebSockets(); server.Close() })
	return signalTestServer{server, "wss" + strings.TrimPrefix(server.URL, "https") + "/tracker/" + testSignalKey + "/announce", handler, log, wireHash}
}

func (s signalTestServer) connect(t *testing.T) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(t.Context(), s.url, &websocket.DialOptions{HTTPClient: s.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func sendSignal(t *testing.T, c *websocket.Conn, msg map[string]any) {
	t.Helper()
	if err := writeSignal(t.Context(), c, msg); err != nil {
		t.Fatal(err)
	}
}
func receiveSignal(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, buf, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err = json.Unmarshal(buf, &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func signalReport(hash, peer string, uploaded int) map[string]any {
	return map[string]any{"action": "announce", "info_hash": hash, "peer_id": peer, "left": 100, "uploaded": uploaded, "downloaded": 0, "key": "AB123456"}
}

func TestWebTorrentPrivateRelay(t *testing.T) {
	s := newSignalTestServer(t)
	if c, resp, err := websocket.Dial(t.Context(), strings.Replace(s.url, testSignalKey, strings.Repeat("f", 32), 1), &websocket.DialOptions{HTTPClient: s.Client()}); err == nil || resp == nil || resp.StatusCode != 403 {
		if c != nil {
			c.CloseNow()
		}
		t.Fatal("unknown passkey accepted or wrong handshake response")
	}
	a, b := s.connect(t), s.connect(t)
	first, second := strings.Repeat("a", 20), strings.Repeat("b", 20)
	sendSignal(t, b, signalReport(s.hash, second, 0))
	if msg := receiveSignal(t, b); msg["incomplete"] != float64(1) {
		t.Fatal(msg)
	}
	offer := signalReport(s.hash, first, 0)
	id := strings.Repeat("\u00ff", 20)
	offer["offers"] = []signalOffer{{id, &signalSDP{"offer", "test offer"}}}
	sendSignal(t, a, offer)
	if msg := receiveSignal(t, a); msg["incomplete"] != float64(2) {
		t.Fatal(msg)
	}
	forwarded := receiveSignal(t, b)
	if forwarded["peer_id"] != first || forwarded["offer_id"] != id || forwarded["info_hash"] != s.hash || forwarded["offer"].(map[string]any)["sdp"] != "test offer" {
		t.Fatal(forwarded)
	}
	answer := map[string]any{"action": "announce", "info_hash": s.hash, "peer_id": second, "offer_id": id, "to_peer_id": first, "answer": signalSDP{"answer", "test answer"}}
	answer["info_hash"] = strings.Repeat("z", 20)
	sendSignal(t, b, answer)
	if receiveSignal(t, b)["failure reason"] != "torrent not registered" {
		t.Fatal("cross-swarm answer accepted")
	}
	answer["info_hash"] = s.hash
	sendSignal(t, b, answer)
	forwarded = receiveSignal(t, a)
	if forwarded["peer_id"] != second || forwarded["answer"].(map[string]any)["sdp"] != "test answer" {
		t.Fatal(forwarded)
	}
	sendSignal(t, b, answer)
	if receiveSignal(t, b)["failure reason"] != "invalid answer" {
		t.Fatal("replayed answer accepted")
	}
	dupe := s.connect(t)
	sendSignal(t, dupe, signalReport(s.hash, first, 0))
	if receiveSignal(t, dupe)["failure reason"] != "peer ID already connected" {
		t.Fatal("peer impersonation accepted")
	}
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	if len(s.log.events) != 2 {
		t.Fatalf("signal-only messages generated %d accounting events", len(s.log.events))
	}
}

func TestWebTorrentAndHTTPShareAccounting(t *testing.T) {
	s := newSignalTestServer(t)
	ws := s.connect(t)
	peer := "-qB5310-abcdefghijkl"
	hash, _ := webTorrentID(s.hash)
	httpReport := func(uploaded string, left string, event string) []byte {
		t.Helper()
		v := url.Values{"info_hash": {string(hash[:])}, "peer_id": {peer}, "key": {"AB123456"}, "port": {"6881"}, "uploaded": {uploaded}, "downloaded": {"0"}, "left": {left}, "event": {event}}
		res, err := s.Client().Get(strings.Replace(s.url, "wss://", "https://", 1) + "?" + v.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || bytes.Contains(data, []byte("failure reason")) {
			t.Fatalf("HTTP announce failed: %s %v", data, err)
		}
		return data
	}
	report := func(uploaded int, event string) {
		t.Helper()
		m := signalReport(s.hash, peer, uploaded)
		m["event"] = event
		sendSignal(t, ws, m)
		if msg := receiveSignal(t, ws); msg["failure reason"] != nil {
			t.Fatal(msg)
		}
	}
	httpReport("0", "100", "started")
	report(0, "started")
	httpReport("100", "100", "")
	report(80, "")
	report(120, "")
	httpReport("110", "100", "stopped")
	report(120, "stopped")
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	events := s.log.events
	if len(events) != 7 {
		t.Fatal(len(events))
	}
	var credited int64
	for i := 1; i < len(events); i++ {
		if events[i].SessionToken != events[0].SessionToken || events[i].Uploaded < events[i-1].Uploaded {
			t.Fatal("separate session or counter rollback")
		}
		credited += events[i].Uploaded - events[i-1].Uploaded
	}
	if credited != 120 || events[5].Event == "stopped" || events[6].Event != "stopped" {
		t.Fatal(credited, events)
	}
}

func TestWebTorrentHonorsAccessRules(t *testing.T) {
	s := newSignalTestServer(t)
	f := s.handler.subjects.(subjectAdmissionFixture)
	f.subject = trackerSubject()
	f.subject.DownloadRestricted = true
	s.handler.subjects = f
	ws := s.connect(t)
	msg := signalReport(s.hash, strings.Repeat("p", 20), 0)
	sendSignal(t, ws, msg)
	if receiveSignal(t, ws)["failure reason"] != "download restricted" {
		t.Fatal("restricted download admitted")
	}
	msg["left"] = 0
	sendSignal(t, ws, msg)
	if receiveSignal(t, ws)["complete"] != float64(1) {
		t.Fatal("restricted user cannot seed")
	}
	scrape := map[string]any{"action": "scrape", "info_hash": s.hash}
	sendSignal(t, ws, scrape)
	if receiveSignal(t, ws)["failure reason"] != "scrape disabled" {
		t.Fatal("disabled scrape accepted")
	}
	msg["info_hash"] = strings.Repeat("x", 20)
	sendSignal(t, ws, msg)
	if receiveSignal(t, ws)["failure reason"] != "torrent not registered" {
		t.Fatal("unknown torrent admitted")
	}
	req := httptest.NewRequest(http.MethodGet, "/tracker/"+testSignalKey+"/announce", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Method = http.MethodPost
	response := httptest.NewRecorder()
	s.handler.ServeHTTP(response, req)
	if response.Code != 400 {
		t.Fatal(response.Code)
	}
}
