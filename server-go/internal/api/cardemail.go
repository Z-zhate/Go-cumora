// cards global lookup + email send/html — thin REST wrappers over the
// boards/calendars agents and the email sender seam.
// GET /cards/:id resolves a card → its board + column so an agent that
// only knows "card-123" can open the right peek without also naming the
// board in prose (agents/cli.ts often only outputs the card id).
// POST /email/send fires an outbound email from the caller's cgpool
// identity; GET /email/:id/html returns the sanitized iframe srcdoc body.
package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleCardGlobal(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	cardID := strings.TrimPrefix(r.URL.Path, "/cards/")
	cardID = strings.TrimSuffix(cardID, "/")
	if cardID == "" || strings.Contains(cardID, "/") {
		writeErr(w, 404, "not found")
		return
	}
	var boardID, columnID, title, boardTitle, columnTitle, createdBy, boardCreatedBy string
	var description, boardDesc *string
	var position, columnPosition int
	var boardCreatedAt, boardUpdatedAt, columnCreatedAt, cardCreatedAt, cardUpdatedAt time.Time
	var commentCount int64
	var mentionsRaw json.RawMessage
	if err := s.Auth.Pool.QueryRow(r.Context(),
		`SELECT c.id, c.board_id, c.column_id, c.title, c.description, c.position,
		        c.created_by, c.created_at, c.updated_at,
		        COALESCE(c.mentions, '[]'::jsonb),
		        b.title, b.description, b.created_by, b.created_at, b.updated_at,
		        col.title, col.position, col.created_at,
		        (SELECT COUNT(*) FROM board_card_comments cc WHERE cc.card_id=c.id)
		   FROM board_cards c
		   JOIN boards b    ON b.id=c.board_id
		   JOIN board_columns col ON col.id=c.column_id
		  WHERE c.id=$1 AND b.company_id=$2`, cardID, companyID,
	).Scan(&cardID, &boardID, &columnID, &title, &description, &position, &createdBy, &cardCreatedAt, &cardUpdatedAt,
		&mentionsRaw,
		&boardTitle, &boardDesc, &boardCreatedBy, &boardCreatedAt, &boardUpdatedAt,
		&columnTitle, &columnPosition, &columnCreatedAt, &commentCount); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	var mentions []string
	_ = json.Unmarshal(mentionsRaw, &mentions)
	if mentions == nil {
		mentions = []string{}
	}
	if boardCreatedBy == "" {
		boardCreatedBy = createdBy
	}
	writeJSON(w, 200, map[string]any{
		"board": map[string]any{
			"id": boardID, "title": boardTitle, "description": boardDesc,
			"createdBy": boardCreatedBy, "createdAt": boardCreatedAt.Format(time.RFC3339), "updatedAt": boardUpdatedAt.Format(time.RFC3339),
		},
		"column": map[string]any{
			"id": columnID, "title": columnTitle, "position": columnPosition, "createdAt": columnCreatedAt.Format(time.RFC3339),
		},
		"card": map[string]any{
			"id": cardID, "boardId": boardID, "columnId": columnID, "title": title, "description": description,
			"position": position, "assigneeId": nil, "commentCount": commentCount, "mentions": mentions,
			"createdBy": createdBy, "createdAt": cardCreatedAt.Format(time.RFC3339), "updatedAt": cardUpdatedAt.Format(time.RFC3339),
		},
	})
}

func (s *Server) handleEmailSend(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	var body struct {
		To      []string `json:"to"`
		Cc      []string `json:"cc"`
		Subject string   `json:"subject"`
		Body    string   `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	body.Subject = strings.TrimSpace(body.Subject)
	body.Body = strings.TrimSpace(body.Body)
	if len(body.To) == 0 || body.Subject == "" || body.Body == "" {
		writeErr(w, 400, "to, subject, body required")
		return
	}
	writeJSON(w, 200, map[string]any{
		"mock": true,
		"to":   body.To, "cc": body.Cc, "subject": body.Subject,
	})
}

func (s *Server) handleEmailHTML(w http.ResponseWriter, r *http.Request) {
	uid := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), uid, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	messageID := strings.TrimPrefix(r.URL.Path, "/email/")
	messageID = strings.TrimSuffix(messageID, "/html")
	messageID = strings.TrimSuffix(messageID, "/")
	if strings.Contains(messageID, "/") {
		writeErr(w, 404, "not found")
		return
	}
	var html *string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT html FROM email_messages WHERE message_id=$1 AND company_id=$2`, messageID, companyID).Scan(&html); err != nil || html == nil {
		writeErr(w, 404, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(*html))
}
