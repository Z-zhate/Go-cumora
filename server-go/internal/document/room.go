// Package document replicates the document-collaboration semantics of
// server/src/documents/rooms.ts on top of Deln0r/ygo:
//
//   - one in-memory Y.Doc per opened document while subscribers are attached
//   - append-only update log (document_updates) + periodic snapshot
//     (document_snapshots); cold load = snapshot + tail replay
//   - subscriber fan-out with origin echo suppression
//   - awareness relay (ephemeral, never persisted)
//
// The CRDT engine is ygo; the wire framing (JSON envelopes + b64-wrapped
// binary updates) lives in the caller (cmd/ygo-server).
package document

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Deln0r/ygo"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Origin is the opaque per-transaction marker attached to every applied
// update. It mirrors the { originId, authorId } / { remote: originId } /
// 'hydrate' origins in rooms.ts.
type Origin struct {
	// Remote marks an update that arrived from another instance (or was
	// applied as part of hydration): it is NOT persisted and NOT re-fanned
	// to the cross-instance bus. Local subscribers still receive it.
	Remote bool
	// OriginID identifies the source (socket id, instance id, system tag).
	OriginID string
	// AuthorID is the human/agent id that produced the transaction.
	AuthorID string
}

// Subscriber is a live attach to a room. OnUpdate is called for every
// update applied to the room — local or remote — except the subscriber's
// own echo (OriginID match). OnAwareness is relay-only, never persisted.
type Subscriber struct {
	OriginID    string
	OnUpdate    func(update []byte, originID string)
	OnAwareness func(update []byte, originID string)
}

// Room is one in-memory collaborative document.
type Room struct {
	DocumentID string

	doc *ygo.Doc
	// loaded is closed once cold-load (hydrate) completes and room.doc is
	// usable. Concurrent GetOrCreate callers wait on it instead of
	// touching the room mid-hydration (rooms.ts coalesces on room.loaded).
	loaded chan struct{}

	mu      sync.Mutex
	subs    map[*Subscriber]struct{}
	lastSV  []byte // state vector after the last emitted update event

	updatesSinceSnapshot int
}

// Manager owns all rooms plus the persistence backend.
type Manager struct {
	pool *pgxpool.Pool

	// Debug enables verbose per-apply logging (PoC diagnostics).
	Debug bool

	mu          sync.Mutex
	rooms       map[string]*Room
	evictions   map[string]*time.Timer
	grace       time.Duration
	compactAfter int
}

const (
	// COMPACT_AFTER_UPDATES mirrors rooms.ts: snapshot once this many
	// updates have accumulated since the last snapshot.
	DefaultCompactAfter = 200
	// DefaultGrace mirrors rooms.ts ROOM_GRACE_MS: a room with no
	// subscribers is evicted after this window so flapping reconnects
	// don't churn cold loads.
	DefaultGrace = 60 * time.Second
)

// NewManager builds a Manager over an existing pgx pool.
func NewManager(pool *pgxpool.Pool) *Manager {
	return &Manager{
		pool:         pool,
		rooms:        make(map[string]*Room),
		evictions:    make(map[string]*time.Timer),
		grace:        DefaultGrace,
		compactAfter: DefaultCompactAfter,
	}
}

// newDocState creates the room's Y.Doc and returns it with the 'content'
// top-level types pre-created, mirroring yjsClient.ts (Y.Text 'content')
// and the Tiptap binding (default XmlFragment). Creating them eagerly
// keeps the first client edit from racing the fragment lookup.
func newRoomDoc() *ygo.Doc {
	d := ygo.NewDoc()
	_ = ygo.NewText(d, "content")
	_ = ygo.NewXmlFragment(d, "default")
	return d
}

// GetOrCreate returns the live room for documentID, cold-loading it
// (snapshot + tail replay) on first use. Concurrent callers coalesce on
// the same load.
func (m *Manager) GetOrCreate(ctx context.Context, documentID string) (*Room, error) {
	m.mu.Lock()
	if r, ok := m.rooms[documentID]; ok {
		if t, ok := m.evictions[documentID]; ok {
			t.Stop()
			delete(m.evictions, documentID)
		}
		m.mu.Unlock()
		<-r.loaded // wait for an in-flight cold load (if any)
		return r, nil
	}
	room := &Room{
		DocumentID: documentID,
		subs:       make(map[*Subscriber]struct{}),
		loaded:     make(chan struct{}),
	}
	m.rooms[documentID] = room
	m.mu.Unlock()

	// Cold load: hydrate snapshot + tail, then anchor lastSV so the next
	// update diff is relative to the hydrated state.
	doc := newRoomDoc()
	if err := m.hydrate(ctx, room, doc); err != nil {
		m.mu.Lock()
		delete(m.rooms, documentID)
		m.mu.Unlock()
		return nil, fmt.Errorf("document: hydrate %s: %w", documentID, err)
	}
	room.mu.Lock()
	room.lastSV = ygo.EncodeStateVector(doc)
	room.mu.Unlock()
	room.doc = doc
	close(room.loaded)
	return room, nil
}

// Subscribe attaches sub to the room and returns the full encoded state
// for the initial doc.sync frame. Same contract as rooms.ts subscribe().
func (m *Manager) Subscribe(ctx context.Context, documentID string, sub *Subscriber) (initialState []byte, err error) {
	room, err := m.GetOrCreate(ctx, documentID)
	if err != nil {
		return nil, err
	}
	room.mu.Lock()
	room.subs[sub] = struct{}{}
	doc := room.doc
	room.mu.Unlock()
	return ygo.EncodeStateAsUpdate(doc), nil
}

