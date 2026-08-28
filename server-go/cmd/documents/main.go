// Command documents serves the collaborative-document WS surface
// (server/src/ws.ts handleDocFrame + documents/rooms.ts parity): the
// doc.subscribe/sync/update/awareness/unsubscribe frame protocol over
// the ygo CRDT engine, with the 2MB/8MB send backpressure caps.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	wsMaxBufferedBytes       = 2 * 1024 * 1024 // stop sending above this
	wsTerminateBufferedBytes = 8 * 1024 * 1024 // disconnect above this
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	// Phase-3 PoC: any origin accepted; auth lands with the REST surface.
	CheckOrigin: func(r *http.Request) bool { return true },
}

// connState tracks one socket: origin id + active doc subscriptions,
// plus an approximate outbound buffered-bytes gauge for backpressure.
type connState struct {
	ws       *websocket.Conn
	originID string
	writeMu  sync.Mutex
	buffered int64
	docSubs  map[string]*document.Subscriber
}

func (c *connState) sendJSON(payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	size := int64(len(raw))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// Backpressure caps (ws.ts parity): above MAX stop sending (let it
	// drain); above TERMINATE kill the socket so it reconnects + re-syncs.
	if c.buffered > wsTerminateBufferedBytes {
		_ = c.ws.Close()
		return
	}
	if c.buffered > wsMaxBufferedBytes {
		return // drop — the client re-syncs via doc.sync on reconnect
	}
	c.buffered += size
	defer func() { c.buffered -= size }() // gorilla flushes synchronously here
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := c.ws.WriteMessage(websocket.TextMessage, raw); err != nil {
		_ = c.ws.Close()
	}
}

func main() {
	var (
		addr  = flag.String("addr", ":5183", "listen address")
		dbURL = flag.String("db", envOr("MIGRATE_DATABASE_URL", "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"), "postgres DSN")
	)
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, *dbURL)
	if err != nil {
		log.Fatalf("pgxpool: %v", err)
	}
	defer pool.Close()

	mgr := document.NewManager(pool)
	if err := mgr.EnsureSchema(ctx); err != nil {
		log.Fatalf("ensure schema: %v", err)
	}

	srv := &http.Server{Addr: *addr, Handler: httpHandler(mgr)}
	go func() {
		log.Printf("documents listening on %s", *addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func httpHandler(mgr *document.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		serveWS(w, r, mgr)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok")
	})
	return mux
}

func serveWS(w http.ResponseWriter, r *http.Request, mgr *document.Manager) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("upgrade: %v", err)
		return
	}
	c := &connState{ws: conn, originID: newOriginID(), docSubs: make(map[string]*document.Subscriber)}
	log.Printf("ws connected origin=%s", c.originID)
	defer func() {
		for docID, sub := range c.docSubs {
			mgr.Unsubscribe(docID, sub)
		}
		conn.Close()
	}()

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var msg map[string]any
		if err := json.Unmarshal(raw, &msg); err != nil {
			c.sendJSON(map[string]any{"type": "doc.error", "error": "invalid json"})
			continue
		}
		c.handleFrame(r.Context(), mgr, msg)
	}
}

// handleFrame replicates ws.ts handleDocFrame (auth/tenant omitted in
// the phase-3 PoC — the real server gates via session + docCompanyFor).
func (c *connState) handleFrame(ctx context.Context, mgr *document.Manager, msg map[string]any) {
	typ, _ := msg["type"].(string)
	documentID, _ := msg["documentId"].(string)
	if documentID == "" {
		return
	}

	switch typ {
	case "doc.subscribe":
		if _, ok := c.docSubs[documentID]; ok {
			return // idempotent per socket
		}
		sub := &document.Subscriber{
			OriginID: c.originID,
			OnUpdate: func(update []byte, originID string) {
				c.sendJSON(map[string]any{
					"type": "doc.update", "documentId": documentID,
					"updateB64": b64(update), "originId": originID,
				})
			},
			OnAwareness: func(update []byte, originID string) {
				c.sendJSON(map[string]any{
					"type": "doc.awareness", "documentId": documentID,
					"updateB64": b64(update), "originId": originID,
				})
			},
		}
		if err := mgr.EnsureDocument(ctx, documentID, "poc-company", "poc"); err != nil {
			c.sendJSON(map[string]any{"type": "doc.error", "documentId": documentID, "error": "server error"})
			return
		}
		state, err := mgr.Subscribe(ctx, documentID, sub)
		if err != nil {
			c.sendJSON(map[string]any{"type": "doc.error", "documentId": documentID, "error": "server error"})
			return
		}
		c.docSubs[documentID] = sub
		c.sendJSON(map[string]any{
			"type": "doc.sync", "documentId": documentID,
			"stateB64": b64(state), "originId": c.originID,
		})

	case "doc.unsubscribe":
		sub, ok := c.docSubs[documentID]
		if !ok {
			return
		}
		mgr.Unsubscribe(documentID, sub)
		delete(c.docSubs, documentID)

	case "doc.update":
		if _, ok := c.docSubs[documentID]; !ok {
			return // must subscribe first
		}
		updateB64, _ := msg["updateB64"].(string)
		if updateB64 == "" {
			return
		}
		update, err := unb64(updateB64)
		if err != nil {
			return
		}
		if err := mgr.ApplyLocal(ctx, documentID, document.Origin{
			OriginID: c.originID,
			AuthorID: c.originID, // phase-3 PoC: author = socket id
		}, update); err != nil {
			log.Printf("apply local %s: %v", documentID, err)
		}

	case "doc.awareness":
		if _, ok := c.docSubs[documentID]; !ok {
			return
		}
		updateB64, _ := msg["updateB64"].(string)
		if updateB64 == "" {
			return
		}
		update, err := unb64(updateB64)
		if err != nil {
			return
		}
		mgr.BroadcastAwareness(documentID, c.originID, update)
	}
}

func newOriginID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("origin-%d", time.Now().UnixNano())
	}
	return "origin-" + hex.EncodeToString(b[:])
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func unb64(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
