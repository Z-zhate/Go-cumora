// Package api — REST HTTP surface (router.ts parity, minimal): auth
// middleware (Bearer/x-session-token → session → user), tenant gate,
// and the message-send endpoint (data flow ①: atomic sequence +
// CH_MESSAGE_NEW). Error shape {error: "..."} preserved for the
// frontend client.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

type ctxKey int

const userKey ctxKey = 0

// Server is the REST server.
type Server struct {
	Auth    *Store
	Agent   *agent.Store
	Convos  *ConversationStore
	Messages *MessageStore
	Participants *ParticipantStore
	Documents   *DocumentStore
	Boards      *BoardStore
	EmailDomain string
	Redis       agent.RedisAccess
}

// Handler builds the mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/me", s.withAuth(s.handleMe))
	mux.HandleFunc("/participants", s.withAuth(s.handleParticipants))
	mux.HandleFunc("/documents", s.withAuth(s.handleDocuments))
	mux.HandleFunc("/boards", s.withAuth(s.handleBoards))
	mux.HandleFunc("/boards/", s.withAuth(s.handleBoardItem))
	mux.HandleFunc("/conversations/", s.withAuth(s.handleConversation))
	mux.HandleFunc("/conversations", s.withAuth(s.handleConversations))
	return mux
}

// withAuth resolves the session token and injects the user id.
func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerOrHeader(r)
		if token == "" {
			writeErr(w, 401, "unauthorized")
			return
		}
		userID, err := s.Auth.ResolveSession(r.Context(), token)
		if err != nil {
			writeErr(w, 401, "unauthorized")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey, userID)))
	}
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	u, err := s.Auth.GetUser(r.Context(), userID)
	if err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, u)
}

