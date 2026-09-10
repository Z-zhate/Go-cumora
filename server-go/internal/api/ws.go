// Package api — WebSocket surface (/ws) for the main app.
//
// Parity with server/src/ws.ts:
//
//   - CONNECT: ?t=<ws-ticket> one-shot, 60s, DELETE+RETURN → userId,
//     scoped by originId, hello { instanceId, ts } on open.
//   - HEARTBEAT: server ping loop + pong liveness (ws.ts §536-537).
//   - BROADCAST: 16 channels fan out company-scoped to every open
//     connection; cross-company events filtered via the client's
//     company set (loaded on connect, like ws.ts loadMemberships).
//   - BACKPRESSURE: 2 MiB buffered-bytes soft drop, 8 MiB terminate.
//   - PRESENCE: per-user connection counter (presence.Tracker) coalesces
//     multiple tabs/devices; 0→1 flips participant to 'avail', 1→0 to
//     'resting' (ws.ts humanConnections Map parity).
package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/presence"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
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
		return
	}
	if typ == "doc.mention.notify" {
		rawIDs, _ := msg["mentionedIds"].([]any)
		requested := make([]string, 0, len(rawIDs))
		for _, v := range rawIDs {
			if s2, ok := v.(string); ok && s2 != "" {
				requested = append(requested, s2)
			}
		}
		if len(requested) == 0 {
			return
		}
		companyID, ok := s.docCompanyFor(ctx, documentID, c.userID)
		if !ok {
			return
		}
		s.processDocMention(ctx, documentID, companyID, c.userID, requested)
		return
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

	// Presence 0→1 flap (Tracker coalesces multiple tabs/devices on the
	// same userId; only the very first open connection flips the
	// participant to 'avail'; the last close flips to 'resting'). Use
	// context.Background because r.Context() can be cancelled once the
	// http server hijacks the connection — the status flip must outlive
	// the request lifecycle.
	if s.PresenceTracker != nil && s.PresenceTracker.Connect(userID) && s.Presence != nil {
		if err := s.Presence.SetStatus(context.Background(), userID, "avail"); err != nil {
			fmt.Fprintf(os.Stderr, "[ws] setStatus(avail) for %s: %v\n", userID, err)
		}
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
				if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
					continue
				}
				cid, ok := ev["companyId"].(string)
				if !ok || cid == "" || !client.companies[cid] {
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
				client.sendJSON(json.RawMessage(msg.Payload))
			}
		}()
	}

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
	// 1→0 flap: only when this connection was the last open one for the
	// user (Tracker.Count(userID) already decremented in Disconnect).
	if s.PresenceTracker != nil && s.PresenceTracker.Disconnect(userID) && s.Presence != nil {
		if err := s.Presence.SetStatus(context.Background(), userID, "resting"); err != nil {
			fmt.Fprintf(os.Stderr, "[ws] setStatus(resting) for %s: %v\n", userID, err)
		}
	}
	_ = conn.Close()
}

type participantRow struct {
	id   string
	kind string
	name string
}

