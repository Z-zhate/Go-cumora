package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/presence"
	"github.com/gorilla/websocket"
)

// TestWSPresenceCoalescesMultipleConnections verifies ws.ts humanConnections
// parity: the per-user Tracker coalesces multiple tabs/devices on the same
// userId. Combined with the unit test in package presence this guarantees
// the 0→1 / 1→0 boundary handling. The status column side effect of
// the boundary flap is covered by presence_test.go's TestTrackerCoalescesHumanConnections.
func TestWSPresenceCoalescesMultipleConnections(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, _, _ := seedRestFixture(t, pool, ctx)

	// Two independent one-shot tickets for the same user (two tabs).
	tickets := []string{"ws-pa-" + companyID, "ws-pb-" + companyID}
	for _, tk := range tickets {
		if _, err := pool.Exec(ctx,
			`INSERT INTO ws_tickets (token_hash,user_id,expires_at) VALUES ($1,$2,NOW()+INTERVAL '60 seconds')`,
			HashToken(tk), userID); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, tk := range tickets {
			_, _ = pool.Exec(ctx, `DELETE FROM ws_tickets WHERE token_hash=$1`, HashToken(tk))
		}
	})

	store := &presence.Store{Pool: pool, Redis: r}
	tracker := presence.NewTracker(store)

	srv := &Server{
		Auth:            &Store{Pool: pool},
		Agent:           &agent.Store{Pool: pool},
		DocRooms:        document.NewManager(pool),
		Presence:        store,
		PresenceTracker: tracker,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	dial := func(tk string) *websocket.Conn {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?t=" + tk
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var hello map[string]any
		if err := conn.ReadJSON(&hello); err != nil {
			t.Fatal(err)
		}
		if hello["type"] != "hello" {
			t.Fatalf("hello frame: %#v", hello)
		}
		return conn
	}

	// 0→1: first connect.
	connA := dial(tickets[0])
	defer connA.Close()
	if got := tracker.Count(userID); got != 1 {
		t.Fatalf("count after first connect: %d, want 1", got)
	}

	// 1→2: second tab opens; Tracker coalesces; no extra Connect/Disconnect.
	connB := dial(tickets[1])
	defer connB.Close()
	if got := tracker.Count(userID); got != 2 {
		t.Fatalf("count after second connect: %d, want 2", got)
	}

	// Close one of two: Tracker decrements to 1.
	_ = connA.Close()
	if !waitFor(2*time.Second, func() bool { return tracker.Count(userID) == 1 }) {
		t.Fatalf("count after first close: %d, want 1", tracker.Count(userID))
	}

	// Close the last one: 1→0 boundary.
	_ = connB.Close()
	if !waitFor(2*time.Second, func() bool { return tracker.Count(userID) == 0 }) {
		t.Fatalf("count after last close: %d, want 0", tracker.Count(userID))
	}
}

// TestWSResetOnBootDemotesStaleAvail verifies presence.Store.ResetOnBoot
// demotes any human participant still flagged 'avail' from a previous
// server run. This is the boot-time counterpart of ws.ts
// resetHumanPresenceOnBoot: without it, a dead replica's status would
// persist until the user reconnects.
func TestWSResetOnBootDemotesStaleAvail(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, _, _ := seedRestFixture(t, pool, ctx)

	// Insert two human participants: one already 'resting', one stale 'avail'.
	resting := "human-rest-" + companyID
	stale := "human-stale-" + companyID
	for _, p := range []string{resting, stale} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
			 VALUES ($1,$2,'human','H','H','#0af','avail')`,
			p, companyID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx,
		`UPDATE participants SET status='resting' WHERE id=$1 AND company_id=$2`,
		resting, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id IN ($1,$2) AND company_id=$3`, resting, stale, companyID)
	})

	store := &presence.Store{Pool: pool, Redis: r}
	demoted, err := store.ResetOnBoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if demoted < 1 {
		t.Fatalf("demoted = %d, want ≥ 1 (stale 'avail')", demoted)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1 AND company_id=$2`, stale, companyID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "resting" {
		t.Fatalf("stale human status: %q, want resting", status)
	}
	// resting one must be untouched.
	if err := pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1 AND company_id=$2`, resting, companyID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "resting" {
		t.Fatalf("resting human status flipped: %q", status)
	}
	// Non-human 'avail' must be untouched (e.g. an agent currently
	// leasing on a live replica). Insert one and run ResetOnBoot again.
	agentID := "agent-stale-" + companyID
	if _, err := pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','A','A','#0af','avail')`,
		agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID)
	})
	if _, err := store.ResetOnBoot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "avail" {
		t.Fatalf("agent human-handler demoted: %q, want avail untouched", status)
	}
}

// waitFor polls cond up to timeout; useful for the read-loop cleanup of a
// gorilla/websocket conn closing asynchronously.
func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}
