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
	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/presence"
)

type ctxKey int

const userKey ctxKey = 0

// Server is the REST server.
type Server struct {
	Auth             *Store
	Agent            *agent.Store
	Convos           *ConversationStore
	Messages         *MessageStore
	Participants     *ParticipantStore
	Documents        *DocumentStore
	Boards           *BoardStore
	Calendar         *CalendarStore
	Reactions        *ReactionStore
	Presence         *presence.Store
	PresenceTracker  *presence.Tracker
	Computers        *computer.Registry
	DocRooms         *document.Manager
	EmailDomain      string
	Redis            agent.RedisAccess
	RuntimeJWTSecret string
	// Convene speech-loop collaborators (convene.ts parity). Nil →
	// POST /conversations/:id/convene starts the session row only.
	ConveneModel  agent.ConveneModel
	ConveneLedger *agent.Ledger
	ConveneDeps   *agent.ConveneDeps
	PushSender    PushSender
	WakeSink      agent.WakeSink
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/livez", s.handleLivez)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/public/signup-config", s.handleSignupConfig)
	mux.HandleFunc("/og", s.handleOG)
	mux.HandleFunc("/metrics", s.handleMetrics)
	mux.HandleFunc("/companies", s.withAuth(s.handleCompanies))
	mux.HandleFunc("/companies/", s.withAuth(s.handleInvitations))
	mux.HandleFunc("/projects", s.withAuth(s.handleProjects))
	mux.HandleFunc("/projects/", s.withAuth(s.handleProjectItem))
	mux.HandleFunc("/me", s.withAuth(s.handleMe))
	mux.HandleFunc("/me/account", s.withAuth(s.handleMeAccount))
	mux.HandleFunc("/me/quota", s.withAuth(s.handleMeQuota))
	mux.HandleFunc("/me/preferences", s.withAuth(s.handlePreferences))
	mux.HandleFunc("/auth/logout", s.handleLogout)
	mux.HandleFunc("/auth/login", s.handleLogin)
	mux.HandleFunc("/auth/register", s.handleRegister)
	mux.HandleFunc("/auth/request-reset", s.handleRequestReset)
	mux.HandleFunc("/auth/reset-password", s.handleResetPassword)
	mux.HandleFunc("/auth/me", s.withAuth(s.handleAuthMe))
	mux.HandleFunc("/auth/start/", s.handleAuthStart)
	mux.HandleFunc("/auth/callback/", s.handleAuthCallback)
	mux.HandleFunc("/auth/apple/native", s.handleAppleNative)
	mux.HandleFunc("/me/password", s.withAuth(s.handleMePassword))
	mux.HandleFunc("/auth/ws-ticket", s.withAuth(s.handleWSTicket))
	mux.HandleFunc("/computers", s.withAuth(s.handleComputers))
	mux.HandleFunc("/computers/pair", s.handleComputerPair)
	mux.HandleFunc("/computers/heartbeat", s.handleComputerHeartbeat)
	mux.HandleFunc("/computers/me/agents", s.handleComputerAgents)
	mux.HandleFunc("/computers/", s.handleComputerItem)
	mux.HandleFunc("/agents/autonomy", s.withAuth(s.handleAgentsAutonomy))
	mux.HandleFunc("/agents/", s.handleAgentsMux)
	mux.HandleFunc("/agents", s.withAuth(s.handleAgentsCreate))
	mux.HandleFunc("/participants", s.withAuth(s.handleParticipants))
	mux.HandleFunc("/documents", s.withAuth(s.handleDocuments))
	mux.HandleFunc("/documents/", s.withAuth(s.handleDocumentItem))
	mux.HandleFunc("/admin/", s.withAuth(s.handleAdmin))
	mux.HandleFunc("/boards", s.withAuth(s.handleBoards))
	mux.HandleFunc("/boards/", s.withAuth(s.handleBoardItem))
	mux.HandleFunc("/calendar/events", s.withAuth(s.handleCalendarEvents))
	mux.HandleFunc("/calendar/events/", s.withAuth(s.handleCalendarEventItem))
	mux.HandleFunc("/polls", s.handlePollsRoute)
	mux.HandleFunc("/polls/", s.handlePollsRoute)
	mux.HandleFunc("/cards/", s.withAuth(s.handleCardGlobal))
	mux.HandleFunc("/email/send", s.withAuth(s.handleEmailSend))
	mux.HandleFunc("/email/", s.withAuth(s.handleEmailHTML))
	mux.HandleFunc("/devtools/capabilities", s.withAuth(s.handleDevtoolsCapabilities))
	mux.HandleFunc("/devtools/agent-workspace", s.withAuth(s.handleDevtoolsWorkspace))
	mux.HandleFunc("/devtools/agent-workspace/file", s.withAuth(s.handleDevtoolsWorkspaceFile))
	mux.HandleFunc("/peek/agent-chats", s.withAuth(s.handlePeekAgentChats))
	mux.HandleFunc("/peek/agent-chats/", s.withAuth(s.handlePeekAgentChats))
	mux.HandleFunc("/shipping/", s.handleShipping)
	mux.HandleFunc("/convene/", s.withAuth(s.handleConveneTranscript))
	mux.HandleFunc("/agents/observability/runs", s.withAuth(s.handleAgentObservability))
	mux.HandleFunc("/agents/observability/runs/", s.withAuth(s.handleAgentObservability))
	mux.HandleFunc("/agents/observability/triage", s.withAuth(s.handleAgentObservability))
	mux.HandleFunc("/agents/observability/llm-spend", s.withAuth(s.handleAgentObservability))
	mux.HandleFunc("/invitations/", s.handlePublicInvitation)
	mux.HandleFunc("/search", s.withAuth(s.handleSearch))
	mux.HandleFunc("/uploads/capabilities", s.handleUploadCapabilities)
	mux.HandleFunc("/uploads/presign", s.withAuth(s.handleUploadPresign))
	mux.HandleFunc("/uploads/refresh-url", s.withAuth(s.handleUploadRefreshURL))
	mux.HandleFunc("/uploads", s.withAuth(s.handleUpload))
	mux.HandleFunc("/uploads/", s.handleUploadFile)
	mux.HandleFunc("/push/register", s.withAuth(s.handlePush))
	mux.HandleFunc("/push/unregister", s.withAuth(s.handlePush))
	mux.HandleFunc("/ws", s.handleWS)
	mux.HandleFunc("/messages/", s.handleMessageRoute)
	mux.HandleFunc("/email/reply/", s.withAuth(s.handleEmailReply))
	mux.HandleFunc("/conversations/", s.withAuth(s.handleConversation))
	mux.HandleFunc("/conversations", s.withAuth(s.handleConversations))
	mux.HandleFunc("/webhooks/email/inbound", s.handleInboundEmail)
	// Node mounts all human REST under /api. Keep the legacy unprefixed
	// Go paths and expose an exact compatibility alias for cutover.
	compat := http.StripPrefix("/api", mux)
	root := http.NewServeMux()
	root.Handle("/api/", compat)
	root.Handle("/", mux)
	return root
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