// processDocMention persists + fans out @-mentions inside a doc
// (ws.ts processDocMention parity). Filters the caller-supplied list
// against tenant membership, dedups against the most recent mention-row
// for the same (doc, mentioner, mentioned) tuple within 60s, writes an
// agent_log breadcrumb for mentioned agents, and posts a real text
// message so the mailbox scheduler wakes the agent with the doc id
// verbatim in the body.
func (s *Server) processDocMention(ctx context.Context, documentID, companyID, mentionerID string, requestedIDs []string) {
	if s.Auth == nil || s.Auth.Pool == nil {
		return
	}
	pool := s.Auth.Pool

	// Resolve mentioned ids that actually belong to this tenant.
	var valid []participantRow
	rows, err := pool.Query(ctx, `
		SELECT id, kind, COALESCE(name, id) FROM participants
		 WHERE company_id = $1 AND id = ANY($2::text[])`, companyID, requestedIDs)
	if err != nil {
		return
	}
	for rows.Next() {
		var p participantRow
		if err := rows.Scan(&p.id, &p.kind, &p.name); err == nil {
			valid = append(valid, p)
		}
	}
	rows.Close()
	if len(valid) == 0 {
		return
	}

	// Doc metadata: title + pinned conversation.
	var documentTitle string
	var pinnedConvo *string
	var docConvoID any
	if err := pool.QueryRow(ctx,
		`SELECT title, conversation_id FROM documents WHERE id=$1 AND company_id=$2`,
		documentID, companyID).Scan(&documentTitle, &docConvoID); err != nil {
		return
	}
	if cid, ok := docConvoID.(string); ok && cid != "" {
		pinnedConvo = &cid
	}

	mentionerName := s.resolveDisplayName(ctx, mentionerID, companyID)

	fresh := 0
	for _, p := range valid {
		var recentID string
		err := pool.QueryRow(ctx, `
			SELECT id FROM document_mentions
			 WHERE document_id=$1 AND mentioner_id=$2 AND mentioned_id=$3
			   AND created_at > NOW() - INTERVAL '60 seconds' LIMIT 1`,
			documentID, mentionerID, p.id).Scan(&recentID)
		if err == nil {
			continue // dedup hit — editor per-keystroke chatter
		}
		fresh++
		_, _ = pool.Exec(ctx, `
			INSERT INTO document_mentions (id, document_id, company_id, mentioner_id, mentioned_id)
			VALUES ($1,$2,$3,$4,$5)`,
			"dm-"+shortWSTicket(), documentID, companyID, mentionerID, p.id)

		if p.kind != "agent" {
			continue
		}
		// agent_log breadcrumb (surfaces in `cumora log`).
		_, _ = pool.Exec(ctx, `
			INSERT INTO agent_log (id, agent_id, company_id, kind, body, ref)
			VALUES ($1,$2,$3,'doc_mention',$4,$5::jsonb)`,
			"log-"+shortWSTicket(), p.id, companyID,
			fmt.Sprintf("%s @-mentioned you in doc %q", mentionerName, documentTitle),
			fmt.Sprintf(`{"documentId":%q,"mentionerId":%q}`, documentID, mentionerID))

		s.postDocMentionWake(ctx, pool, docMentionWake{
			CompanyID: companyID, MentionerID: mentionerID, MentionerName: mentionerName,
			AgentID: p.id, AgentName: p.name, DocumentID: documentID,
			DocumentTitle: documentTitle, PinnedConversationID: pinnedConvo,
		})
	}
	if fresh == 0 {
		return
	}

	// Broadcast to company WS clients.
	_ = s.Redis.Publish(ctx, "cumora:docs", mustJSON(map[string]any{
		"type": "doc.mention", "companyId": companyID, "documentId": documentID,
		"documentTitle": documentTitle, "mentionerId": mentionerID,
		"mentionerName": mentionerName, "mentionedIds": validIDs(valid),
	}))
}

func validIDs(rows []participantRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.id)
	}
	return out
}

type docMentionWake struct {
	CompanyID            string
	MentionerID          string
	MentionerName        string
	AgentID              string
	AgentName            string
	DocumentID           string
	DocumentTitle        string
	PinnedConversationID *string
}

