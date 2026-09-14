package api

import (
	"net/http"
	"os"
	"strings"
)

const devtoolsHeader = "x-cgpool-dev-mode"

var devtoolsRoles = map[string]bool{"owner": true, "admin": true}

type devtoolsState struct {
	UserID            string
	CompanyID         string
	Role              string
	LocalDev          bool
	Requested         bool
	CanEnable         bool
	Enabled           bool
	ProductionDevMode bool
}

func (s *Server) handleDevtoolsCapabilities(w http.ResponseWriter, r *http.Request) {
	state, ok := s.getDevtoolsState(w, r)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{
		"enabled":           state.Enabled,
		"canEnable":         state.CanEnable,
		"localDev":          state.LocalDev,
		"productionDevMode": state.ProductionDevMode,
		"role":              state.Role,
	})
}

func (s *Server) handleDevtoolsWorkspace(w http.ResponseWriter, r *http.Request) {
	state, ok := s.requireDevtools(w, r)
	if !ok {
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	if agentID == "" {
		writeErr(w, 400, "agentId required")
		return
	}
	var one int
	if err := s.Auth.Pool.QueryRow(r.Context(),
		`SELECT 1 FROM participants WHERE id = $1 AND company_id = $2 AND kind = 'agent' LIMIT 1`,
		agentID, state.CompanyID).Scan(&one); err != nil {
		writeErr(w, 404, "agent not found")
		return
	}
	rows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT path,
		       LENGTH(body)::int AS size,
		       (LENGTH(body) - LENGTH(REPLACE(body, E'\n', '')) + 1)::int AS line_count,
		       updated_at
		  FROM agent_workspace
		 WHERE agent_id = $1 AND company_id = $2
		 ORDER BY path ASC`, agentID, state.CompanyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var path string
		var size, lineCount int
		var updatedAt any
		if err := rows.Scan(&path, &size, &lineCount, &updatedAt); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"path": path, "size": size, "lineCount": lineCount, "updatedAt": updatedAt})
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleDevtoolsWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	state, ok := s.requireDevtools(w, r)
	if !ok {
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if agentID == "" || path == "" {
		writeErr(w, 400, "agentId and path required")
		return
	}
	var body string
	var size, lineCount int
	var updatedAt any
	err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT path,
		       body,
		       LENGTH(body)::int AS size,
		       (LENGTH(body) - LENGTH(REPLACE(body, E'\n', '')) + 1)::int AS line_count,
		       updated_at
		  FROM agent_workspace
		 WHERE agent_id = $1 AND path = $2 AND company_id = $3
		 LIMIT 1`, agentID, path, state.CompanyID).Scan(&path, &body, &size, &lineCount, &updatedAt)
	if err != nil {
		writeErr(w, 404, "file not found")
		return
	}
	writeJSON(w, 200, map[string]any{"path": path, "body": body, "size": size, "lineCount": lineCount, "updatedAt": updatedAt})
}

func (s *Server) getDevtoolsState(w http.ResponseWriter, r *http.Request) (*devtoolsState, bool) {
	userID := r.Context().Value(userKey).(string)
	companyID := r.Header.Get("x-company-id")
	if companyID == "" {
		writeErr(w, 400, "x-company-id required")
		return nil, false
	}
	if _, err := s.Auth.ResolveCompany(r.Context(), userID, companyID); err != nil {
		writeErr(w, 403, err.Error())
		return nil, false
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	localDev := strings.TrimSpace(os.Getenv("NODE_ENV")) != "production"
	requested := requestedDevMode(r)
	privileged := devtoolsRoles[role]
	canEnable := localDev || privileged
	enabled := localDev || (requested && privileged)
	return &devtoolsState{
		UserID:            userID,
		CompanyID:         companyID,
		Role:              role,
		LocalDev:          localDev,
		Requested:         requested,
		CanEnable:         canEnable,
		Enabled:           enabled,
		ProductionDevMode: !localDev && requested && enabled,
	}, true
}

func (s *Server) requireDevtools(w http.ResponseWriter, r *http.Request) (*devtoolsState, bool) {
	state, ok := s.getDevtoolsState(w, r)
	if !ok {
		return nil, false
	}
	if !state.Enabled {
		writeErr(w, 403, "developer tools are not enabled")
		return nil, false
	}
	return state, true
}

func requestedDevMode(r *http.Request) bool {
	h := strings.TrimSpace(r.Header.Get(devtoolsHeader))
	return h == "1" || h == "true"
}
