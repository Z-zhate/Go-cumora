// Admin user provisioning + per-user k3s pod service configuration.
// All routes sit under /admin/users and are gated by users.is_admin
// (handleAdmin dispatcher). New-account provisioning mirrors
// self-registration's validation and workspace shape so both paths
// land identical workspaces.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// handleAdminUserCreate provisions a username/password account with a
// personal workspace from the admin console.
func (s *Server) handleAdminUserCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		Tier        string `json:"tier"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	username := strings.ToLower(strings.TrimSpace(body.Username))
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !usernameRe.MatchString(username) {
		writeErr(w, http.StatusBadRequest, "用户名需为 3-32 位小写字母/数字/_/-，且以字母或数字开头")
		return
	}
	if !emailRe.MatchString(email) {
		writeErr(w, http.StatusBadRequest, "邮箱格式不正确")
		return
	}
	if len(body.Password) < passwordMinLen {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("密码至少 %d 位", passwordMinLen))
		return
	}
	tier := body.Tier
	if tier == "" {
		tier = "free"
	}
	if tier != "free" && tier != "pro" && tier != "max" {
		writeErr(w, http.StatusBadRequest, "invalid tier")
		return
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = username
	}

	ctx := r.Context()
	exists, err := emailExists(ctx, s.Auth.Pool, email)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if exists {
		writeErr(w, http.StatusConflict, "该邮箱已注册")
		return
	}
	exists, err = usernameExists(ctx, s.Auth.Pool, username)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if exists {
		writeErr(w, http.StatusConflict, "用户名已被占用")
		return
	}
	hash, err := HashPassword(body.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	userID := "u-" + newOAuthState()[:12]
	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, username, display_name, password_hash, email_verified_at, last_login_at, tier, is_admin)
		VALUES ($1,$2,$3,$4,$5,NOW(),NOW(),$6,$7)`,
		userID, email, username, displayName, hash, tier, isAllowlistedAdminEmail(email)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	companyID, err := mintPersonalWorkspace(ctx, tx, userID, email, displayName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.Agent != nil {
		_ = s.Agent.JoinAllHands(ctx, s.Redis, companyID, userID)
	}
	auditEvent(ctx, s.Auth.Pool, userID, clientIP(r), r.UserAgent(), "admin_create_user")
	writeJSON(w, http.StatusOK, map[string]any{
		"id": userID, "username": username, "email": email, "companyId": companyID, "tier": tier,
	})
}

// handleAdminUserPodConfig GETs the user's pod service configuration
// (200 null when unset — the pod path then uses global defaults).
func (s *Server) handleAdminUserPodConfig(w http.ResponseWriter, r *http.Request, id string) {
	var service string
	var model, fastModel, image *string
	var envRaw []byte
	var updatedAt time.Time
	err := s.Auth.Pool.QueryRow(r.Context(), `
		SELECT service, model, fast_model, image, env, updated_at
		  FROM user_pod_configs WHERE user_id=$1`, id).
		Scan(&service, &model, &fastModel, &image, &envRaw, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	env := map[string]string{}
	_ = json.Unmarshal(envRaw, &env)
	writeJSON(w, http.StatusOK, map[string]any{
		"userId": id, "service": service,
		"model": model, "fastModel": fastModel, "image": image,
		"env": env, "updatedAt": updatedAt.Format(time.RFC3339Nano),
	})
}

// handleAdminUserPodConfigPut upserts the user's pod service config.
func (s *Server) handleAdminUserPodConfigPut(w http.ResponseWriter, r *http.Request, id string) {
	var body struct {
		Service   string            `json:"service"`
		Model     *string           `json:"model"`
		FastModel *string           `json:"fastModel"`
		Image     *string           `json:"image"`
		Env       map[string]string `json:"env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if body.Service != "openai" && body.Service != "codex" && body.Service != "claude" {
		writeErr(w, http.StatusBadRequest, "service must be openai|codex|claude")
		return
	}
	var one int
	if err := s.Auth.Pool.QueryRow(r.Context(),
		`SELECT 1 FROM users WHERE id=$1`, id).Scan(&one); err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if body.Env == nil {
		body.Env = map[string]string{}
	}
	envJSON, _ := json.Marshal(body.Env)
	if _, err := s.Auth.Pool.Exec(r.Context(), `
		INSERT INTO user_pod_configs (user_id, service, model, fast_model, image, env, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,NOW())
		ON CONFLICT (user_id) DO UPDATE SET
			service=EXCLUDED.service, model=EXCLUDED.model, fast_model=EXCLUDED.fast_model,
			image=EXCLUDED.image, env=EXCLUDED.env, updated_at=NOW()`,
		id, body.Service, body.Model, body.FastModel, body.Image, envJSON); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