func (s *Server) handlePollsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	s.withAuth(s.handlePolls)(w, r)
}

func (s *Server) handleMessageRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/messages/")
	parts := strings.Split(rest, "/")
	if !(len(parts) == 2 && parts[0] != "" && parts[1] == "reactions" && r.Method == http.MethodPost) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	s.withAuth(s.handleMessageItem)(w, r)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	u, err := s.Auth.GetUser(r.Context(), userID)
	if err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	name := ""
	if u.Name != nil {
		name = *u.Name
	}
	// Node /api/me deliberately exposes only the public identity shape.
	writeJSON(w, 200, map[string]any{"id": u.ID, "name": name, "kind": "human"})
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
		s.publishDocumentChanged(r.Context(), companyID, doc.ID, "document.created", userID)
		writeJSON(w, 201, doc)
	default:
		writeErr(w, 405, "method not allowed")
	}
}

// handleDocumentItem is GET/PUT/DELETE /documents/:id.
func (s *Server) handleDocumentItem(w http.ResponseWriter, r *http.Request) {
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
	id := strings.TrimPrefix(r.URL.Path, "/documents/")
	if id == "" || strings.Contains(id, "/") {
		writeErr(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		doc, err := s.Documents.Get(r.Context(), companyID, id)
		if err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, doc)
	case http.MethodPut:
		var body struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		if err := s.Documents.UpdateTitle(r.Context(), companyID, id, body.Title); err != nil {
			if err.Error() == "title required" {
				writeErr(w, 400, err.Error())
			} else {
				writeErr(w, 404, "not found")
			}
			return
		}
		title := strings.TrimSpace(body.Title)
		if len(title) > 200 {
			title = title[:200]
		}
		s.publishDocumentChanged(r.Context(), companyID, id, "document.updated", userID)
		writeJSON(w, 200, map[string]any{"ok": true, "title": title})
	case http.MethodDelete:
		var creator string
		if err := s.Auth.Pool.QueryRow(r.Context(),
			`SELECT created_by FROM documents WHERE id = $1 AND company_id = $2`, id, companyID).Scan(&creator); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		if creator != userID {
			var role string
			if err := s.Auth.Pool.QueryRow(r.Context(),
				`SELECT role FROM company_members WHERE company_id = $1 AND user_id = $2`, companyID, userID).Scan(&role); err != nil || (role != "owner" && role != "admin") {
				writeErr(w, 403, "only the creator or an owner can delete")
				return
			}
		}
		if err := s.Documents.Delete(r.Context(), companyID, id); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		s.publishDocumentChanged(r.Context(), companyID, id, "document.deleted", userID)
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) publishDocumentChanged(ctx context.Context, companyID, id, kind, actorID string) {
	if s.Redis == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "doc.changed", "kind": kind, "companyId": companyID,
		"documentId": id, "actorId": actorID,
	})
	_ = s.Redis.Publish(ctx, "cumora:docs", string(payload))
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
	// Path grammar under /boards/: rest = :id | :id/cards | :id/cards/:cid
	// | :id/cards/:cid/comments | :id/cards/:cid/comments/:mid
	var boardID, tail string
	if idx := strings.Index(rest, "/"); idx >= 0 {
		boardID, tail = rest[:idx], rest[idx+1:]
	} else {
		boardID = rest
	}
	if boardID == "" {
		writeErr(w, 404, "not found")
		return
	}

	if tail == "" && (r.Method == http.MethodPatch || r.Method == http.MethodDelete) {
		if r.Method == http.MethodDelete {
			if err := s.Boards.DeleteBoard(r.Context(), companyID, userID, boardID); err != nil {
				writeErr(w, 404, "not found")
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		var title, description *string
		if v, ok := raw["title"]; ok {
			var x string
			if json.Unmarshal(v, &x) == nil {
				title = &x
			}
		}
		if v, ok := raw["description"]; ok {
			var x string
			if json.Unmarshal(v, &x) == nil {
				description = &x
			}
		}
		if err := s.Boards.UpdateBoard(r.Context(), companyID, userID, boardID, title, description); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if tail == "columns" || strings.HasPrefix(tail, "columns/") {
		s.handleColumns(w, r, companyID, userID, boardID, strings.TrimPrefix(tail, "columns"))
		return
	}
	if strings.HasPrefix(tail, "cards") {
		s.handleCards(w, r, companyID, userID, boardID, strings.TrimPrefix(tail, "cards"))
		return
	}
	if tail != "" {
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

// handleColumns routes /boards/:id/columns and /columns/:cid.
func (s *Server) handleColumns(w http.ResponseWriter, r *http.Request, companyID, userID, boardID, tail string) {
	if _, err := s.Boards.Get(r.Context(), companyID, boardID); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	tail = strings.TrimPrefix(tail, "/")
	if tail == "" && r.Method == http.MethodPost {
		var body struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		id, pos, err := s.Boards.CreateColumn(r.Context(), companyID, userID, boardID, body.Title)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"id": id, "position": pos})
		return
	}
	if tail == "" {
		writeErr(w, 405, "method not allowed")
		return
	}
	columnID := tail
	if strings.Contains(columnID, "/") {
		writeErr(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		var title *string
		var position *int
		if v, ok := raw["title"]; ok {
			var x string
			if json.Unmarshal(v, &x) == nil {
				title = &x
			}
		}
		if v, ok := raw["position"]; ok {
			var x int
			if json.Unmarshal(v, &x) == nil {
				position = &x
			}
		}
		if err := s.Boards.UpdateColumn(r.Context(), companyID, userID, boardID, columnID, title, position); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := s.Boards.DeleteColumn(r.Context(), companyID, userID, boardID, columnID); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

// handleCards routes the card subtree (create/update/delete/comments).
func (s *Server) handleCards(w http.ResponseWriter, r *http.Request, companyID, userID, boardID, tail string) {
	// Child mutations must resolve board access before decoding the body,
	// matching Node requireBoardAccess ordering.
	if _, err := s.Boards.Get(r.Context(), companyID, boardID); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	tail = strings.TrimPrefix(tail, "/")
	var cardID, rest string
	if tail != "" {
		if idx := strings.Index(tail, "/"); idx >= 0 {
			cardID, rest = tail[:idx], tail[idx+1:]
		} else {
			cardID = tail
		}
	}
	switch {
	case cardID == "" && r.Method == http.MethodPost:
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
			if err == ErrColumnNotFound {
				writeErr(w, 404, "column not found")
			} else {
				writeErr(w, 400, err.Error())
			}
			return
		}
		mentions := append([]string{}, card.Mentions...)
		if body.AssigneeID != nil {
			mentions = append(mentions, *body.AssigneeID)
		}
		go s.wakeMentionedAgents(context.WithoutCancel(r.Context()), companyID, userID, mentions)
		writeJSON(w, 200, card)

	case cardID != "" && rest == "" && r.Method == http.MethodPatch:
		raw := map[string]json.RawMessage{}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		patch := CardPatch{}
		for k, v := range raw {
			switch k {
			case "title":
				var t string
				if json.Unmarshal(v, &t) == nil {
					patch.Title = &t
				}
			case "description":
				var d string
				if json.Unmarshal(v, &d) == nil {
					patch.Description = &d
				}
			case "position":
				var n int
				if json.Unmarshal(v, &n) == nil {
					patch.Position = &n
				}
			case "columnId":
				var c string
				if json.Unmarshal(v, &c) == nil {
					patch.ColumnID = &c
				}
			case "assigneeId":
				var a *string
				if json.Unmarshal(v, &a) == nil && a != nil {
					patch.AssigneeID = a
				} else {
					empty := ""
					patch.AssigneeID = &empty // explicit null → clear
				}
			}
		}
		out, err := s.Boards.UpdateCard(r.Context(), companyID, userID, boardID, cardID, patch)
		if err != nil {
			if err == ErrBoardNotFound || err == ErrColumnNotFound {
				writeErr(w, 404, "not found")
			} else {
				writeErr(w, 400, err.Error())
			}
			return
		}
		var mentions []string
		if rawMentions, ok := out["mentions"].([]string); ok {
			mentions = rawMentions
		}
		if patch.AssigneeID != nil && *patch.AssigneeID != "" {
			mentions = append(mentions, *patch.AssigneeID)
		}
		go s.wakeMentionedAgents(context.WithoutCancel(r.Context()), companyID, userID, mentions)
		writeJSON(w, 200, out)

	case cardID != "" && rest == "" && r.Method == http.MethodDelete:
		if err := s.Boards.DeleteCard(r.Context(), companyID, userID, boardID, cardID); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case cardID != "" && rest == "comments" && r.Method == http.MethodGet:
		rows, err := s.Boards.ListComments(r.Context(), companyID, boardID, cardID)
		if err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, rows)

	case cardID != "" && rest == "comments" && r.Method == http.MethodPost:
		var body struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		c, err := s.Boards.CreateComment(r.Context(), companyID, userID, boardID, cardID, body.Body)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		go s.wakeMentionedAgents(context.WithoutCancel(r.Context()), companyID, userID, c.Mentions)
		writeJSON(w, 200, c)
	case cardID != "" && strings.HasPrefix(rest, "comments/") && r.Method == http.MethodDelete:
		mid := strings.TrimPrefix(rest, "comments/")
		if err := s.Boards.DeleteComment(r.Context(), companyID, userID, boardID, cardID, mid); err != nil {
			writeErr(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 404, "not found")
	}
}

// handleCalendarEvents is GET (list) + POST (create) on /calendar/events.
func (s *Server) handleCalendarEvents(w http.ResponseWriter, r *http.Request) {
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
	if s.Calendar == nil {
		writeErr(w, 500, "calendar not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		var from, to *time.Time
		if v := r.URL.Query().Get("from"); v != "" {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				from = &t
			}
		}
		if v := r.URL.Query().Get("to"); v != "" {
			if t, err := time.Parse(time.RFC3339, v); err == nil {
				to = &t
			}
		}
		events, err := s.Calendar.List(r.Context(), companyID, userID, from, to)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"events": events})
	case http.MethodPost:
		raw := map[string]json.RawMessage{}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, 400, "body required")
			return
		}
		in, err := ParseCalendarCreate(raw)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		ev, err := s.Calendar.Create(r.Context(), companyID, userID, in)
		if err != nil {
			if _, ok := err.(*ErrValidation); ok {
				writeErr(w, 400, err.Error())
			} else {
				writeErr(w, 500, err.Error())
			}
			return
		}
		writeJSON(w, 201, map[string]any{"event": ev})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

// handleCalendarEventItem routes /calendar/events/:id (GET, DELETE).
func (s *Server) handleCalendarEventItem(w http.ResponseWriter, r *http.Request) {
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
	if s.Calendar == nil {
		writeErr(w, 500, "calendar not configured")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/calendar/events/")
	if rest == "" {
		writeErr(w, 404, "event not found")
		return
	}
	eventID, suffix := rest, ""
	if idx := strings.Index(rest, "/"); idx >= 0 {
		eventID, suffix = rest[:idx], rest[idx+1:]
	}
	if eventID == "" {
		writeErr(w, 404, "event not found")
		return
	}
	if suffix == "dispatches" && r.Method == http.MethodGet {
		rows, err := s.Calendar.Dispatches(r.Context(), companyID, userID, eventID)
		if err != nil {
			writeErr(w, 404, "event not found")
			return
		}
		writeJSON(w, 200, map[string]any{"dispatches": rows})
		return
	}
	if suffix == "run-now" && r.Method == http.MethodPost {
		out, err := s.Calendar.RunNow(r.Context(), companyID, userID, eventID, s.Agent)
		if err != nil {
			writeErr(w, 404, "event not found")
			return
		}
		writeJSON(w, 200, out)
		return
	}
	if suffix != "" {
		writeErr(w, 404, "event not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		ev, err := s.Calendar.Get(r.Context(), companyID, userID, eventID)
		if err != nil {
			writeErr(w, 404, "event not found")
			return
		}
		writeJSON(w, 200, map[string]any{"event": ev})
	case http.MethodPatch:
		raw := map[string]json.RawMessage{}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, 400, "body required")
			return
		}
		ev, err := s.Calendar.Update(r.Context(), companyID, userID, eventID, raw)
		if err != nil {
			if _, ok := err.(*ErrValidation); ok {
				writeErr(w, 400, err.Error())
			} else {
				writeErr(w, 404, "event not found")
			}
			return
		}
		writeJSON(w, 200, map[string]any{"event": ev})
	case http.MethodDelete:
		if err := s.Calendar.Delete(r.Context(), companyID, userID, eventID); err != nil {
			writeErr(w, 404, "event not found")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

// handleSetTopic is POST /conversations/:id/topic.
func (s *Server) handleSetTopic(w http.ResponseWriter, r *http.Request, convoID string) {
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
	var body struct {
		Topic *string `json:"topic"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	topic := ""
	if body.Topic != nil {
		topic = *body.Topic
	}
	out, err := s.Convos.SetTopic(r.Context(), s.Redis, companyID, userID, convoID, topic)
	if err != nil {
		if err.Error() == "not found" {
			writeErr(w, 404, err.Error())
		} else {
			writeErr(w, 403, err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "topic": out})
}

// handleMarkRead is POST /conversations/:id/read.
func (s *Server) handleMarkRead(w http.ResponseWriter, r *http.Request, convoID string) {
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
	var members []string
	if err := s.Agent.Pool.QueryRow(r.Context(),
		`SELECT members FROM conversations WHERE id = $1 AND company_id = $2`,
		convoID, companyID).Scan(&members); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	for _, m := range members {
		if m == userID {
			if err := s.Convos.MarkRead(r.Context(), userID, convoID); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
	}
	writeErr(w, 404, "not found")
}

// handleMessageItem routes POST /messages/:id/reactions (toggle).
func (s *Server) handleMessageItem(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/messages/")
	parts := strings.Split(rest, "/")
	if !(len(parts) == 2 && parts[0] != "" && parts[1] == "reactions" && r.Method == http.MethodPost) {
		http.Error(w, "not found", http.StatusNotFound)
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
	if s.Reactions == nil {
		writeErr(w, 500, "reactions not configured")
		return
	}
	var body struct {
		Emoji string `json:"emoji"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	agg, _, err := s.Reactions.Toggle(r.Context(), companyID, userID, parts[0], body.Emoji)
	if err != nil {
		if err.Error() == "emoji required" {
			writeErr(w, 400, err.Error())
		} else {
			writeErr(w, 404, err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"reactions": agg})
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
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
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
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Convos.List(r.Context(), userID, companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, rows)
	case http.MethodPost:
		var body struct {
			Title     string   `json:"title"`
			Topic     string   `json:"topic"`
			ProjectID *string  `json:"projectId"`
			Members   []string `json:"members"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		convo, err := s.Convos.Create(r.Context(), companyID, userID, body.Title, body.Topic, body.ProjectID, body.Members)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeJSON(w, 201, convo)
	}
}

// handleConversation routes /conversations/:id/messages — GET for the
// history page, POST for the send path (the
// message-send path: tenant + membership gates, email promotion, then
// the atomic sequence send with CH_MESSAGE_NEW).
func (s *Server) handleConversation(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value(userKey).(string)
	rest := strings.TrimPrefix(r.URL.Path, "/conversations/")
	parts := strings.Split(rest, "/")
	if rest == "direct" && r.Method == http.MethodPost {
		s.handleDirectConversation(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "convene" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		s.handleConversationConvene(w, r, parts[0])
		return
	}
	if len(parts) == 2 && (parts[1] == "title" || parts[1] == "pin" || parts[1] == "mute" || parts[1] == "members" || parts[1] == "leave" || parts[1] == "typing" || parts[1] == "project") && r.Method == http.MethodPost {
		s.handleConversationAux(w, r, parts[0], parts[1])
		return
	}
	if len(parts) >= 2 && parts[1] == "read" && r.Method == http.MethodPost {
		s.handleMarkRead(w, r, parts[0])
		return
	}
	if len(parts) == 2 && parts[1] == "topic" && r.Method == http.MethodPost {
		s.handleSetTopic(w, r, parts[0])
		return
	}
	// GET /conversations/:id/messages/:rootId/replies — the thread under
	// one root message (router.ts:3959).
	if len(parts) == 4 && parts[1] == "messages" && parts[3] == "replies" && r.Method == http.MethodGet {
		rootID := parts[2]
		s.handleMessageReplies(w, r, parts[0], rootID)
		return
	}
	// Unmatched conversation sub-paths have no Express route on the Node
	// side (only POST-only helpers + /messages exist) → Express text 404.
	if len(parts) < 2 || parts[1] != "messages" {
		http.Error(w, "not found", http.StatusNotFound)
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
		Body            string         `json:"body"`
		Attachment      map[string]any `json:"attachment"`
		QuotedMessageID string         `json:"quotedMessageId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	body := strings.TrimSpace(req.Body)
	if body == "" && req.Attachment == nil {
		writeErr(w, 400, "empty message")
		return
	}

	// Conversation existence and membership are both opaque 404s, matching
	// Node's requireConversationMember gate; tenant membership alone is not
	// sufficient to post into a private conversation.
	if _, err := s.Agent.ConversationKind(r.Context(), convoID); err != nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	inConversation, err := s.Agent.IsConversationMember(r.Context(), convoID, userID, companyID)
	if err != nil || !inConversation {
		writeErr(w, 404, "conversation not found")
		return
	}

	// Humans share the atomic sequence writer; attachment/quote are
	// persisted exactly as received after the same-conversation guard.
	messageID, seq, err := s.Agent.SendMessageWithQuoteID(r.Context(), convoID, userID, body, req.QuotedMessageID, req.Attachment)
	if err != nil {
		var dup agent.ErrVerbatimDuplicate
		if errors.As(err, &dup) {
			writeErr(w, 409, err.Error())
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	// Attach the same quoted snapshot the list endpoint computes
	// (messages.go AS quoted) — without it the renderer's QuoteCard loses
	// its summary on the WS echo and shows "[message deleted]".
	var quoted json.RawMessage
	if req.QuotedMessageID != "" {
		if q, err := s.Agent.QuotedSummary(r.Context(), convoID, req.QuotedMessageID); err == nil {
			quoted = q
		}
	}
	var quotedAny any
	if len(quoted) > 0 {
		quotedAny = quoted
	}
	ev, _ := json.Marshal(map[string]any{
		"type": "message.new", "conversationId": convoID, "companyId": companyID,
		"message": map[string]any{"id": messageID, "conversationId": convoID, "authorId": userID, "kind": "text", "body": body, "sequence": seq, "at": time.Now().UTC().Format(time.RFC3339), "attachment": req.Attachment, "quotedMessageId": req.QuotedMessageID, "quoted": quotedAny},
	})
	if s.Redis != nil {
		_ = s.Redis.Publish(r.Context(), "cumora:msg.new", string(ev))
	}
	go s.notifyMessagePush(context.WithoutCancel(r.Context()), convoID, companyID, userID, userID, body, messageID)
	writeJSON(w, 202, map[string]any{"id": messageID, "sequence": seq})
}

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

// handleMessageReplies serves GET /conversations/:id/messages/:rootId/replies
// (same membership bar as the parent /messages handler — replies live in
// the same thread).
func (s *Server) handleMessageReplies(w http.ResponseWriter, r *http.Request, convoID, rootID string) {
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
	limit := 80
	if raw := r.URL.Query().Get("limit"); raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
			limit = n
		}
	}
	rows, err := s.Messages.ListReplies(r.Context(), convoID, companyID, rootID, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

// wakeMentionedAgents mirrors Node's best-effort board mention wake. Human
// mentions remain visible through the board event; only active agent
// participants are sent a manual wake, and the actor is excluded.
func (s *Server) wakeMentionedAgents(ctx context.Context, companyID, actorID string, mentions []string) {
	if s.WakeSink == nil || len(mentions) == 0 || s.Agent == nil {
		return
	}
	seen := map[string]bool{}
	ids := make([]string, 0, len(mentions))
	for _, id := range mentions {
		id = strings.TrimSpace(id)
		if id == "" || id == actorID || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}
	rows, err := s.Agent.Pool.Query(ctx, `
		SELECT id FROM participants
		 WHERE company_id=$1 AND kind='agent' AND departed_at IS NULL
		   AND id = ANY($2::text[])`, companyID, ids)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			_ = s.WakeSink.Wake(ctx, id, "manual", "", nil, "")
		}
	}
}