// handleDocuments is GET (list) + POST (create).
func (s *Server) handleDocuments(w http.ResponseWriter, r *http.Request) {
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
	if s.Documents == nil {
		writeErr(w, 500, "documents not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Documents.List(r.Context(), companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"documents": rows})
	case http.MethodPost:
		var body struct {
			Title          string  `json:"title"`
			ConversationID *string `json:"conversationId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		doc, err := s.Documents.Create(r.Context(), companyID, userID, body.Title, body.ConversationID)
		if err != nil {
			if err == ErrConversationNotFound {
				writeErr(w, 404, "conversation not found")
				return
			}
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 201, doc)
	default:
		writeErr(w, 405, "method not allowed")
	}
}

// handleBoards is GET (list) + POST (create with default columns).
func (s *Server) handleBoards(w http.ResponseWriter, r *http.Request) {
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
	if s.Boards == nil {
		writeErr(w, 500, "boards not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Boards.List(r.Context(), companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, rows)
	case http.MethodPost:
		var body struct {
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		id, err := s.Boards.Create(r.Context(), companyID, userID, body.Title, body.Description)
		if err != nil {
			if err.Error() == "title required" {
				writeErr(w, 400, "title required")
				return
			}
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"id": id})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

// handleBoardItem routes /boards/:id (GET detail).
func (s *Server) handleBoardItem(w http.ResponseWriter, r *http.Request) {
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
	rest := strings.TrimPrefix(r.URL.Path, "/boards/")
	if rest == "" {
		writeErr(w, 404, "not found")
		return
	}
	if s.Boards == nil {
		writeErr(w, 500, "boards not configured")
		return
	}
	// /boards/:id — detail; /boards/:id/cards — create card.
	var boardID, sub string
	if idx := strings.Index(rest, "/"); idx >= 0 {
		boardID, sub = rest[:idx], rest[idx+1:]
	} else {
		boardID = rest
	}
	if boardID == "" {
		writeErr(w, 404, "not found")
		return
	}

	if sub == "cards" && r.Method == http.MethodPost {
		var body struct {
			Title       string  `json:"title"`
			Description string  `json:"description"`
			ColumnID    string  `json:"columnId"`
			AssigneeID  *string `json:"assigneeId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		card, err := s.Boards.CreateCard(r.Context(), companyID, userID, boardID, body.Title, body.Description, body.ColumnID, body.AssigneeID)
		if err != nil {
			switch err {
			case ErrColumnNotFound:
				writeErr(w, 404, "column not found")
			default:
				writeErr(w, 400, err.Error())
			}
			return
		}
		writeJSON(w, 200, card)
		return
	}
	if sub != "" {
		writeErr(w, 404, "not found")
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	detail, err := s.Boards.Get(r.Context(), companyID, boardID)
	if err != nil {
		if err == ErrBoardNotFound {
			writeErr(w, 404, "not found")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, detail)
}

// handleParticipants is GET /participants — the roster with lease sweep.
func (s *Server) handleParticipants(w http.ResponseWriter, r *http.Request) {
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
	if s.Participants == nil {
		writeErr(w, 500, "participants not configured")
		return
	}
	rows, err := s.Participants.List(r.Context(), companyID, s.EmailDomain)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

// handleConversations is GET /conversations — the sidebar list.
func (s *Server) handleConversations(w http.ResponseWriter, r *http.Request) {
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
	if s.Convos == nil {
		writeErr(w, 500, "conversations not configured")
		return
	}
	rows, err := s.Convos.List(r.Context(), userID, companyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

// handleConversation routes /conversations/:id/messages — GET for the
// history page, POST for the send path (the
// message-send path: tenant + membership gates, email promotion, then
// the atomic sequence send with CH_MESSAGE_NEW).
func (s *Server) handleConversation(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	rest := strings.TrimPrefix(r.URL.Path, "/conversations/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "messages" {
		writeErr(w, 404, "not found")
		return
	}
	convoID := parts[0]
	if r.Method == http.MethodGet {
		s.handleMessages(w, r, convoID)
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}

	// Tenant gate (x-company-id).
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}

	var req struct {
		Body string `json:"body"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	body := strings.TrimSpace(req.Body)
	if body == "" {
		writeErr(w, 400, "empty message")
		return
	}

	// Conversation existence + membership (opaque 404 posture).
	kind, err := s.Agent.ConversationKind(r.Context(), convoID)
	if err != nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	members, err := s.Agent.MemberCount(r.Context(), convoID)
	if err != nil || members == 0 {
		writeErr(w, 404, "conversation not found")
		return
	}
	_ = kind

	// Send: humans don't get the agent dedup gates (the reply gates are
	// agent CLI semantics), but share the atomic sequence + publish.
	seq, err := s.Agent.SendMessage(r.Context(), convoID, userID, body)
	if err != nil {
		var dup agent.ErrVerbatimDuplicate
		if errors.As(err, &dup) {
			writeErr(w, 409, err.Error())
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	// CH_MESSAGE_NEW publish (the scheduler consumes it).
	ev, _ := json.Marshal(map[string]any{
		"type": "message.new", "conversationId": convoID, "companyId": companyID,
		"message": map[string]any{
			"id": "m-" + shortID(), "conversationId": convoID, "authorId": userID,
			"kind": "text", "body": body, "sequence": seq,
			"at": time.Now().UTC().Format(time.RFC3339),
		},
	})
	if s.Redis != nil {
		_ = s.Redis.Publish(r.Context(), "cumora:msg.new", string(ev))
	}
	writeJSON(w, 201, map[string]any{"id": "m-" + shortID(), "sequence": seq})
}

// handleMessages is the GET history page (membership-gated, paginated).
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request, convoID string) {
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
	if s.Messages == nil {
		writeErr(w, 500, "messages not configured")
		return
	}
	// Membership gate: only conversation members can read the transcript
	// (requireConversationMember parity — same opaque 404).
	var members []string
	if err := s.Agent.Pool.QueryRow(r.Context(),
		`SELECT members FROM conversations WHERE id = $1 AND company_id = $2`,
		convoID, companyID).Scan(&members); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	inMembers := false
	for _, m := range members {
		if m == userID {
			inMembers = true
			break
		}
	}
	if !inMembers {
		writeErr(w, 404, "not found")
		return
	}
	// Cursor pagination: before=<sequence>, limit clamp.
	var before *int64
	if raw := r.URL.Query().Get("before"); raw != "" {
		var b int64
		if _, err := fmt.Sscanf(raw, "%d", &b); err == nil {
			before = &b
		}
	}
	limit := 80
	if raw := r.URL.Query().Get("limit"); raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
			limit = n
		}
	}
	rows, err := s.Messages.List(r.Context(), convoID, companyID, before, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

func bearerOrHeader(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return strings.TrimSpace(r.Header.Get("x-session-token"))
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func shortID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
