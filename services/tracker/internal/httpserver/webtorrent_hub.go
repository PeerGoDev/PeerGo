package httpserver

import (
	"context"
	"sync"
	"time"

	"github.com/peergo/peergo/services/tracker/internal/clientpolicy"
)

// Connections can multiplex torrents. Only a successful private announce makes
// a membership eligible to receive offers. All maps below are bounded.
const (
	maxSignalConnections = 2048
	maxUserSockets       = 32
	maxSocketTorrents    = 1024
	maxSignalSwarm       = 2048
	maxPendingAnswers    = 32
	maxRelayOffers       = 10
)

type signalHub struct {
	engine     SwarmEngine
	now        func() time.Time
	mu         sync.Mutex
	users      map[string]int
	sockets    int
	nextMember uint64
	swarms     map[[20]byte]map[[20]byte]*signalMember
	ctx        context.Context
	cancel     context.CancelFunc
}

type signalSocket struct {
	passkey, user string
	outbound      chan map[string]any
	members       map[[20]byte]*signalMember
}

type signalMember struct {
	clientKey  string
	updating   bool
	socket     *signalSocket
	hash, peer [20]byte
	generation uint64
	left       int64
	until      time.Time
	pending    map[string]pendingOffer
}

type pendingOffer struct {
	source     [20]byte
	generation uint64
	until      time.Time
}

func newSignalHub(engine SwarmEngine, now func() time.Time) *signalHub {
	ctx, cancel := context.WithCancel(context.Background())
	return &signalHub{engine: engine, now: now, ctx: ctx, cancel: cancel, users: make(map[string]int), swarms: make(map[[20]byte]map[[20]byte]*signalMember)}
}

func (hub *signalHub) open(passkey, user string) *signalSocket {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.ctx.Err() != nil || hub.sockets >= maxSignalConnections || hub.users[user] >= maxUserSockets {
		return nil
	}
	hub.sockets++
	hub.users[user]++
	return &signalSocket{passkey: passkey, user: user, outbound: make(chan map[string]any, 8), members: make(map[[20]byte]*signalMember)}
}

func (hub *signalHub) close(socket *signalSocket) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for _, member := range socket.members {
		hub.remove(member)
	}
	hub.sockets--
	hub.users[socket.user]--
	if hub.users[socket.user] == 0 {
		delete(hub.users, socket.user)
	}
}

// Called with hub.mu held.
func (hub *signalHub) remove(member *signalMember) {
	peers := hub.swarms[member.hash]
	if peers[member.peer] != member {
		return
	}
	delete(peers, member.peer)
	hub.engine.DisconnectWebRTC(member.hash, member.socket.user, member.peer, member.clientKey, hub.now())
	delete(member.socket.members, member.hash)
	if len(peers) == 0 {
		delete(hub.swarms, member.hash)
	}
}

func (hub *signalHub) reserve(socket *signalSocket, hash, peer [20]byte, clientKey string, now time.Time) (*signalMember, string) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if existing := socket.members[hash]; existing != nil {
		if existing.peer != peer || existing.clientKey != clientKey {
			return nil, "peer session changed"
		}
		existing.updating = true
		return existing, ""
	}
	peers := hub.swarms[hash]
	if existing := peers[peer]; existing != nil {
		if existing.updating || existing.until.After(now) {
			return nil, "peer ID already connected"
		}
		hub.remove(existing)
	}
	if len(socket.members) >= maxSocketTorrents {
		for _, member := range socket.members {
			if !member.updating && !member.until.After(now) {
				hub.remove(member)
			}
		}
	}
	if len(peers) >= maxSignalSwarm {
		for _, member := range peers {
			if !member.updating && !member.until.After(now) {
				hub.remove(member)
			}
		}
	}
	if len(socket.members) >= maxSocketTorrents || len(peers) >= maxSignalSwarm {
		return nil, "tracker busy"
	}
	peers = hub.swarms[hash]
	if peers == nil {
		peers = make(map[[20]byte]*signalMember)
		hub.swarms[hash] = peers
	}
	hub.nextMember++
	member := &signalMember{clientKey: clientKey, updating: true, socket: socket, hash: hash, peer: peer, generation: hub.nextMember, pending: make(map[string]pendingOffer)}
	peers[peer] = member
	socket.members[hash] = member
	return member, ""
}

func (handler *Handler) eligible(member *signalMember, access trackerAccess) bool {
	if member == nil || !member.until.After(access.now) || !clientpolicy.Allowed(access.policy, member.peer) {
		return false
	}
	subject, ok := handler.subjects.LookupAdmission(member.socket.passkey)
	return ok && subject.Subject.UserID == member.socket.user && (!subject.Subject.DownloadRestricted || member.left == 0)
}

func (socket *signalSocket) enqueue(message map[string]any) bool {
	select {
	case socket.outbound <- message:
		return true
	default:
		return false
	}
}

func (handler *Handler) relayOffers(member *signalMember, m signalAnnounce, access trackerAccess) {
	hub := handler.signals
	hub.mu.Lock()
	defer hub.mu.Unlock()
	member.left = *m.Left
	member.updating = false
	member.until = access.now.Add(time.Duration(access.policy.AnnounceIntervalSeconds) * 2 * time.Second)
	limit := min(len(m.Offers), access.policy.MaxNumWant, maxRelayOffers)
	if m.NumWant != nil {
		limit = min(limit, *m.NumWant)
	}
	if limit == 0 {
		return
	}
	offered := 0
	for _, target := range hub.swarms[member.hash] {
		if target == member || target.socket == member.socket || !handler.eligible(target, access) {
			continue
		}
		for id, offer := range target.pending {
			if !offer.until.After(access.now) {
				delete(target.pending, id)
			}
		}
		offer := m.Offers[offered]
		if _, duplicate := target.pending[offer.ID]; duplicate || len(target.pending) >= maxPendingAnswers {
			continue
		}
		if target.socket.enqueue(map[string]any{"action": "announce", "info_hash": m.InfoHash, "peer_id": m.PeerID, "offer_id": offer.ID, "offer": offer.Offer}) {
			target.pending[offer.ID] = pendingOffer{member.peer, member.generation, access.now.Add(time.Minute)}
			offered++
			if offered == limit {
				break
			}
		}
	}
}

func (handler *Handler) relayAnswer(socket *signalSocket, hash, peer [20]byte, m signalAnnounce, access trackerAccess) string {
	targetID, ok := webTorrentID(m.ToPeerID)
	if !ok || !m.Answer.valid("answer") || len(m.Offers) > 0 {
		return "invalid answer"
	}
	if _, ok := webTorrentID(m.OfferID); !ok {
		return "invalid answer"
	}
	if _, ok := handler.torrents.LookupAdmission(hash); !ok {
		return "torrent not registered"
	}
	hub := handler.signals
	hub.mu.Lock()
	defer hub.mu.Unlock()
	member := socket.members[hash]
	target := hub.swarms[hash][targetID]
	if !handler.eligible(member, access) || member.peer != peer || !handler.eligible(target, access) {
		return "invalid answer"
	}
	offer, ok := member.pending[m.OfferID]
	if !ok || offer.source != targetID || offer.generation != target.generation || !offer.until.After(access.now) {
		return "invalid answer"
	}
	delete(member.pending, m.OfferID)
	if !target.socket.enqueue(map[string]any{"action": "announce", "info_hash": m.InfoHash, "peer_id": m.PeerID, "offer_id": m.OfferID, "answer": m.Answer}) {
		return "tracker busy"
	}
	return ""
}