// postDocMentionWake posts a text message authored by the mentioner into
// (1) the pinned convo if both are members, else (2) the existing DM,
// else (3) a fresh DM — then publishes message.new on the wake bus so the
// scheduler wakes the agent with the doc id verbatim in the body.
func (s *Server) postDocMentionWake(ctx context.Context, pool *pgxpool.Pool, w docMentionWake) {
	conversationID := ""

	// 1) Pinned convo if both mentioner + agent are members.
	if w.PinnedConversationID != nil {
		var members []string
		if err := pool.QueryRow(ctx,
			`SELECT members FROM conversations WHERE id=$1 AND company_id=$2`,
			*w.PinnedConversationID, w.CompanyID).Scan(&members); err == nil {
			has := func(id string) bool {
				for _, m := range members {
					if m == id {
						return true
					}
				}
				return false
			}
			if has(w.MentionerID) && has(w.AgentID) {
				conversationID = *w.PinnedConversationID
			}
		}
	}

	// 2) Existing 2-member direct convo, else fresh — serialized per pair
	// with an advisory lock: two concurrent mentions raced check-then-
	// insert here and minted duplicate DMs.
	if conversationID == "" {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return
		}
		lo, hi := w.MentionerID, w.AgentID
		if hi < lo {
			lo, hi = hi, lo
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`,
			w.CompanyID+":"+lo, hi); err != nil {
			tx.Rollback(ctx)
			return
		}
		var id string
		if err := tx.QueryRow(ctx, `
			SELECT id FROM conversations
			 WHERE kind='direct' AND company_id=$3
			   AND members @> to_jsonb(ARRAY[$1::text]) AND members @> to_jsonb(ARRAY[$2::text])
			   AND jsonb_array_length(members) = 2
			 ORDER BY updated_at DESC LIMIT 1`,
			w.MentionerID, w.AgentID, w.CompanyID).Scan(&id); err == nil {
			conversationID = id
		} else if err.Error() == "no rows in result set" {
			fresh := "direct-" + w.AgentID + "-" + shortWSTicket()[:6]
			if _, err := tx.Exec(ctx, `
				INSERT INTO conversations (id, kind, title, subtitle, members, pinned, tag, company_id)
				VALUES ($1,'direct',$2,NULL,$3::jsonb,FALSE,NULL,$4)`,
				fresh, w.AgentName, []string{w.MentionerID, w.AgentID}, w.CompanyID); err != nil {
				tx.Rollback(ctx)
				return
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 1)
				 ON CONFLICT (conversation_id) DO NOTHING`, fresh); err != nil {
				tx.Rollback(ctx)
				return
			}
			conversationID = fresh
		} else {
			tx.Rollback(ctx)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			return
		}
	}

	// Sequence claim + message insert (same shape as SendMessage).
	var seq int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id) DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, conversationID).Scan(&seq); err != nil {
		return
	}
	messageID := "m-" + shortWSTicket()
	body := fmt.Sprintf("@%s heads-up — I @-mentioned you in the doc %q. Take a look with `cumora doc read %s`, then either reply here or edit the doc directly (`cumora doc append/replace %s ...`).",
		w.AgentID, w.DocumentTitle, w.DocumentID, w.DocumentID)
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		VALUES ($1,$2,$3,'text',$4,$5,$6)`,
		messageID, conversationID, w.MentionerID, body, seq, w.CompanyID); err != nil {
		return
	}
	_, _ = pool.Exec(ctx, `UPDATE conversations SET updated_at = NOW() WHERE id = $1`, conversationID)

	if s.Redis != nil {
		_ = s.Redis.Publish(ctx, "cumora:msg.new", mustJSON(map[string]any{
			"type": "message.new", "companyId": w.CompanyID, "conversationId": conversationID,
			"message": map[string]any{
				"id": messageID, "conversationId": conversationID,
				"authorId": w.MentionerID, "kind": "text", "body": body, "sequence": seq,
			},
		}))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// resolveDisplayName resolves humans via users.display_name and agents
// via participants.name; falls back to the raw id.
func (s *Server) resolveDisplayName(ctx context.Context, id, companyID string) string {
	var name string
	if err := s.Auth.Pool.QueryRow(ctx,
		`SELECT COALESCE(display_name, $1) FROM users WHERE id=$1`, id).Scan(&name); err == nil && name != "" && name != id {
		return name
	}
	if err := s.Auth.Pool.QueryRow(ctx,
		`SELECT COALESCE(name, $1) FROM participants WHERE id=$1 AND company_id=$2`, id, companyID).Scan(&name); err == nil && name != "" {
		return name
	}
	return id
}
