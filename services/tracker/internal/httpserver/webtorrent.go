package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/peergo/peergo/services/tracker/internal/protocol"
)

// CloseWebSockets terminates hijacked connections when the HTTP server shuts down.
func (handler *Handler) CloseWebSockets() { handler.signals.cancel() }

func (handler *Handler) serveWebSocket(w http.ResponseWriter, r *http.Request) {
	passkey, action, ok := trackerRoute(r)
	w.Header().Set("Cache-Control", "private, no-store")
	if !ok || action != "announce" || r.Method != http.MethodGet || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.RawQuery != "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	access, failure := handler.authorizeTracker(r, passkey, &RequestObservation{})
	if failure != "" {
		status := http.StatusForbidden
		switch failure {
		case "tracker temporarily unavailable":
			status = http.StatusServiceUnavailable
		case "request rate exceeded":
			status = http.StatusTooManyRequests
		}
		http.Error(w, failure, status)
		return
	}
	socket := handler.signals.open(passkey, access.subject.Subject.UserID)
	if socket == nil {
		http.Error(w, "tracker busy", http.StatusServiceUnavailable)
		return
	}
	defer handler.signals.close(socket)
	// Browser clients can be hosted on another origin. Authentication requires
	// the passkey in this URL; this endpoint never consumes browser cookies.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(512 << 10)
	ctx, cancel := context.WithCancel(handler.signals.ctx)
	defer cancel()
	go writeSignals(ctx, conn, socket)
	idle := 30 * time.Second
	for {
		readCtx, done := context.WithTimeout(ctx, idle)
		kind, data, err := conn.Read(readCtx)
		done()
		if err != nil {
			return
		}
		if kind != websocket.MessageText && kind != websocket.MessageBinary {
			return
		}
		started := time.Now()
		observation := RequestObservation{Action: "announce", Event: "not_applicable", AddressFamily: "unknown", ClientFamily: "unknown", RateLimitScope: "not_applicable"}
		access, failure = handler.authorizeTracker(r, passkey, &observation)
		authorized := failure == "" && access.subject.Subject.UserID == socket.user
		var reply map[string]any
		if authorized {
			idle = time.Duration(access.policy.AnnounceIntervalSeconds)*2*time.Second + 30*time.Second
			reply, failure = handler.handleSignal(socket, data, access, &observation)
		} else if failure == "" {
			failure = "access denied"
		}
		if failure != "" {
			if reply == nil {
				reply = map[string]any{"action": observation.Action}
			}
			reply["failure reason"] = failure
		}
		if handler.observer != nil {
			observation.Result = "ok"
			if failure != "" {
				observation.Result = trackerResult(protocol.EncodeFailure(failure))
			}
			observation.Duration = time.Since(started)
			handler.observer.ObserveRequest(observation)
		}
		if reply != nil && writeSignal(ctx, conn, reply) != nil {
			return
		}
		if !authorized || failure == "invalid request" {
			return
		}
	}
}

func writeSignal(ctx context.Context, conn *websocket.Conn, message map[string]any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(deadline, websocket.MessageText, data)
}

func writeSignals(ctx context.Context, conn *websocket.Conn, socket *signalSocket) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	defer conn.CloseNow()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-socket.outbound:
			if writeSignal(ctx, conn, msg) != nil {
				return
			}
		case <-ticker.C:
			deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(deadline)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (handler *Handler) handleSignal(socket *signalSocket, raw []byte, access trackerAccess, observation *RequestObservation) (map[string]any, string) {
	switch signalAction(raw) {
	case "scrape":
		observation.Action = "scrape"
		return handler.webTorrentScrape(raw, access)
	case "announce":
	default:
		return nil, "invalid request"
	}
	var m signalAnnounce
	if json.Unmarshal(raw, &m) != nil {
		return nil, "invalid request"
	}
	hash, ok := webTorrentID(m.InfoHash)
	peer, validPeer := webTorrentID(m.PeerID)
	if !ok || !validPeer {
		return nil, "invalid request"
	}
	reply := map[string]any{"action": "announce", "info_hash": m.InfoHash}
	if m.Answer != nil {
		if fail := handler.relayAnswer(socket, hash, peer, m, access); fail != "" {
			return reply, fail
		}
		return nil, ""
	}
	// A magnet client may announce before it has metadata. Treat it as a
	// downloader until it supplies its own remaining-byte count.
	if m.Left == nil {
		admission, ok := handler.torrents.LookupAdmission(hash)
		if !ok {
			return reply, "torrent not registered"
		}
		m.Left = &admission.Torrent.TotalSizeBytes
	}
	a, valid := m.request(hash, peer)
	if !valid {
		return reply, "invalid request"
	}
	member, failure := handler.signals.reserve(socket, hash, peer, m.Key, access.now)
	if failure != "" {
		return reply, failure
	}
	result, failure := handler.recordAnnounce(access, a, true, observation)
	if failure != "" || a.Event == protocol.EventStopped {
		handler.signals.mu.Lock()
		handler.signals.remove(member)
		handler.signals.mu.Unlock()
	} else {
		handler.relayOffers(member, m, access)
	}
	if failure != "" {
		return reply, failure
	}
	reply["complete"], reply["incomplete"] = result.Complete, result.Incomplete
	reply["interval"] = access.policy.AnnounceIntervalSeconds
	return reply, ""
}
