package api

import (
	"net/http"
	"strings"
)

var ownerOnlyRole = map[string]bool{"owner": true}

func (s *Server) requireOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return "", false
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return "", false
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	if err := RequireRole(role, ownerOnlyRole); err != nil {
		writeErr(w, 403, "this action requires the workspace owner")
		return "", false
	}
	return companyID, true
}

func (s *Server) handlePeekAgentChats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	companyID, ok := s.requireOwner(w, r)
	if !ok {
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/peek/agent-chats"), "/")
	if path == "" {
		rows, err := s.Auth.Pool.Query(r.Context(), `
			SELECT c.id, c.kind, c.title, c.members,
			       (c.members->>0) AS agent_a,
			       (c.members->>1) AS agent_b,
			       c.topic AS about,
			       c.created_at, c.updated_at,
			       (SELECT COUNT(*)::int FROM messages WHERE conversation_id = c.id) AS msg_count
			  FROM conversations c
			 WHERE c.company_id = $1
			   AND jsonb_array_length(c.members) >= 2
			   AND NOT EXISTS (
			       SELECT 1 FROM jsonb_array_elements_text(c.members) m
			       LEFT JOIN participants p ON p.id = m AND p.company_id = c.company_id
			       WHERE p.kind IS DISTINCT FROM 'agent'
			   )
			 ORDER BY c.updated_at DESC LIMIT 50`, companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, kind, title, agentA, agentB string
			var members any
			var about *string
			var createdAt, updatedAt any
			var msgCount int
			if err := rows.Scan(&id, &kind, &title, &members, &agentA, &agentB, &about, &createdAt, &updatedAt, &msgCount); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			out = append(out, map[string]any{"id": id, "kind": kind, "title": title, "members": members, "agentA": agentA, "agentB": agentB, "about": about, "createdAt": createdAt, "updatedAt": updatedAt, "msgCount": msgCount})
		}
		writeJSON(w, 200, out)
		return
	}
	if strings.HasSuffix(path, "/messages") {
		path = strings.TrimSuffix(path, "/messages")
	}
	if path == "" || strings.Contains(path, "/") {
		writeErr(w, 404, "not found")
		return
	}
	conversationID := path
	var allowed bool
	if err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT jsonb_array_length(c.members) >= 1
		   AND NOT EXISTS (
		       SELECT 1 FROM jsonb_array_elements_text(c.members) m
		       LEFT JOIN participants p ON p.id = m AND p.company_id = c.company_id
		       WHERE p.kind IS DISTINCT FROM 'agent'
		   )
		  FROM conversations c
		 WHERE c.id = $1 AND c.company_id = $2 LIMIT 1`, conversationID, companyID).Scan(&allowed); err != nil || !allowed {
		writeErr(w, 404, "not found")
		return
	}
	rows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT id, conversation_id, author_id, kind, body, sequence, tool, created_at
		  FROM messages WHERE conversation_id = $1 ORDER BY sequence ASC`, conversationID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, convoID, authorID, kind, body string
		var sequence int
		var tool, createdAt any
		if err := rows.Scan(&id, &convoID, &authorID, &kind, &body, &sequence, &tool, &createdAt); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"id": id, "conversationId": convoID, "authorId": authorID, "kind": kind, "body": body, "sequence": sequence, "tool": tool, "createdAt": createdAt})
	}
	writeJSON(w, 200, out)
}