// Unsubscribe detaches sub; schedules a grace-window eviction when the
// room has no subscribers left.
func (m *Manager) Unsubscribe(documentID string, sub *Subscriber) {
	m.mu.Lock()
	room, ok := m.rooms[documentID]
	if !ok {
		m.mu.Unlock()
		return
	}
	room.mu.Lock()
	delete(room.subs, sub)
	empty := len(room.subs) == 0
	room.mu.Unlock()
	if empty {
		if t, ok := m.evictions[documentID]; ok {
			t.Stop()
		}
		m.evictions[documentID] = time.AfterFunc(m.grace, func() {
			m.evictIfEmpty(documentID)
		})
	}
	m.mu.Unlock()
}

func (m *Manager) evictIfEmpty(documentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	room, ok := m.rooms[documentID]
	if !ok {
		return
	}
	room.mu.Lock()
	empty := len(room.subs) == 0
	room.mu.Unlock()
	if !empty {
		return
	}
	delete(m.rooms, documentID)
	delete(m.evictions, documentID)
}

// ApplyLocal applies a client-produced update, persists it, and fans it
// out to other subscribers. Mirrors rooms.ts applyLocalUpdate: origin is
// a non-remote marker, so the update is written to the log.
func (m *Manager) ApplyLocal(ctx context.Context, documentID string, origin Origin, update []byte) error {
	room, err := m.GetOrCreate(ctx, documentID)
	if err != nil {
		return err
	}
	update, err = room.apply(update, origin)
	if err != nil {
		return err
	}
	if m.Debug {
		fmt.Printf("debug[room %s]: applied len=%d origin=%s\n", documentID, len(update), origin.OriginID)
	}
	// Persist + compaction off the apply path (rooms.ts does the same via
	// fire-and-forget void persistUpdate / maybeCompact). A Manager with a
	// nil pool is in-memory only (unit-test mode).
	if m.pool != nil {
		go func() {
			pctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := m.persistUpdate(pctx, room, origin.AuthorID, update); err != nil {
				// TODO(poC): observability hook; rooms.ts logs and swallows.
				_ = err
			}
			m.maybeCompact(pctx, room)
		}()
	}
	return nil
}

// ApplyRemote applies an update received from another instance: no
// persistence (already persisted there), no cross-instance re-fan, but
// local subscribers still get it. No-op when nobody is listening.
func (m *Manager) ApplyRemote(documentID string, origin Origin, update []byte) {
	m.mu.Lock()
	room, ok := m.rooms[documentID]
	m.mu.Unlock()
	if !ok {
		return
	}
	_, _ = room.apply(update, origin)
}

// BroadcastAwareness relays an awareness update to every subscriber
// except the originator. Ephemeral — never persisted.
func (m *Manager) BroadcastAwareness(documentID string, originID string, update []byte) {
	m.mu.Lock()
	room, ok := m.rooms[documentID]
	m.mu.Unlock()
	if !ok {
		return
	}
	room.mu.Lock()
	subs := make([]*Subscriber, 0, len(room.subs))
	for s := range room.subs {
		subs = append(subs, s)
	}
	room.mu.Unlock()
	for _, s := range subs {
		if s.OriginID == originID {
			continue
		}
		if s.OnAwareness != nil {
			s.OnAwareness(update, originID)
		}
	}
}

// apply runs the update through the room doc and computes the wire
// update event relative to the previous event boundary (the equivalent
// of yjs's per-transaction update event). Returns the emitted bytes.
func (r *Room) apply(update []byte, origin Origin) ([]byte, error) {
	if err := ygo.ApplyUpdate(r.doc, update); err != nil {
		return nil, fmt.Errorf("document: apply update: %w", err)
	}
	// Diff since the last event boundary. Serialized under r.mu so two
	// concurrent applies each get a disjoint slice of the log.
	r.mu.Lock()
	defer r.mu.Unlock()
	diff, err := ygo.EncodeDiff(r.doc, r.lastSV)
	if err != nil {
		return nil, fmt.Errorf("document: encode diff: %w", err)
	}
	r.lastSV = ygo.EncodeStateVector(r.doc)
	if origin.OriginID != "" {
		subs := make([]*Subscriber, 0, len(r.subs))
		for s := range r.subs {
			subs = append(subs, s)
		}
		for _, s := range subs {
			if s.OriginID == origin.OriginID {
				continue
			}
			if s.OnUpdate != nil {
				s.OnUpdate(diff, origin.OriginID)
			}
		}
	}
	return diff, nil
}

// ReadText renders the document's default XmlFragment as plain text
// (rooms.ts readDocumentText parity: block-per-line, elements flattened
// through their inline text). Tenant checks happen at the call site.
func (m *Manager) ReadText(ctx context.Context, documentID string) string {
	room, err := m.GetOrCreate(ctx, documentID)
	if err != nil {
		return ""
	}
	room.mu.Lock()
	d := room.doc
	room.mu.Unlock()

	frag := ygo.NewXmlFragment(d, "default")
	var b strings.Builder
	frag.Range(func(idx uint64, child any) bool {
		switch el := child.(type) {
		case *ygo.XmlElement:
			if s := inlineText(el); s != "" {
				b.WriteString(s)
			}
			b.WriteString("\n")
		case *ygo.XmlText:
			if s := el.String(); s != "" {
				b.WriteString(s)
				b.WriteString("\n")
			}
		}
		return true
	})
	return strings.TrimRight(b.String(), "\n")
}
