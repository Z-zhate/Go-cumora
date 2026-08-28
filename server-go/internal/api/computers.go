package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
)

const devAgentRuntimeSecret = "dev-agent-runtime-secret-do-not-use-in-prod"

func (s *Server) handleComputers(w http.ResponseWriter, r *http.Request) {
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
	if s.Computers == nil {
		writeErr(w, 500, "computers not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Computers.ListComputers(r.Context(), companyID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, rows)
	case http.MethodPost:
		role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
		if err := RequirePrivileged(role); err != nil {
			writeErr(w, 403, err.Error())
			return
		}
		code, err := s.Computers.IssuePairingCode(r.Context(), computer.PairingRequest{CompanyID: companyID, OwnerID: userID})
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"code": code, "expiresInSeconds": nil})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleComputerItem(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/computers/"), "/")
	parts := strings.Split(path, "/")
	validRepair := len(parts) == 2 && parts[0] != "" && parts[1] == "repair" && r.Method == http.MethodPost
	validRevoke := len(parts) == 1 && parts[0] != "" && r.Method == http.MethodDelete
	if !validRepair && !validRevoke {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if _, ok := r.Context().Value(userKey).(string); !ok {
		s.withAuth(s.handleComputerItem)(w, r)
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
	if s.Computers == nil {
		writeErr(w, 500, "computers not configured")
		return
	}
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	if err := RequirePrivileged(role); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	if validRepair {
		code, ok, err := s.Computers.IssueRepairCode(r.Context(), companyID, parts[0])
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if !ok {
			writeErr(w, 404, "computer not found or not re-pairable")
			return
		}
		writeJSON(w, 200, map[string]any{"code": code, "expiresInSeconds": nil})
		return
	}
	ok, err := s.Computers.RevokeComputer(r.Context(), companyID, parts[0])
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !ok {
		writeErr(w, 404, "computer not found or not revocable")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleComputerPair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	if s.Computers == nil {
		writeErr(w, 500, "computers not configured")
		return
	}
	var body struct {
		Code       string   `json:"code"`
		HostName   string   `json:"hostName"`
		Engines    []string `json:"engines"`
		Version    string   `json:"version"`
		Supervised *bool    `json:"supervised"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	if strings.TrimSpace(body.Code) == "" {
		writeErr(w, 400, "code required")
		return
	}
	paired, err := s.Computers.Pair(r.Context(), strings.TrimSpace(body.Code), body.HostName, body.Engines, body.Version, body.Supervised)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if paired == nil {
		writeErr(w, 400, "invalid pairing token")
		return
	}
	writeJSON(w, 200, paired)
}

func (s *Server) handleComputerAgents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, 405, "method not allowed")
		return
	}
	computerID, _, ok := s.requireDevice(w, r)
	if !ok {
		return
	}
	rows, err := s.Computers.ListAgentsForComputer(r.Context(), computerID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

func (s *Server) handleComputerHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	computerID, _, ok := s.requireDevice(w, r)
	if !ok {
		return
	}
	var body struct {
		Version    string `json:"version"`
		Supervised *bool  `json:"supervised"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	if err := s.Computers.Heartbeat(r.Context(), computerID, body.Version, body.Supervised); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleAgentsMux(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/agents/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 1 && parts[0] != "" && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
		s.withAuth(func(w http.ResponseWriter, r *http.Request) { s.handleAgentMutation(w, r, parts[0]) })(w, r)
		return
	}
	if len(parts) == 2 && parts[0] != "" {
		id, action := parts[0], parts[1]
		switch action {
		case "computer":
			s.withAuth(func(w http.ResponseWriter, r *http.Request) { s.handleAgentComputer(w, r, id) })(w, r)
		case "runtime-token":
			s.handleAgentRuntimeToken(w, r, id)
		case "autonomy":
			s.withAuth(func(w http.ResponseWriter, r *http.Request) { s.handleAgentAutonomy(w, r, id) })(w, r)
		case "rehire":
			s.withAuth(func(w http.ResponseWriter, r *http.Request) { s.handleAgentRehire(w, r, id) })(w, r)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
		return
	}
	if len(parts) == 3 && parts[1] == "avatar" && parts[2] == "generate" {
		s.withAuth(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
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
			var exists bool
			if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM participants WHERE id=$1 AND company_id=$2 AND kind='agent' AND departed_at IS NULL)`, parts[0], companyID).Scan(&exists); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			if !exists {
				writeErr(w, 404, "agent not found")
				return
			}
			writeErr(w, 503, "avatar generation not configured")
		})(w, r)
		return
	}
	http.Error(w, "not found", http.StatusNotFound)
}

func (s *Server) handleAgentComputer(w http.ResponseWriter, r *http.Request, agentID string) {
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
	role, _ := s.Auth.MemberRole(r.Context(), companyID, userID)
	if err := RequirePrivileged(role); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	if s.Computers == nil {
		writeErr(w, 500, "computers not configured")
		return
	}
	var body struct {
		ComputerID string `json:"computerId"`
		Engine     string `json:"engine"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	computerID := strings.TrimSpace(body.ComputerID)
	if computerID == "" {
		writeErr(w, 400, "computerId required")
		return
	}
	if computerID == computer.CloudComputerID(companyID) && s.companyTier(r, companyID) == "free" {
		writeErr(w, 403, "Free tier agents run on your own computer. Upgrade to Pro to use Cumora Cloud.")
		return
	}
	var engine *string
	if strings.TrimSpace(body.Engine) != "" {
		e := strings.TrimSpace(body.Engine)
		engine = &e
	}
	out, ok, err := s.Computers.AssignAgent(r.Context(), companyID, agentID, computerID, engine)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !ok {
		writeErr(w, 400, "invalid computer, agent, or engine for this company")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "kind": out.Kind, "engine": out.Engine})
}

func (s *Server) handleAgentRuntimeToken(w http.ResponseWriter, r *http.Request, agentID string) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	computerID, _, ok := s.requireDevice(w, r)
	if !ok {
		return
	}
	if s.Computers == nil {
		writeErr(w, 500, "computers not configured")
		return
	}
	tok, assigned, err := s.Computers.MintRuntimeToken(r.Context(), s.runtimeSecret(), computerID, agentID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !assigned {
		writeErr(w, 403, "agent not assigned to this computer")
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok, "expiresInSeconds": int((2 * 60 * 60))})
}

func (s *Server) handleAgentAutonomy(w http.ResponseWriter, r *http.Request, agentID string) {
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
	var one int
	if err := s.Auth.Pool.QueryRow(r.Context(),
		`SELECT 1 FROM participants WHERE id = $1 AND company_id = $2 LIMIT 1`, agentID, companyID).Scan(&one); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		var row struct {
			UserID    string  `json:"userId"`
			AgentID   string  `json:"agentId"`
			Threshold float64 `json:"threshold"`
			Pulled    int     `json:"pulled"`
			Led       int     `json:"led"`
			Dissolved int     `json:"dissolved"`
		}
		err := s.Auth.Pool.QueryRow(r.Context(),
			`SELECT user_id, agent_id, threshold, pulled, led, dissolved
			   FROM agent_autonomy WHERE user_id = $1 AND agent_id = $2`, userID, agentID).
			Scan(&row.UserID, &row.AgentID, &row.Threshold, &row.Pulled, &row.Led, &row.Dissolved)
		if err != nil {
			writeJSON(w, 200, map[string]any{"userId": userID, "agentId": agentID, "threshold": 0.6, "pulled": 0, "led": 0, "dissolved": 0})
			return
		}
		writeJSON(w, 200, row)
	case http.MethodPut:
		var body struct {
			Threshold float64 `json:"threshold"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		threshold := body.Threshold
		if threshold < 0 {
			threshold = 0
		}
		if threshold > 1 {
			threshold = 1
		}
		if _, err := s.Auth.Pool.Exec(r.Context(), `
			INSERT INTO agent_autonomy (user_id, agent_id, threshold)
			VALUES ($1, $2, $3)
			ON CONFLICT (user_id, agent_id) DO UPDATE SET threshold = EXCLUDED.threshold`,
			userID, agentID, threshold); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "threshold": threshold})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleAgentsAutonomy(w http.ResponseWriter, r *http.Request) {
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
	rows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT a.user_id, a.agent_id, a.threshold, a.pulled, a.led, a.dissolved
		  FROM agent_autonomy a
		  JOIN participants p ON p.id = a.agent_id AND p.company_id = $2
		 WHERE a.user_id = $1`, userID, companyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var uid, aid string
		var threshold float64
		var pulled, led, dissolved int
		if err := rows.Scan(&uid, &aid, &threshold, &pulled, &led, &dissolved); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{"userId": uid, "agentId": aid, "threshold": threshold, "pulled": pulled, "led": led, "dissolved": dissolved})
	}
	writeJSON(w, 200, out)
}

func (s *Server) requireDevice(w http.ResponseWriter, r *http.Request) (computerID, companyID string, ok bool) {
	if s.Computers == nil {
		writeErr(w, 500, "computers not configured")
		return "", "", false
	}
	auth := r.Header.Get("Authorization")
	token := ""
	if strings.HasPrefix(auth, "Bearer ") {
		token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	computerID, companyID, ok, err := s.Computers.ResolveDevice(r.Context(), token)
	if err != nil {
		writeErr(w, 500, err.Error())
		return "", "", false
	}
	if !ok {
		writeErr(w, 401, "invalid or revoked device token")
		return "", "", false
	}
	return computerID, companyID, true
}

func (s *Server) companyTier(r *http.Request, companyID string) string {
	var tier string
	_ = s.Auth.Pool.QueryRow(r.Context(), `
		SELECT COALESCE(owner_user.tier, owner_member.tier, 'free') AS tier
		  FROM companies c
		  LEFT JOIN users owner_user ON owner_user.id = c.owner_user_id
		  LEFT JOIN LATERAL (
		    SELECT u.tier
		      FROM company_members cm
		      JOIN users u ON u.id = cm.user_id
		     WHERE cm.company_id = c.id AND cm.role = 'owner'
		     ORDER BY cm.joined_at ASC
		     LIMIT 1
		  ) owner_member ON TRUE
		 WHERE c.id = $1`, companyID).Scan(&tier)
	if tier == "pro" || tier == "max" {
		return tier
	}
	return "free"
}

func (s *Server) runtimeSecret() string {
	if strings.TrimSpace(s.RuntimeJWTSecret) != "" {
		return strings.TrimSpace(s.RuntimeJWTSecret)
	}
	return devAgentRuntimeSecret
}
