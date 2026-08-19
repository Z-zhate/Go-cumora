package api

import (
	"net/http"
	"strings"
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
	sessionID = strings.TrimSuffix(sessionID, "/transcript")
	sessionID = strings.TrimSuffix(sessionID, "/")
	if sessionID == "" || strings.Contains(sessionID, "/") {
		writeErr(w, 404, "not found")
		return
	}
	var members []string
	if err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT c.members
		  FROM convene_sessions s
		  JOIN conversations c ON c.id = s.conversation_id
		 WHERE s.id = $1 AND c.company_id = $2
		 LIMIT 1`, sessionID, companyID).Scan(&members); err != nil {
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
		SELECT id,
		       session_id AS "sessionId",
		       author_id AS "authorId",
		       kind,
		       body,
		       sequence,
		       decision,
		       created_at AS "createdAt"
		  FROM convene_transcript
		 WHERE session_id = $1
		 ORDER BY sequence ASC`, sessionID)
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
		out = append(out, map[string]any{
			"id":        id,
			"sessionId": sid,
			"authorId":  authorID,
			"kind":      kind,
			"body":      body,
			"sequence":  sequence,
			"decision":  decision,
			"createdAt": createdAt,
		})
	}
	writeJSON(w, 200, out)
}
