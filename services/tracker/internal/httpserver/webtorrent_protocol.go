package httpserver

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/peergo/peergo/services/tracker/internal/protocol"
)

// WebTorrent carries binary identifiers as strings of Latin-1 code points in UTF-8 JSON.
func webTorrentID(value string) ([20]byte, bool) {
	var id [20]byte
	n := 0
	for _, r := range value {
		if r > 255 || n == len(id) {
			return id, false
		}
		id[n] = byte(r)
		n++
	}
	return id, n == len(id)
}

type signalSDP struct {
	Type string `json:"type"`
	SDP  string `json:"sdp"`
}

func (s *signalSDP) valid(kind string) bool {
	return s != nil && s.Type == kind && len(s.SDP) > 0 && len(s.SDP) <= 64<<10
}

type signalOffer struct {
	ID    string     `json:"offer_id"`
	Offer *signalSDP `json:"offer"`
}

type signalAnnounce struct {
	InfoHash   string        `json:"info_hash"`
	PeerID     string        `json:"peer_id"`
	Key        string        `json:"key"`
	Uploaded   *int64        `json:"uploaded"`
	Downloaded *int64        `json:"downloaded"`
	Left       *int64        `json:"left"`
	Event      string        `json:"event"`
	NumWant    *int          `json:"numwant"`
	Offers     []signalOffer `json:"offers"`
	Answer     *signalSDP    `json:"answer"`
	OfferID    string        `json:"offer_id"`
	ToPeerID   string        `json:"to_peer_id"`
}

func (m signalAnnounce) request(hash, peerID [20]byte) (protocol.AnnounceRequest, bool) {
	var a protocol.AnnounceRequest
	if m.Uploaded == nil || m.Downloaded == nil || m.Left == nil || *m.Uploaded < 0 ||
		*m.Downloaded < 0 || *m.Left < 0 || len(m.Key) > protocol.MaxKeyBytes ||
		m.NumWant != nil && *m.NumWant < 0 || m.ToPeerID != "" || m.OfferID != "" || len(m.Offers) > 500 {
		return a, false
	}
	a = protocol.AnnounceRequest{InfoHash: hash, PeerID: peerID, Key: m.Key, Uploaded: *m.Uploaded, Downloaded: *m.Downloaded, Left: *m.Left}
	switch m.Event {
	case "", "update", "paused":
	case "started":
		a.Event = protocol.EventStarted
	case "stopped":
		a.Event = protocol.EventStopped
	case "completed":
		a.Event = protocol.EventCompleted
	default:
		return a, false
	}
	for _, offer := range m.Offers {
		if _, ok := webTorrentID(offer.ID); !ok || !offer.Offer.valid("offer") {
			return a, false
		}
	}
	return a, true
}

func (handler *Handler) webTorrentScrape(raw []byte, access trackerAccess) (map[string]any, string) {
	if !access.policy.ScrapeEnabled {
		return nil, "scrape disabled"
	}
	var m struct {
		Hashes json.RawMessage `json:"info_hash"`
	}
	if json.Unmarshal(raw, &m) != nil || len(m.Hashes) == 0 {
		return nil, "invalid request"
	}
	var ids []string
	if m.Hashes[0] == '"' {
		var id string
		if json.Unmarshal(m.Hashes, &id) != nil {
			return nil, "invalid request"
		}
		ids = []string{id}
	} else if json.Unmarshal(m.Hashes, &ids) != nil {
		return nil, "invalid request"
	}
	if len(ids) == 0 || len(ids) > access.policy.MaxScrapeHashes {
		return nil, "invalid request"
	}
	hashes := make([][20]byte, 0, len(ids))
	seen := make(map[[20]byte]bool, len(ids))
	for _, id := range ids {
		hash, ok := webTorrentID(id)
		if !ok || seen[hash] {
			return nil, "invalid request"
		}
		seen[hash] = true
		hashes = append(hashes, hash)
	}
	stats, failure := handler.scrapeStats(hashes, access.now)
	if failure != "" {
		return nil, failure
	}
	files := make(map[string]any, len(stats))
	for i, stat := range stats {
		files[ids[i]] = map[string]any{"complete": stat.Complete, "incomplete": stat.Incomplete, "downloaded": stat.Downloaded}
	}
	return map[string]any{"action": "scrape", "files": files}, ""
}

func signalAction(raw []byte) string {
	var header struct {
		Action string `json:"action"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &header) != nil {
		return ""
	}
	return header.Action
}
