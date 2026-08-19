// Command ygo-server is the track-A PoC: a Go implementation of the
// Cumora document-collaboration WS surface (doc.subscribe / doc.sync /
// doc.update / doc.awareness / doc.unsubscribe) backed by Deln0r/ygo and
// the same document_updates / document_snapshots persistence as
// server/src/documents/rooms.ts.
//
// Scope notes (PoC): no auth/tenant gate (any documentId is accepted),
// single instance (no Redis cross-instance fanout), backpressure caps
// deferred to phase 1/3.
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

	"github.com/cuczhangyi/go-cumora/poc/internal/ygoroom"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	// PoC: any origin accepted (the real server validates CORS + tickets).
	CheckOrigin: func(r *http.Request) bool { return true },
}

var debug bool

// connState mirrors ws.ts AuthedSocket minus auth.
type connState struct {
	ws       *websocket.Conn
	originID string
	writeMu  sync.Mutex
	docSubs  map[string]*ygoroom.Subscriber
}

func main() {
	var (
		addr  = flag.String("addr", ":5182", "listen address")
		dbURL = flag.String("db", envOr("POC_DB_URL", "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"), "postgres DSN")
		dbg   = flag.Bool("debug", false, "verbose doc.update logging")
	)
	flag.Parse()
	debug = *dbg || os.Getenv("POC_DEBUG") == "1"

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, *dbURL)
	if err != nil {
		log.Fatalf("pgxpool: %v", err)
	}
	defer pool.Close()

	mgr := ygoroom.NewManager(pool)
	mgr.Debug = debug
	if err := mgr.EnsureSchema(ctx); err != nil {
		log.Fatalf("ensure schema: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		serveWS(w, r, mgr)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok")
	})

	srv := &http.Server{Addr: *addr, Handler: mux}
	go func() {
		log.Printf("ygo-server listening on %s", *addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func serveWS(w http.ResponseWriter, r *http.Request, mgr *ygoroom.Manager) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("upgrade: %v", err)
		return
	}
	c := &connState{
		ws:       conn,
		originID: newOriginID(),
		docSubs:  make(map[string]*ygoroom.Subscriber),
	}
	log.Printf("ws connected origin=%s", c.originID)
	defer func() {
		for docID, sub := range c.docSubs {
			mgr.Unsubscribe(docID, sub)
		}
		conn.Close()
		log.Printf("ws closed origin=%s", c.originID)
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

// handleFrame replicates ws.ts handleDocFrame for the doc.* frame family
// (auth/tenant checks omitted in PoC).
func (c *connState) handleFrame(ctx context.Context, mgr *ygoroom.Manager, msg map[string]any) {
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
		sub := &ygoroom.Subscriber{
			OriginID: c.originID,
			OnUpdate: func(update []byte, originID string) {
				c.sendJSON(map[string]any{
					"type":       "doc.update",
					"documentId": documentID,
					"updateB64":  b64(update),
					"originId":   originID,
				})
			},
			OnAwareness: func(update []byte, originID string) {
				c.sendJSON(map[string]any{
					"type":       "doc.awareness",
					"documentId": documentID,
					"updateB64":  b64(update),
					"originId":   originID,
				})
			},
		}
		// PoC: ensure the parent row exists so the FK constraint holds.
		if err := mgr.EnsureDocument(ctx, documentID, "poc-company", "poc"); err != nil {
			log.Printf("ensure document %s: %v", documentID, err)
			c.sendJSON(map[string]any{"type": "doc.error", "documentId": documentID, "error": "server error"})
			return
		}
		state, err := mgr.Subscribe(ctx, documentID, sub)
		if err != nil {
			log.Printf("subscribe %s: %v", documentID, err)
			c.sendJSON(map[string]any{"type": "doc.error", "documentId": documentID, "error": "server error"})
			return
		}
		c.docSubs[documentID] = sub
		c.sendJSON(map[string]any{
			"type":       "doc.sync",
			"documentId": documentID,
			"stateB64":   b64(state),
			"originId":   c.originID,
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
		if debug {
			log.Printf("debug: recv doc.update doc=%s origin=%s len=%d", documentID, c.originID, len(update))
		}
		if err := mgr.ApplyLocal(ctx, documentID, ygoroom.Origin{
			OriginID: c.originID,
			AuthorID: c.originID, // PoC: author = socket id (real server: userId)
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

func (c *connState) sendJSON(payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return
	}
	if err := c.ws.WriteMessage(websocket.TextMessage, raw); err != nil {
		// Socket is gone; the read loop will notice and tear down.
		return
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

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
