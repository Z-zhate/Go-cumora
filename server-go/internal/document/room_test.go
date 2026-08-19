package document

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Deln0r/ygo"
)

// newTestManager returns a Manager with no DB (persistence paths are
// exercised by the integration run; these tests cover the in-process
// CRDT semantics that don't touch the pool).
func newTestManager() *Manager {
	return &Manager{
		rooms:        make(map[string]*Room),
		evictions:    make(map[string]*time.Timer),
		grace:        50 * time.Millisecond,
		compactAfter: DefaultCompactAfter,
	}
}

// testRoom builds a fully-loaded room (loaded channel closed) and
// registers it in the manager, mirroring the post-hydration state.
func testRoom(m *Manager, docID string) *Room {
	loaded := make(chan struct{})
	close(loaded)
	r := &Room{DocumentID: docID, doc: newRoomDoc(), subs: make(map[*Subscriber]struct{}), loaded: loaded}
	r.lastSV = ygo.EncodeStateVector(r.doc)
	m.rooms[docID] = r
	return r
}

// TestEchoSuppressionAndFanout verifies that an update applied with
// origin A is delivered to subscriber B but NOT echoed back to A.
func TestEchoSuppressionAndFanout(t *testing.T) {
	m := newTestManager()
	ctx := context.Background()

	docID := "doc-1"
	room := testRoom(m, docID)

	var mu sync.Mutex
	var updatesA, updatesB []string
	subA := &Subscriber{OriginID: "A", OnUpdate: func(u []byte, o string) { mu.Lock(); updatesA = append(updatesA, string(u)); mu.Unlock() }}
	subB := &Subscriber{OriginID: "B", OnUpdate: func(u []byte, o string) { mu.Lock(); updatesB = append(updatesB, string(u)); mu.Unlock() }}

	room.mu.Lock()
	room.subs[subA] = struct{}{}
	room.subs[subB] = struct{}{}
	room.lastSV = ygo.EncodeStateVector(room.doc)
	room.mu.Unlock()

	// Client A inserts text.
	originA := Origin{OriginID: "A", AuthorID: "user-a"}
	update := localTextUpdate(t, room.doc, "hello from A")
	if err := m.ApplyLocal(ctx, docID, originA, update); err != nil {
		t.Fatalf("apply local: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(updatesA) != 0 {
		t.Fatalf("echo suppression failed: A received %d updates", len(updatesA))
	}
	if len(updatesB) != 1 {
		t.Fatalf("fanout failed: B received %d updates, want 1", len(updatesB))
	}
}

// TestConvergenceAcrossSubscribers verifies that two clients editing the
// same doc converge: applying each side's updates to the room doc yields
// a state containing both edits.
func TestConvergenceAcrossSubscribers(t *testing.T) {
	m := newTestManager()
	ctx := context.Background()

	docID := "doc-conv"
	room := testRoom(m, docID)

	// A and B edit concurrently.
	updA := localTextUpdate(t, room.doc, "AAAA")
	updB := localTextUpdate(t, room.doc, "BBBB")

	if err := m.ApplyLocal(ctx, docID, Origin{OriginID: "A", AuthorID: "a"}, updA); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyLocal(ctx, docID, Origin{OriginID: "B", AuthorID: "b"}, updB); err != nil {
		t.Fatal(err)
	}

	txt := ygo.NewText(room.doc, "content")
	got := txt.String()
	if len(got) != 8 {
		t.Fatalf("expected 8 chars after concurrent edits, got %q", got)
	}
}

// TestGraceEviction verifies an empty room is evicted after the grace
// window and recreated (with the same document state preserved via
// caller-side persistence — here we only check map lifecycle).
func TestGraceEviction(t *testing.T) {
	m := newTestManager()
	docID := "doc-grace"
	room := testRoom(m, docID)

	sub := &Subscriber{OriginID: "X"}
	m.Unsubscribe(docID, sub) // no-op when not subscribed, but arms nothing
	room.mu.Lock()
	room.subs[sub] = struct{}{}
	room.mu.Unlock()
	m.Unsubscribe(docID, sub)

	time.Sleep(120 * time.Millisecond)
	m.mu.Lock()
	_, stillThere := m.rooms[docID]
	m.mu.Unlock()
	if stillThere {
		t.Fatal("room should have been evicted after grace window")
	}
}

// localTextUpdate builds a yjs update from a local edit transaction on a
// throwaway doc, then applies it — simulating one client's update bytes.
func localTextUpdate(t *testing.T, roomDoc *ygo.Doc, text string) []byte {
	t.Helper()
	src := ygo.NewDoc()
	txt := ygo.NewText(src, "content")
	txn := src.WriteTxn()
	txt.Insert(txn, 0, text)
	txn.Commit()
	return ygo.EncodeStateAsUpdate(src)
}
