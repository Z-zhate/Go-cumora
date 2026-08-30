// Admin REST surface (admin-router.ts parity): admin gate, settings,
// user listing/detail/patch, and basic stats. Mutations are intentionally
// tenant-independent and always require users.is_admin.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5"
)

func (s *Server) requireAdmin(ctx context.Context, userID string) error {
	var ok bool
	if err := s.Auth.Pool.QueryRow(ctx, `SELECT is_admin FROM users WHERE id=$1`, userID).Scan(&ok); err != nil || !ok {
		return fmt.Errorf("admin only")
	}
	return nil
}
func (s *Server) adminGate(w http.ResponseWriter, r *http.Request) bool {
	uid, ok := r.Context().Value(userKey).(string)
	if !ok || uid == "" {
		writeErr(w, 401, "authentication required")
		return false
	}
	if err := s.requireAdmin(r.Context(), uid); err != nil {
		writeErr(w, 403, "admin only")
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
	if strings.HasPrefix(rest, "waitlist") {
		s.handleAdminWaitlist(w, r, rest)
		return
	}
	if rest == "observability/llm" && r.Method == http.MethodGet {
		s.handleAdminLlmObservability(w, r, false)
		return
	}
	if rest == "observability/llm/calls" && r.Method == http.MethodGet {
		s.handleAdminLlmObservability(w, r, true)
		return
	}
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
	if rest == "users" && r.Method == http.MethodPost {
		s.handleAdminUserCreate(w, r)
		return
	}
	if strings.HasPrefix(rest, "users/") {
		id := strings.TrimPrefix(rest, "users/")
		id = strings.TrimSuffix(id, "/")
		if strings.HasSuffix(id, "/pod-config") {
			uid := strings.TrimSuffix(id, "/pod-config")
			switch r.Method {
			case http.MethodGet:
				s.handleAdminUserPodConfig(w, r, uid)
			case http.MethodPut:
				s.handleAdminUserPodConfigPut(w, r, uid)
			default:
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			}
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.handleAdminUser(w, r, id)
		case http.MethodPatch:
			s.handleAdminUserPatch(w, r, id)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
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
		settings, err := s.readAdminSettings(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodPut:
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body")
			return
		}
		updates := map[string]bool{}
		for _, key := range []string{"waitlist_enabled", "signups_paused"} {
			value, ok := raw[key]
			if !ok {
				continue
			}
			var enabled bool
			if json.Unmarshal(value, &enabled) != nil {
				writeErr(w, http.StatusBadRequest, "settings values must be boolean")
				return
			}
			updates[key] = enabled
		}
		if len(updates) == 0 {
			writeErr(w, http.StatusBadRequest, "no settings to update")
			return
		}
		uid, _ := r.Context().Value(userKey).(string)
		for key, enabled := range updates {
			if _, err := s.Auth.Pool.Exec(r.Context(), `
				INSERT INTO app_settings (key, value, updated_at, updated_by)
				VALUES ($1, $2::jsonb, NOW(), $3)
				ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=NOW(), updated_by=EXCLUDED.updated_by`,
				key, fmt.Sprint(enabled), uid); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		settings, err := s.readAdminSettings(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, settings)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) readAdminSettings(ctx context.Context) (map[string]bool, error) {
	settings := map[string]bool{"waitlist_enabled": false, "signups_paused": false}
	rows, err := s.Auth.Pool.Query(ctx, `SELECT key, value FROM app_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var value json.RawMessage
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		if _, known := settings[key]; !known {
			continue
		}
		var enabled bool
		if json.Unmarshal(value, &enabled) == nil {
			settings[key] = enabled
		}
	}
	return settings, rows.Err()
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
		where = append(where, fmt.Sprintf("(LOWER(u.email) LIKE $%d OR LOWER(u.username) LIKE $%d OR LOWER(u.display_name) LIKE $%d)", len(args), len(args), len(args)))
	}
	if tier == "free" || tier == "pro" || tier == "max" {
		args = append(args, tier)
		where = append(where, fmt.Sprintf("u.tier = $%d", len(args)))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.Auth.Pool.QueryRow(r.Context(), "SELECT COUNT(*) FROM users u "+whereSQL, args...).Scan(&total); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.Auth.Pool.Query(r.Context(), fmt.Sprintf(`
		SELECT u.id, u.email, u.display_name, u.username, u.avatar_url, u.tier, u.is_admin,
		       u.sub2api_user_id, u.created_at, u.last_login_at,
		       u.suspended_at, u.suspension_reason, u.suspended_by,
		       (SELECT COUNT(*)::int FROM company_members cm WHERE cm.user_id=u.id)
		  FROM users u %s ORDER BY u.created_at DESC LIMIT $%d OFFSET $%d`, whereSQL, len(listArgs)-1, len(listArgs)), listArgs...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		item, scanErr := scanAdminUserRow(rows)
		if scanErr != nil {
			writeErr(w, http.StatusInternalServerError, scanErr.Error())
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
}

func scanAdminUserRow(row interface{ Scan(...any) error }) (map[string]any, error) {
	var id, email, name, tier string
	var username *string
	var avatar, suspensionReason, suspendedBy *string
	var lastLogin, suspendedAt *time.Time
	var sub2apiID *int64
	var isAdmin bool
	var createdAt time.Time
	var companyCount int
	if err := row.Scan(&id, &email, &name, &username, &avatar, &tier, &isAdmin, &sub2apiID, &createdAt, &lastLogin, &suspendedAt, &suspensionReason, &suspendedBy, &companyCount); err != nil {
		return nil, err
	}
	avatarURL := ""
	if avatar != nil {
		avatarURL = *avatar
	}
	if avatarURL == "" {
		avatarURL = "https://www.gravatar.com/avatar/" + gravatarHash(strings.ToLower(strings.TrimSpace(email)))
	}
	var sub2 any
	if sub2apiID != nil {
		sub2 = *sub2apiID
	}
	var lastLoginValue, suspendedAtValue any
	if lastLogin != nil {
		lastLoginValue = lastLogin.Format(time.RFC3339Nano)
	}
	if suspendedAt != nil {
		suspendedAtValue = suspendedAt.Format(time.RFC3339Nano)
	}
	return map[string]any{
		"id": id, "email": email, "name": name, "username": username, "avatarUrl": avatarURL,
		"tier": tier, "isAdmin": isAdmin, "sub2apiUserId": sub2,
		"createdAt": createdAt.Format(time.RFC3339Nano), "lastLoginAt": lastLoginValue,
		"companyCount": companyCount, "suspended": suspendedAt != nil,
		"suspendedAt": suspendedAtValue, "suspensionReason": suspensionReason, "suspendedBy": suspendedBy,
	}, nil
}

func (s *Server) handleAdminUser(w http.ResponseWriter, r *http.Request, id string) {
	row := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT u.id, u.email, u.display_name, u.username, u.avatar_url, u.tier, u.is_admin,
		       u.sub2api_user_id, u.created_at, u.last_login_at,
		       u.suspended_at, u.suspension_reason, u.suspended_by,
		       (SELECT COUNT(*)::int FROM company_members cm WHERE cm.user_id=u.id)
		  FROM users u WHERE u.id=$1`, id)
	user, err := scanAdminUserRow(row)
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	companiesRows, err := s.Auth.Pool.Query(r.Context(), `
		SELECT c.id, c.name, c.slug, cm.role, c.created_at,
		       (SELECT COUNT(*)::int FROM participants p WHERE p.company_id=c.id AND p.kind='agent' AND p.departed_at IS NULL)
		  FROM company_members cm JOIN companies c ON c.id=cm.company_id
		 WHERE cm.user_id=$1 ORDER BY cm.joined_at ASC`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	companies := []map[string]any{}
	defer companiesRows.Close()
	for companiesRows.Next() {
		var cid, name, slug, role string
		var createdAt time.Time
		var agentCount int
		if err := companiesRows.Scan(&cid, &name, &slug, &role, &createdAt, &agentCount); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		companies = append(companies, map[string]any{"id": cid, "name": name, "slug": slug, "role": role, "createdAt": createdAt.Format(time.RFC3339Nano), "agentCount": agentCount})
	}
	user["companies"] = companies
	writeJSON(w, http.StatusOK, user)
}
func (s *Server) handleAdminUserPatch(w http.ResponseWriter, r *http.Request, id string) {
	adminID, _ := r.Context().Value(userKey).(string)
	var body struct {
		Tier             *string `json:"tier"`
		IsAdmin          *bool   `json:"isAdmin"`
		Suspended        *bool   `json:"suspended"`
		SuspensionReason *string `json:"suspensionReason"`
		Username         *string `json:"username"`
		Password         *string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if body.Tier != nil && *body.Tier != "free" && *body.Tier != "pro" && *body.Tier != "max" {
		writeErr(w, http.StatusBadRequest, "invalid tier")
		return
	}
	if body.IsAdmin != nil && id == adminID && !*body.IsAdmin {
		writeErr(w, http.StatusConflict, "cannot demote yourself")
		return
	}
	if body.Suspended != nil && *body.Suspended && id == adminID {
		writeErr(w, http.StatusConflict, "cannot suspend yourself")
		return
	}
	if body.Tier != nil {
		var subID *int64
		if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT sub2api_user_id FROM users WHERE id=$1`, id).Scan(&subID); err != nil {
			writeErr(w, http.StatusNotFound, "user not found")
			return
		}
		if subID != nil && agent.Sub2apiConfigured() {
			if err := (&agent.Sub2apiClient{}).SetUserTier(r.Context(), *subID, agent.Tier(*body.Tier)); err != nil {
				writeErr(w, http.StatusBadGateway, "sub2api tier sync failed: "+err.Error())
				return
			}
		}
		if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE users SET tier=$1, pro_trial_expires_at=NULL WHERE id=$2`, *body.Tier, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if body.IsAdmin != nil {
		result, err := s.Auth.Pool.Exec(r.Context(), `UPDATE users SET is_admin=$1 WHERE id=$2`, *body.IsAdmin, id)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if result.RowsAffected() == 0 {
			writeErr(w, 404, "user not found")
			return
		}
	}
	if body.Suspended != nil {
		if *body.Suspended {
			reason := any(nil)
			if body.SuspensionReason != nil {
				reason = strings.TrimSpace(*body.SuspensionReason)
				if reason == "" {
					reason = nil
				}
			}
			tx, err := s.Auth.Pool.Begin(r.Context())
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			var existing *string
			if err := tx.QueryRow(r.Context(), `SELECT suspended_at::text FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&existing); err != nil {
				_ = tx.Rollback(r.Context())
				writeErr(w, 404, "user not found")
				return
			}

			if existing != nil {
				_ = tx.Rollback(r.Context())
				writeErr(w, 409, "user is already suspended")
				return
			}
			if _, err := tx.Exec(r.Context(), `UPDATE users SET suspended_at=NOW(), suspension_reason=$1, suspended_by=$2 WHERE id=$3`, reason, adminID, id); err != nil {
				_ = tx.Rollback(r.Context())
				writeErr(w, 500, err.Error())
				return
			}
			if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE user_id=$1`, id); err != nil {
				_ = tx.Rollback(r.Context())
				writeErr(w, 500, err.Error())
				return
			}
			if err := tx.Commit(r.Context()); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		} else {
			if _, err := s.Auth.Pool.Exec(r.Context(), `UPDATE users SET suspended_at=NULL, suspension_reason=NULL, suspended_by=NULL WHERE id=$1`, id); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		}
	}
	if body.Username != nil {
		uname := strings.ToLower(strings.TrimSpace(*body.Username))
		if !usernameRe.MatchString(uname) {
			writeErr(w, http.StatusBadRequest, "用户名需为 3-32 位小写字母/数字/_/-，且以字母或数字开头")
			return
		}
		var dup string
		err := s.Auth.Pool.QueryRow(r.Context(),
			`SELECT id FROM users WHERE LOWER(username)=$1 AND id<>$2 LIMIT 1`, uname, id).Scan(&dup)
		if err == nil {
			writeErr(w, http.StatusConflict, "用户名已被占用")
			return
		} else if !errors.Is(err, pgx.ErrNoRows) {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if _, err := s.Auth.Pool.Exec(r.Context(),
			`UPDATE users SET username=$1 WHERE id=$2`, uname, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if body.Password != nil {
		if len(*body.Password) < passwordMinLen {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("密码至少 %d 位", passwordMinLen))
			return
		}
		hash, err := HashPassword(*body.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if _, err := s.Auth.Pool.Exec(r.Context(),
			`UPDATE users SET password_hash=$1 WHERE id=$2`, hash, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		// Admin reset revokes every session: the user re-logs-in with the
		// new password on all devices.
		if _, err := s.Auth.Pool.Exec(r.Context(),
			`DELETE FROM sessions WHERE user_id=$1`, id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		auditEvent(r.Context(), s.Auth.Pool, id, clientIP(r), r.UserAgent(), "admin_reset_password")
	}
	// PATCH returns the list-row shape in Node, not the detail companies field.
	row := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT u.id, u.email, u.display_name, u.username, u.avatar_url, u.tier, u.is_admin,
		       u.sub2api_user_id, u.created_at, u.last_login_at,
		       u.suspended_at, u.suspension_reason, u.suspended_by,
		       (SELECT COUNT(*)::int FROM company_members cm WHERE cm.user_id=u.id)
		  FROM users u WHERE u.id=$1`, id)
	user, err := scanAdminUserRow(row)
	if err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	var users, admins, free, pro, max, pending, approved, rejected, companies, agents int
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*), COUNT(*) FILTER (WHERE is_admin), COUNT(*) FILTER (WHERE tier='free'), COUNT(*) FILTER (WHERE tier='pro'), COUNT(*) FILTER (WHERE tier='max') FROM users`).Scan(&users, &admins, &free, &pro, &max); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FILTER (WHERE status='pending'), COUNT(*) FILTER (WHERE status='approved'), COUNT(*) FILTER (WHERE status='rejected') FROM waitlist`).Scan(&pending, &approved, &rejected); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM companies`).Scan(&companies); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := s.Auth.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM participants WHERE kind='agent' AND departed_at IS NULL`).Scan(&agents); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":     map[string]any{"total": users, "admins": admins, "tiers": map[string]int{"free": free, "pro": pro, "max": max}},
		"waitlist":  map[string]int{"pending": pending, "approved": approved, "rejected": rejected},
		"companies": companies, "agents": agents,
	})
}
