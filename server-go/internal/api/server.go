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
	"net/http"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

type ctxKey int

const userKey ctxKey = 0

// Server is the REST server.
type Server struct {
	Auth   *Store
	Agent  *agent.Store
	Convos *ConversationStore
	Redis  agent.RedisAccess
}

// Handler builds the mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/me", s.withAuth(s.handleMe))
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

// handleConversation routes POST /conversations/:id/messages (the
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
