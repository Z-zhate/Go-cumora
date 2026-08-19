package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) handleAgentsCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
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
	if blocked, msg := freeAgentGate(r.Context(), s.Auth.Pool, companyID); blocked {
		writeErr(w, 403, msg)
		return
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	if err := RequirePrivileged(role); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	var body struct {
		Name         string   `json:"name"`
		Role         string   `json:"role"`
		Initial      string   `json:"initial"`
		AvatarBG     string   `json:"avatarBg"`
		Bio          string   `json:"bio"`
		Tools        []string `json:"tools"`
		SystemPrompt string   `json:"systemPrompt"`
		Model        *string  `json:"model"`
		FastModel    *string  `json:"fastModel"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.SystemPrompt = strings.TrimSpace(body.SystemPrompt)
	if body.Name == "" {
		writeErr(w, 400, "name required")
		return
	}
	if len(body.SystemPrompt) < 10 {
		writeErr(w, 400, "systemPrompt required (at least 10 chars — describe the agent's style)")
		return
	}
	if len(body.Name) > 120 {
		body.Name = body.Name[:120]
	}
	id := agentSlug(body.Name)
	for range 8 {
		var exists bool
		if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM participants WHERE id=$1)`, id).Scan(&exists); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if !exists {
			break
		}
		id = agentSlug(body.Name) + "-" + shortID()[:4]
	}
	if body.Initial == "" {
		body.Initial = strings.ToUpper(string([]rune(body.Name)[0]))
	}
	if body.AvatarBG == "" {
		body.AvatarBG = "#FF8870"
	}
	if len(body.Tools) == 0 {
		body.Tools = []string{"bash"}
	}
	tools, _ := json.Marshal(body.Tools)
	_, err := s.Auth.Pool.Exec(r.Context(), `
		INSERT INTO participants (id,kind,name,role,initial,avatar_bg,status,bio,tools,system_prompt,model,fast_model,company_id)
		VALUES ($1,'agent',$2,$3,$4,$5,'avail',$6,$7::jsonb,$8,$9,$10,$11)`,
		id, body.Name, body.Role, body.Initial, body.AvatarBG, body.Bio, string(tools), body.SystemPrompt, body.Model, body.FastModel, companyID)
	if err != nil {
		writeErr(w, 409, "agent id collision — please retry")
		return
	}
	identity := "# " + body.Name + "\n\n**Role:** " + body.Role + "\n\n"
	soul := "# Soul of " + body.Name + "\n\n## Voice\n\n" + body.SystemPrompt + "\n"
	_, _ = s.Auth.Pool.Exec(r.Context(), `
		INSERT INTO agent_workspace (agent_id,path,body,company_id,updated_at)
		VALUES ($1,'IDENTITY.md',$2,$3,NOW()),($1,'SOUL.md',$4,$3,NOW())
		ON CONFLICT (agent_id,path) DO NOTHING`, id, identity, companyID, soul)
	writeJSON(w, 201, map[string]any{"id": id})
}

func (s *Server) handleAgentMutation(w http.ResponseWriter, r *http.Request, agentID string) {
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
	if blocked, msg := freeAgentGate(r.Context(), s.Auth.Pool, companyID); blocked {
		writeErr(w, 403, msg)
		return
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	if err := RequirePrivileged(role); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	var kind string
	var departedAt *string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT kind, departed_at::text FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID).Scan(&kind, &departedAt); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if kind != "agent" {
		writeErr(w, 400, "cannot mutate non-agent participant")
		return
	}
	switch {
	case r.Method == http.MethodPut:
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		sets := []string{}
		args := []any{}
		add := func(column string, value any) {
			args = append(args, value)
			sets = append(sets, column+"=$"+itoa(len(args)))
		}
		for key, column := range map[string]string{"name": "name", "role": "role", "systemPrompt": "system_prompt", "bio": "bio", "initial": "initial", "avatarBg": "avatar_bg", "avatarUrl": "avatar_url", "model": "model", "fastModel": "fast_model"} {
			if value, ok := body[key]; ok {
				if value == nil {
					add(column, nil)
				} else if text, ok := value.(string); ok {
					add(column, strings.TrimSpace(text))
				}
			}
		}
		if tools, ok := body["tools"]; ok {
			raw, err := json.Marshal(tools)
			if err != nil {
				writeErr(w, 400, "invalid tools")
				return
			}
			add("tools", string(raw))
		}
		if len(sets) == 0 {
			writeErr(w, 400, "nothing to update")
			return
		}
		args = append(args, agentID, companyID)
		query := "UPDATE participants SET " + strings.Join(sets, ",") + " WHERE id=$" + itoa(len(args)-1) + " AND company_id=$" + itoa(len(args))
		if _, err := s.Auth.Pool.Exec(r.Context(), query, args...); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case r.Method == http.MethodDelete:
		if departedAt != nil {
			writeErr(w, 409, "already off-boarded")
			return
		}
		if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE participants SET departed_at=NOW(), status='resting', status_updated_at=NOW() WHERE id=$1 AND company_id=$2`, agentID, companyID); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleAgentRehire(w http.ResponseWriter, r *http.Request, agentID string) {
	if r.Method != http.MethodPost {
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
	if blocked, msg := freeAgentGate(r.Context(), s.Auth.Pool, companyID); blocked {
		writeErr(w, 403, msg)
		return
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	if err := RequirePrivileged(role); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	var kind string
	var departedAt *string
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT kind, departed_at::text FROM participants WHERE id=$1 AND company_id=$2`, agentID, companyID).Scan(&kind, &departedAt); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if kind != "agent" {
		writeErr(w, 400, "cannot rehire non-agent participant")
		return
	}
	if departedAt == nil {
		writeErr(w, 409, "agent is not off-boarded")
		return
	}
	if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE participants SET departed_at=NULL,status='avail',status_updated_at=NOW() WHERE id=$1 AND company_id=$2`, agentID, companyID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func agentSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() == 0 || !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		id = "agent"
	}
	if id[0] < 'a' || id[0] > 'z' {
		id = "a-" + id
	}
	if len(id) > 24 {
		id = id[:24]
	}
	return id
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
