// Admin REST surface (admin-router.ts parity): admin gate, settings,
// user listing/detail/patch, and basic stats. Mutations are intentionally
// tenant-independent and always require users.is_admin.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) requireAdmin(ctx context.Context, userID string) error {
	var ok bool
	if err := s.Auth.Pool.QueryRow(ctx, `SELECT is_admin FROM users WHERE id=$1`, userID).Scan(&ok); err != nil || !ok {
		return fmt.Errorf("admin required")
	}
	return nil
}
func (s *Server) adminGate(w http.ResponseWriter, r *http.Request) bool {
	uid := r.Context().Value(userKey).(string)
	if err := s.requireAdmin(r.Context(), uid); err != nil {
		writeErr(w, 403, "admin required")
		return false
	}
	return true
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	if !s.adminGate(w, r) {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/admin")
	rest = strings.TrimPrefix(rest, "/")
	if rest == "me" && r.Method == http.MethodGet {
		uid := r.Context().Value(userKey).(string)
		writeJSON(w, 200, map[string]any{"userId": uid, "isAdmin": true})
		return
	}
	if rest == "settings" {
		s.handleAdminSettings(w, r)
		return
	}
	if rest == "users" && r.Method == http.MethodGet {
		s.handleAdminUsers(w, r)
		return
	}
	if strings.HasPrefix(rest, "users/") {
		id := strings.TrimPrefix(rest, "users/")
		if id != "" && strings.Contains(id, "/") {
			parts := strings.SplitN(id, "/", 2)
			if parts[1] == "" {
				writeErr(w, 404, "not found")
				return
			}
			if parts[1] == "" {
				return
			}
		}
		if strings.Contains(id, "/") {
			parts := strings.SplitN(id, "/", 2)
			if parts[1] == "" {
				writeErr(w, 404, "not found")
				return
			}
			if r.Method == http.MethodPatch && parts[1] == "" {
				return
			}
		}
		if r.Method == http.MethodGet {
			s.handleAdminUser(w, r, strings.TrimSuffix(id, "/"))
			return
		}
		if r.Method == http.MethodPatch {
			s.handleAdminUserPatch(w, r, strings.TrimSuffix(id, "/"))
			return
		}
	}
	if rest == "stats" && r.Method == http.MethodGet {
		s.handleAdminStats(w, r)
		return
	}
	writeErr(w, 404, "not found")
}

func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Auth.Pool.Query(r.Context(), `SELECT key,value FROM app_settings ORDER BY key`)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out := map[string]any{}
		for rows.Next() {
			var k, v string
			_ = rows.Scan(&k, &v)
			out[k] = v
		}
		rows.Close()
		writeJSON(w, 200, out)
	case http.MethodPut:
		var b map[string]any
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			writeErr(w, 400, "invalid body")
			return
		}
		for k, v := range b {
			if k != "waitlist_enabled" && k != "signups_paused" {
				continue
			}
			if _, err := s.Auth.Pool.Exec(r.Context(), `INSERT INTO app_settings(key,value) VALUES($1,$2) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`, k, fmt.Sprint(v)); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		}
		s.handleAdminSettings(w, &http.Request{Method: http.MethodGet})
	default:
		writeErr(w, 405, "method not allowed")
	}
}

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	tier := r.URL.Query().Get("tier")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	where := []string{}
	args := []any{}
	if q != "" {
		args = append(args, "%"+strings.ToLower(q)+"%")
		where = append(where, fmt.Sprintf("(LOWER(u.email) LIKE $%d OR LOWER(u.display_name) LIKE $%d)", len(args), len(args)))
	}
	if tier == "free" || tier == "pro" || tier == "max" {
		args = append(args, tier)
		where = append(where, fmt.Sprintf("u.tier=$%d", len(args)))
	}
	ws := ""
	if len(where) > 0 {
		ws = "WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit, offset)
	rows, err := s.Auth.Pool.Query(r.Context(), fmt.Sprintf(`SELECT u.id,u.email,u.display_name,u.tier,u.is_admin,u.created_at,u.last_login_at,(SELECT COUNT(*) FROM company_members cm WHERE cm.user_id=u.id)::int FROM users u %s ORDER BY u.created_at DESC LIMIT $%d OFFSET $%d`, ws, len(args)-1, len(args)), args...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	items := []map[string]any{}
	for rows.Next() {
		var id, email, name, tier string
		var admin bool
		var created, last any
		var count int
		if rows.Scan(&id, &email, &name, &tier, &admin, &created, &last, &count) == nil {
			items = append(items, map[string]any{"id": id, "email": email, "name": name, "tier": tier, "isAdmin": admin, "createdAt": created, "lastLoginAt": last, "companyCount": count})
		}
	}
	rows.Close()
	writeJSON(w, 200, map[string]any{"items": items, "limit": limit, "offset": offset})
}
func (s *Server) handleAdminUser(w http.ResponseWriter, r *http.Request, id string) {
	var out map[string]any
	var uid, email, name, tier string
	var admin bool
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT id,email,display_name,tier,is_admin FROM users WHERE id=$1`, id).Scan(&uid, &email, &name, &tier, &admin); err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	out = map[string]any{"id": uid, "email": email, "name": name, "tier": tier, "isAdmin": admin}
	writeJSON(w, 200, out)
}
func (s *Server) handleAdminUserPatch(w http.ResponseWriter, r *http.Request, id string) {
	adminID := r.Context().Value(userKey).(string)
	var b struct {
		Tier      string `json:"tier"`
		IsAdmin   *bool  `json:"isAdmin"`
		Suspended *bool  `json:"suspended"`
	}
	if json.NewDecoder(r.Body).Decode(&b) != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	if b.Tier != "" && b.Tier != "free" && b.Tier != "pro" && b.Tier != "max" {
		writeErr(w, 400, "invalid tier")
		return
	}
	if b.Tier != "" {
		_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE users SET tier=$1 WHERE id=$2`, b.Tier, id)
	}
	if b.IsAdmin != nil {
		if id == adminID && !*b.IsAdmin {
			writeErr(w, 409, "cannot demote yourself")
			return
		}
		_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE users SET is_admin=$1 WHERE id=$2`, *b.IsAdmin, id)
	}
	if b.Suspended != nil {
		if *b.Suspended {
			_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE users SET suspended_at=NOW(),suspended_by=$1 WHERE id=$2`, adminID, id)
		} else {
			_, _ = s.Auth.Pool.Exec(r.Context(), `UPDATE users SET suspended_at=NULL,suspension_reason=NULL,suspended_by=NULL WHERE id=$1`, id)
		}
	}
	s.handleAdminUser(w, r, id)
}
func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	var users, companies, agents, events int
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM users`).Scan(&users)
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM companies`).Scan(&companies)
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM participants WHERE kind='agent' AND departed_at IS NULL`).Scan(&agents)
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM agent_runs WHERE created_at>NOW()-INTERVAL '24 hours'`).Scan(&events)
	writeJSON(w, 200, map[string]any{"users": users, "companies": companies, "agents": agents, "runs24h": events})
}
