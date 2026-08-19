// Package api — WebSocket surface (/ws) for the main app.
//
// This is the user-facing WS (not the document CRDT path at
// cmd/documents). Parity with server/src/ws.ts:
//
//   - CONNECT: ?t=<ws-ticket> one-shot, 60s, DELETE+RETURN → userId,
//     scoped by originId, hello { instanceId, ts } on open.
//   - HEARTBEAT: server ping loop + pong liveness (ws.ts §536-537).
//   - BROADCAST: 16 channels fan out company-scoped to every open
//     connection; cross-company events filtered via the client's
//     company set (loaded on connect, like ws.ts loadMemberships).
//   - BACKPRESSURE: 2 MiB buffered-bytes soft drop, 8 MiB terminate
//     (ws.ts WS_MAX_BUFFERED_BYTES / WS_TERMINATE_BUFFERED_BYTES).
//
// The document CRDT surface is intentionally NOT merged — ygo's
// tick + backpressure model is different from the REST fan-out path;
// they share the same /ws URL but doc frames (doc.subscribe etc.)
// are dispatched separately so cmd/documents can keep serving its
// isolated test harness. This file reuses presence.Tracker for the
// 0→1/1→0 human-presence flaps and infra.Redis for the 16-channel
// bus:
//
//	CH_MESSAGE_NEW cumora:msg.new
//	CH_MESSAGE_DELTA cumora:msg.delta
//	CH_CONVO_UPDATED cumora:convo.updated
//	CH_REACTIONS cumora:reactions
//	CH_TYPING cumora:typing
//	CH_GROUP_PULLED cumora:group.pulled
//	CH_STATUS cumora:status
//	CH_POLLS cumora:polls
//	CH_CONVENE cumora:convene
//	CH_BOARDS cumora:boards
//	CH_CALENDAR_EVENTS cumora:calendar.events
//	CH_CALENDAR_REMINDER cumora:calendar.reminder
//	CH_DOCS cumora:docs
//	CH_DOC_UPDATE cumora:doc.update
//	CH_DOC_AWARENESS cumora:doc.awareness
//	CH_DOC_MENTION cumora:doc.mention
package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/presence"
	"github.com/gorilla/websocket"
)

