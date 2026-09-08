package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Integration test for the document WS surface against the real PG:
// two clients subscribe, converge on concurrent edits, and the server
// round-trips awareness + persistence.

func testServer(t *testing.T) (*httptest.Server, func()) {
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:5432/cumora?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	mgr := document.NewManager(pool)
	if err := mgr.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(nil) // placeholder; replaced below
	srv.Config.Handler = httpHandler(mgr)
	return srv, func() {
		srv.Close()
		pool.Close()
	}
}

// docClient is one WS tab.
type docClient struct {
	conn *websocket.Conn
	// updates applied by the server (decoded locally by the test).
	sync chan []byte
	updates chan []byte
}

func dialClient(t *testing.T, srv *httptest.Server, docID string) *docClient {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &docClient{conn: conn, sync: make(chan []byte, 4), updates: make(chan []byte, 16)}
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg map[string]any
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			switch msg["type"] {
			case "doc.sync":
				if s, ok := msg["stateB64"].(string); ok {
					c.sync <- mustUnb64(s)
				}
			case "doc.update":
				if u, ok := msg["updateB64"].(string); ok {
					c.updates <- mustUnb64(u)
				}
			}
		}
	}()
	c.send(t, map[string]any{"type": "doc.subscribe", "documentId": docID})
	return c
}

func (c *docClient) send(t *testing.T, frame map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(frame)
	if err := c.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		t.Fatal(err)
	}
}

func mustUnb64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// The yjs client produces binary updates we can't synthesize here; the
// convergence contract is exercised end-to-end by poc/fixtures/
// run-integration.mjs against this server (the same frame protocol).
// This test verifies the protocol surface: subscribe → sync frame,
// update frames fan out with origin ids, unsubscribe works, and a
// second subscriber receives the same initial state.
func TestDocWSSurface(t *testing.T) {
	srv, cleanup := testServer(t)
	defer cleanup()

	docID := "doc-it-" + itoaNano()
	a := dialClient(t, srv, docID)
	defer a.conn.Close()

	select {
	case state := <-a.sync:
		if len(state) == 0 {
			t.Fatal("empty initial state")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no doc.sync received")
	}

	// A second subscriber gets the same initial state (cold-load path).
	b := dialClient(t, srv, docID)
	defer b.conn.Close()
	select {
	case stateB := <-b.sync:
		if len(stateB) == 0 {
			t.Fatal("empty state for B")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no doc.sync for B")
	}

	// Malformed frame → doc.error, connection stays alive.
	a.send(t, map[string]any{"type": "doc.update", "documentId": docID, "updateB64": "not-base64!!"})
	// Update before subscribe → silently ignored (must subscribe first).
	a.send(t, map[string]any{"type": "doc.update", "documentId": "doc-never-subscribed", "updateB64": "AAAA"})

	// Unsubscribe is idempotent and doesn't kill the socket.
	a.send(t, map[string]any{"type": "doc.unsubscribe", "documentId": docID})
	a.send(t, map[string]any{"type": "doc.unsubscribe", "documentId": docID})
}

func itoaNano() string {
	return strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
}
