package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5"
)

func (s *Server) handleConveneTranscript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	userID := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	sessionID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/convene/"), "/")
	if !strings.HasSuffix(sessionID, "/transcript") {
		writeErr(w, 404, "not found")
		return
	}
	sessionID = strings.TrimSuffix(strings.TrimSuffix(sessionID, "/transcript"), "/")
	if sessionID == "" || strings.Contains(sessionID, "/") {
		writeErr(w, 404, "not found")
		return
	}
	var members []string
	if err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT c.members
		  FROM convene_sessions s
		  JOIN conversations c ON c.id = s.conversation_id
		 WHERE s.id = $1 AND c.company_id = $2 LIMIT 1`, sessionID, companyID).Scan(&members); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	allowed := false
	for _, member := range members {
		if member == userID {
			allowed = true
			break
		}
	}
	if !allowed {
		writeErr(w, 404, "not found")
		return
	}
	rows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT id, session_id AS "sessionId", author_id AS "authorId", kind, body, sequence,
		       decision, created_at AS "createdAt"
		  FROM convene_transcript WHERE session_id = $1 ORDER BY sequence ASC`, sessionID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, sid, authorID, kind, body string
		var sequence int
		var decision any
		var createdAt any
		if err := rows.Scan(&id, &sid, &authorID, &kind, &body, &sequence, &decision, &createdAt); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"id": id, "sessionId": sid, "authorId": authorID, "kind": kind, "body": body, "sequence": sequence, "decision": decision, "createdAt": createdAt})
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleConversationConvene(w http.ResponseWriter, r *http.Request, conversationID string) {
	userID := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	var members []string
	var convoTitle string
	if err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT members, title FROM conversations WHERE id = $1 AND company_id = $2 LIMIT 1`, conversationID, companyID).Scan(&members, &convoTitle); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	member := false
	for _, id := range members {
		if id == userID {
			member = true
			break
		}
	}
	if !member {
		writeErr(w, 404, "not found")
		return
	}
	if r.Method == http.MethodGet {
		var row struct {
			ID             string     `json:"id"`
			ConversationID string     `json:"conversationId"`
			Title          string     `json:"title"`
			Flair          *string    `json:"flair"`
			StartedBy      string     `json:"startedBy"`
			StartedAt      time.Time  `json:"startedAt"`
			EndedAt        *time.Time `json:"endedAt"`
			State          string     `json:"state"`
		}
		err := s.Auth.Pool.QueryRow(r.Context(), `
			SELECT id, conversation_id, title, flair, started_by, started_at, ended_at, state
			  FROM convene_sessions WHERE conversation_id = $1 AND state = 'live'
			 ORDER BY started_at DESC LIMIT 1`, conversationID).Scan(&row.ID, &row.ConversationID, &row.Title, &row.Flair, &row.StartedBy, &row.StartedAt, &row.EndedAt, &row.State)
		if err == pgx.ErrNoRows {
			writeJSON(w, 200, nil)
			return
		}
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, row)
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		Topic string `json:"topic"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	topic := strings.TrimSpace(body.Topic)
	if topic == "" {
		topic = "live work session"
	}
	if len(topic) > 80 {
		topic = topic[:80]
	}
	id := "cs-" + shortID() + shortID()[:6]
	if _, err := s.Auth.Pool.Exec(r.Context(), `
		INSERT INTO convene_sessions (id, conversation_id, title, flair, started_by, started_at, state)
		VALUES ($1,$2,$3,$4,$5,NOW(),'live')`, id, conversationID, convoTitle+" · live", topic, userID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var row struct {
		ID             string     `json:"id"`
		ConversationID string     `json:"conversationId"`
		Title          string     `json:"title"`
		Flair          *string    `json:"flair"`
		StartedBy      string     `json:"startedBy"`
		StartedAt      time.Time  `json:"startedAt"`
		EndedAt        *time.Time `json:"endedAt"`
		State          string     `json:"state"`
	}
	if err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT id, conversation_id, title, flair, started_by, started_at, ended_at, state
		  FROM convene_sessions WHERE id = $1`, id).Scan(&row.ID, &row.ConversationID, &row.Title, &row.Flair, &row.StartedBy, &row.StartedAt, &row.EndedAt, &row.State); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if s.Redis != nil {
		payload, _ := json.Marshal(map[string]any{"type": "convene", "sessionId": id, "conversationId": conversationID, "companyId": companyID, "kind": "started", "data": row})
		_ = s.Redis.Publish(r.Context(), "cumora:convene", string(payload))
	}
	// Fire the agent speech loop (convene.ts orchestrate parity): each
	// agent member speaks once, then the decision classifier runs and the
	// session ends. Async — the HTTP response returns the live session
	// immediately. ConveneModel nil (no LLM wired) still runs the loop
	// through transcript/decision bookkeeping and ends the session.
	if s.ConveneModel != nil || s.ConveneDeps != nil {
		deps := s.ConveneDeps
		if deps == nil {
			deps = &agent.ConveneDeps{Store: s.Agent, Ledger: s.ConveneLedger, Redis: s.Redis, Model: s.ConveneModel}
		}
		session := &agent.ConveneSession{ID: id, ConversationID: conversationID, CompanyID: companyID}
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			if err := deps.OrchestrateConvene(bg, session, members, topic); err != nil {
				log.Printf("[convene] orchestration error: %v", err)
			}
		}()
	}
	writeJSON(w, 200, row)
}