const (
	wsMaxBufferedBytes  = 2 * 1024 * 1024
	wsTerminateBuffered = 8 * 1024 * 1024
	wsTicketTTL         = 60 * time.Second
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// wsClient is one open main-WS connection.
type wsClient struct {
	ws        *websocket.Conn
	userID    string
	originID  string
	companies map[string]bool
	isAlive   bool
	buffered  int64
	mu        sync.Mutex
	docMu     sync.Mutex
	docSubs   map[string]*document.Subscriber
}

func (c *wsClient) sendJSON(v any) {
	raw, _ := json.Marshal(v)
	n := int64(len(raw))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.buffered > wsTerminateBuffered {
		_ = c.ws.Close()
		return
	}
	if c.buffered > wsMaxBufferedBytes {
		return
	}
	c.buffered += n
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = c.ws.WriteMessage(websocket.TextMessage, raw)
	c.buffered -= n
}

// WSHub owns the mux-level /ws fan-out.

func (c *wsClient) hasDoc(documentID string) bool {
	c.docMu.Lock()
	defer c.docMu.Unlock()
	_, ok := c.docSubs[documentID]
	return ok
}

func (c *wsClient) setDocSub(documentID string, sub *document.Subscriber) {
	c.docMu.Lock()
	defer c.docMu.Unlock()
	c.docSubs[documentID] = sub
}

func (c *wsClient) deleteDocSub(documentID string) *document.Subscriber {
	c.docMu.Lock()
	defer c.docMu.Unlock()
	sub := c.docSubs[documentID]
	delete(c.docSubs, documentID)
	return sub
}
func (c *wsClient) allDocSubs() map[string]*document.Subscriber {
	c.docMu.Lock()
	defer c.docMu.Unlock()
	out := make(map[string]*document.Subscriber, len(c.docSubs))
	for id, sub := range c.docSubs {
		out[id] = sub
	}
	return out
}

func (s *Server) docCompanyFor(ctx context.Context, documentID, userID string) (string, bool) {
	var companyID string
	err := s.Auth.Pool.QueryRow(ctx, `
		SELECT d.company_id
		  FROM documents d
		  JOIN company_members m ON m.company_id = d.company_id AND m.user_id = $2
		 WHERE d.id = $1 LIMIT 1`, documentID, userID).Scan(&companyID)
	return companyID, err == nil
}

func (s *Server) handleDocFrame(ctx context.Context, c *wsClient, msg map[string]any) {
	typ, _ := msg["type"].(string)
	documentID, _ := msg["documentId"].(string)
	if s.DocRooms == nil || documentID == "" {
		return
	}
	if typ == "doc.subscribe" {
		if c.hasDoc(documentID) {
			return
		}
		if _, ok := s.docCompanyFor(ctx, documentID, c.userID); !ok {
			c.sendJSON(map[string]any{"type": "doc.error", "documentId": documentID, "error": "not found"})
			return
		}
		sub := &document.Subscriber{
			OriginID: c.originID,
			OnUpdate: func(update []byte, originID string) {
				c.sendJSON(map[string]any{"type": "doc.update", "documentId": documentID, "updateB64": base64.StdEncoding.EncodeToString(update), "originId": originID})
			},
			OnAwareness: func(update []byte, originID string) {
				c.sendJSON(map[string]any{"type": "doc.awareness", "documentId": documentID, "updateB64": base64.StdEncoding.EncodeToString(update), "originId": originID})
			},
		}
		state, err := s.DocRooms.Subscribe(ctx, documentID, sub)
		if err != nil {
			c.sendJSON(map[string]any{"type": "doc.error", "documentId": documentID, "error": "server error"})
			return
		}
		c.setDocSub(documentID, sub)
		c.sendJSON(map[string]any{"type": "doc.sync", "documentId": documentID, "stateB64": base64.StdEncoding.EncodeToString(state), "originId": c.originID})
		return
	}
	if typ == "doc.unsubscribe" {
		if sub := c.deleteDocSub(documentID); sub != nil {
			s.DocRooms.Unsubscribe(documentID, sub)
		}
		return
	}
	if typ == "doc.update" || typ == "doc.awareness" {
		if !c.hasDoc(documentID) {
			return
		}
		encoded, _ := msg["updateB64"].(string)
		update, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(update) == 0 {
			return
		}
		if _, ok := s.docCompanyFor(ctx, documentID, c.userID); !ok {
			return
		}
		if typ == "doc.update" {
			_ = s.DocRooms.ApplyLocal(ctx, documentID, document.Origin{OriginID: c.originID, AuthorID: c.userID}, update)
		} else {
			s.DocRooms.BroadcastAwareness(documentID, c.originID, update)
		}
	}
}

type WSHub struct {
	mgr *presence.Tracker
	db  interface {
		Exec(context.Context, string, ...any) (interface{ RowsAffected() int64 }, error)
		QueryRow(context.Context, string, ...any) interface{ Scan(...any) error }
	}
}

func shortWSTicket() string { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }

// consumeWsTicket atomically DELETEs an unexpired one-shot ticket.
// It mirrors server/src/auth.ts consumeWsTicket exactly.
func consumeWsTicket(ctx context.Context, s *Server, ticket string) (string, bool) {
	var userID string
	err := s.Auth.Pool.QueryRow(ctx,
		`DELETE FROM ws_tickets WHERE token_hash=$1 AND expires_at>NOW() AND used_at IS NULL RETURNING user_id`,
		HashToken(ticket)).Scan(&userID)
	if err != nil {
		return "", false
	}
	return userID, true
}

func loadCompanies(ctx context.Context, s *Server, userID string) map[string]bool {
	out := map[string]bool{}
	rows, err := s.Auth.Pool.Query(ctx, `SELECT company_id FROM company_members WHERE user_id=$1`, userID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil {
			out[c] = true
		}
	}
	return out
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	t := r.URL.Query().Get("t")
	if t == "" {
		http.Error(w, "missing ws ticket", http.StatusUnauthorized)
		return
	}
	userID, ok := consumeWsTicket(r.Context(), s, t)
	if !ok {
		http.Error(w, "invalid ws ticket", http.StatusUnauthorized)
		return
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	companies := loadCompanies(r.Context(), s, userID)
	originID := shortWSTicket() + shortWSTicket()
	client := &wsClient{ws: conn, userID: userID, originID: originID, companies: companies, isAlive: true, docSubs: make(map[string]*document.Subscriber)}

	instanceID := os.Getenv("INSTANCE_ID")
	if instanceID == "" {
		instanceID = "go-1"
	}
	client.sendJSON(map[string]any{"type": "hello", "instanceId": instanceID, "ts": time.Now().UnixMilli()})

	// Presence 0→1 flap.
	if s.Presence != nil {
		_ = s.Presence.SetStatus(r.Context(), userID, "avail")
	}

	conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		client.isAlive = true
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})

	// Heartbeat: ping every 30s; missed pong → close.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for range t.C {
			if !client.isAlive {
				_ = conn.Close()
				return
			}
			client.isAlive = false
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}()

	// Subscribe all 16 channels and fan out company-scoped events.
	if s.Redis != nil {
		sub := s.Redis.Subscribe(r.Context(),
			"cumora:msg.new", "cumora:msg.delta", "cumora:convo.updated",
			"cumora:reactions", "cumora:typing", "cumora:group.pulled",
			"cumora:status", "cumora:polls", "cumora:convene",
			"cumora:boards", "cumora:calendar.events", "cumora:calendar.reminder",
			"cumora:docs", "cumora:doc.update", "cumora:doc.awareness", "cumora:doc.mention",
		)
		defer sub.Close()
		ch := sub.Channel()
		go func() {
			for msg := range ch {
				var ev map[string]any
				if err := json.Unmarshal([]byte(msg.Payload), &ev); err == nil {
					if cid, ok := ev["companyId"].(string); ok && cid != "" && !client.companies[cid] {
						continue
					}
					if s.DocRooms != nil && (msg.Channel == "cumora:doc.update" || msg.Channel == "cumora:doc.awareness") {
						docID, _ := ev["documentId"].(string)
						origin, _ := ev["originId"].(string)
						encoded, _ := ev["updateB64"].(string)
						if docID != "" && encoded != "" {
							if update, decErr := base64.StdEncoding.DecodeString(encoded); decErr == nil {
								if msg.Channel == "cumora:doc.update" {
									s.DocRooms.ApplyRemote(docID, document.Origin{Remote: true, OriginID: origin, AuthorID: origin}, update)
								} else {
									s.DocRooms.BroadcastAwareness(docID, origin, update)
								}
								continue
							}
						}
					}
				}
				client.sendJSON(json.RawMessage(msg.Payload))
			}
		}()
	}

	// Main WS owns the CRDT frames when a document manager is configured.
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var msg map[string]any
		if json.Unmarshal(raw, &msg) == nil {
			s.handleDocFrame(r.Context(), client, msg)
		}
	}
	for docID, sub := range client.allDocSubs() {
		if s.DocRooms != nil {
			s.DocRooms.Unsubscribe(docID, sub)
		}
	}
	if s.Presence != nil {
		_ = s.Presence.SetStatus(context.Background(), userID, "resting")
	}
	_ = conn.Close()
}
