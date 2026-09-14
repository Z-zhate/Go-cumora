// Username/password auth — coexists with the untouched OAuth flow.
//
// New public endpoints: POST /auth/register, POST /auth/login,
// POST /auth/request-reset, POST /auth/reset-password; authenticated
// POST /me/password (lets legacy OAuth users set a password, which is
// also the bridge into the OAuth identity system: once a password user
// signs in via Google/Apple with the same email, findOrCreateOAuthUser
// path B links the identity to the existing account).
//
// Passwords are hashed with bcrypt, stored as "bcrypt:<hash>". Login
// throttling rides the pre-existing auth_attempts table (sliding window
// per email+ip, consecutive-failure lockout per email); audit_events
// records signup/login/login_failed/password_reset.
package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

const (
	passwordMinLen = 8
	resetTokenTTL  = 30 * time.Minute

	// throttle window: failures older than this stop counting.
	throttleWindow = 15 * time.Minute
	// consecutive failures on one email inside the window → lockout.
	lockoutAfter = 6
	// failures for (email, ip) inside the window → rate limit.
	rateLimitAfter = 12
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,31}$`)
var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// jsonDecode decodes a JSON request body into v.
func jsonDecode(r *http.Request, v any) error {
	return json.NewDecoder(r.Body).Decode(v)
}

// HashPassword returns the "bcrypt:<hash>" stored form.
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return "bcrypt:" + string(h), nil
}

// VerifyPassword checks a stored hash against a candidate password.
// Non-bcrypt stored values (legacy rows) never verify.
func VerifyPassword(stored, pw string) bool {
	if !strings.HasPrefix(stored, "bcrypt:") {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(strings.TrimPrefix(stored, "bcrypt:")), []byte(pw)) == nil
}

// newResetToken mints a raw reset token; returns (raw, hash).
func newResetToken() (string, string) {
	var b [32]byte
	_, _ = rand.Read(b[:])
	raw := base64.RawURLEncoding.EncodeToString(b[:])
	return raw, HashToken(raw)
}

// mintSession inserts a session row (OAuth parity: 30-day expiry, raw token
// never persisted) and returns the raw token.
func (s *Server) mintSession(ctx context.Context, userID, ip, userAgent string) (string, error) {
	rawToken := newOAuthState() + newOAuthState()
	if _, err := s.Auth.Pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at, ip, user_agent)
		VALUES ($1,$2,NOW()+INTERVAL '30 days',NOW(),$3,$4)`,
		HashToken(rawToken), userID, ip, userAgent); err != nil {
		return "", err
	}
	return rawToken, nil
}

// companyOfUser resolves the user's first company (boot-state parity with OAuth).
func (s *Server) companyOfUser(ctx context.Context, userID string) string {
	companyID := ""
	_ = s.Auth.Pool.QueryRow(ctx,
		`SELECT company_id FROM company_members WHERE user_id=$1 ORDER BY joined_at LIMIT 1`, userID).Scan(&companyID)
	return companyID
}

func auditEvent(ctx context.Context, pool *pgxpool.Pool, userID, ip, userAgent, kind string) {
	_, _ = pool.Exec(ctx, `
		INSERT INTO audit_events (user_id, ip, user_agent, kind, detail)
		VALUES ($1,$2,$3,$4,'{}'::jsonb)`,
		nullableString(userID), nullableString(ip), nullableString(userAgent), kind)
}

func recordAuthAttempt(ctx context.Context, pool *pgxpool.Pool, email, ip, reason string, success bool) {
	_, _ = pool.Exec(ctx, `
		INSERT INTO auth_attempts (email, ip, success, reason)
		VALUES ($1,$2,$3,$4)`,
		nullableString(email), nullableString(ip), success, reason)
}

// throttleResult reports whether a login attempt must be blocked.
type throttleResult struct {
	blocked bool
	reason  string // 'rate_limited' | 'locked'
}

// checkThrottle enforces the sliding-window rate limit and the per-email
// consecutive-failure lockout before a password is even verified.
func checkThrottle(ctx context.Context, pool *pgxpool.Pool, email, ip string) throttleResult {
	var rate int
	_ = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM auth_attempts
		 WHERE success=false AND email=$1 AND ip=$2 AND created_at > NOW()-make_interval(mins => $3)`,
		email, ip, int(throttleWindow.Minutes())).Scan(&rate)
	if rate >= rateLimitAfter {
		return throttleResult{blocked: true, reason: "rate_limited"}
	}
	var consecutive int
	_ = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM auth_attempts
		 WHERE success=false AND email=$1 AND created_at > NOW()-make_interval(mins => $2)`,
		email, int(throttleWindow.Minutes())).Scan(&consecutive)
	if consecutive >= lockoutAfter {
		return throttleResult{blocked: true, reason: "locked"}
	}
	return throttleResult{}
}

// userAuthRow is the login lookup surface.
type userAuthRow struct {
	ID           string
	PasswordHash *string
	SuspendedAt  *time.Time
}

// findUserByLogin resolves a login identifier (username or email, both
// case-insensitive) to a user, excluding soft-deleted accounts.
func findUserByLogin(ctx context.Context, pool *pgxpool.Pool, login string) (*userAuthRow, error) {
	var u userAuthRow
	err := pool.QueryRow(ctx, `
		SELECT id, password_hash, suspended_at FROM users
		 WHERE deleted_at IS NULL AND (LOWER(email)=$1 OR LOWER(username)=$1)
		 LIMIT 1`, strings.ToLower(strings.TrimSpace(login))).Scan(&u.ID, &u.PasswordHash, &u.SuspendedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// emailExists reports whether any user (deleted or not) holds the email.
func emailExists(ctx context.Context, pool *pgxpool.Pool, email string) (bool, error) {
	var id string
	err := pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1 LIMIT 1`, email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// usernameExists reports whether any user holds the username.
func usernameExists(ctx context.Context, pool *pgxpool.Pool, username string) (bool, error) {
	var id string
	err := pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(username)=$1 LIMIT 1`, username).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// mintPersonalWorkspace creates the user's personal company + owner
// membership + human participant inside tx (OAuth Path C parity).
// Returns the new company id. Used by self-registration AND admin
// provisioning so both land the same workspace shape.
func mintPersonalWorkspace(ctx context.Context, tx pgx.Tx, userID, email, displayName string) (string, error) {
	companyID := "co-" + shortID()
	slugSeed := slugify(strings.SplitN(email, "@", 2)[0])
	if slugSeed == "" || slugSeed == "-" {
		slugSeed = "workspace"
	}
	finalSlug := slugSeed
	inserted := false
	for range 3 {
		var insertedID string
		err := tx.QueryRow(ctx, `
			INSERT INTO companies (id, name, slug, owner_user_id) VALUES ($1,$2,$3,$4)
			ON CONFLICT (slug) DO NOTHING RETURNING id`,
			companyID, displayName+"'s workspace", finalSlug, userID).Scan(&insertedID)
		if err == nil {
			inserted = true
			break
		}
		if err != pgx.ErrNoRows {
			return "", err
		}
		finalSlug = slugSeed + "-" + shortID()[:4]
		companyID = "co-" + shortID()
	}
	if !inserted {
		return "", fmt.Errorf("company slug collision")
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'owner')`,
		companyID, userID); err != nil {
		return "", err
	}
	initial := strings.ToUpper(string([]rune(displayName)[:1]))
	if _, err := tx.Exec(ctx, `
		INSERT INTO participants (id, kind, name, role, initial, avatar_bg, avatar_url, status, company_id)
		VALUES ($1,'human',$2,NULL,$3,'#FF8870',NULL,'avail',$4)
		ON CONFLICT (id, company_id) DO NOTHING`,
		userID, displayName, initial, companyID); err != nil {
		return "", err
	}
	return companyID, nil
}

// handleRegister creates a user with username/email/password plus their
// personal workspace (OAuth Path C parity), then returns a session.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	}
	if err := jsonDecode(r, &body); err != nil {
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
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = username
	}

	ctx := r.Context()
	// The email is already an account (OAuth or password). Merge path:
	// OAuth users set a password via /me/password after signing in; a
	// password user is auto-linked when they later use OAuth with the
	// same email. Either way, refuse a second registration.
	exists, err := emailExists(ctx, s.Auth.Pool, email)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if exists {
		writeErr(w, http.StatusConflict, "该邮箱已注册，请直接登录")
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

	// Create user + personal workspace in one transaction (OAuth Path C parity).
	userID := "u-" + newOAuthState()[:12]
	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, username, display_name, password_hash, email_verified_at, last_login_at, is_admin)
		VALUES ($1,$2,$3,$4,$5,NOW(),NOW(),$6)`,
		userID, email, username, displayName, hash, isAllowlistedAdminEmail(email)); err != nil {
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
	auditEvent(ctx, s.Auth.Pool, userID, clientIP(r), r.UserAgent(), "signup")

	rawToken, err := s.mintSession(ctx, userID, clientIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": rawToken, "companyId": companyID})
}

// handleLogin authenticates a username/email + password and mints a session.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if err := jsonDecode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	login := strings.ToLower(strings.TrimSpace(body.Login))
	if login == "" || body.Password == "" {
		writeErr(w, http.StatusBadRequest, "请输入用户名/邮箱和密码")
		return
	}
	ctx := r.Context()
	ip := clientIP(r)

	if tr := checkThrottle(ctx, s.Auth.Pool, login, ip); tr.blocked {
		msg := "尝试过于频繁，请稍后再试"
		if tr.reason == "locked" {
			msg = "密码错误次数过多，账号已临时锁定，请稍后再试"
		}
		recordAuthAttempt(ctx, s.Auth.Pool, login, ip, tr.reason, false)
		writeErr(w, http.StatusTooManyRequests, msg)
		return
	}

	user, err := findUserByLogin(ctx, s.Auth.Pool, login)
	reason := "bad_password"
	if errors.Is(err, pgx.ErrNoRows) {
		reason = "unknown_email"
		recordAuthAttempt(ctx, s.Auth.Pool, login, ip, reason, false)
		writeErr(w, http.StatusUnauthorized, "用户名/邮箱或密码错误")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if user.SuspendedAt != nil {
		writeErr(w, http.StatusForbidden, "账号已被停用")
		return
	}
	if user.PasswordHash == nil || !VerifyPassword(*user.PasswordHash, body.Password) {
		recordAuthAttempt(ctx, s.Auth.Pool, login, ip, reason, false)
		auditEvent(ctx, s.Auth.Pool, user.ID, ip, r.UserAgent(), "login_failed")
		writeErr(w, http.StatusUnauthorized, "用户名/邮箱或密码错误")
		return
	}

	recordAuthAttempt(ctx, s.Auth.Pool, login, ip, "ok", true)
	_, _ = s.Auth.Pool.Exec(ctx, `UPDATE users SET last_login_at=NOW() WHERE id=$1`, user.ID)
	auditEvent(ctx, s.Auth.Pool, user.ID, ip, r.UserAgent(), "login")

	rawToken, err := s.mintSession(ctx, user.ID, ip, r.UserAgent())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": rawToken, "companyId": s.companyOfUser(ctx, user.ID)})
}

// webBaseURL is the frontend origin used to build reset links.
func webBaseURL() string {
	return envOr("CGPOOL_WEB_BASE_URL", "http://localhost:5180")
}

// handleRequestReset mints a password-reset token and emails the link.
// Always 200 — response must not reveal whether the email exists.
func (s *Server) handleRequestReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := jsonDecode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if !emailRe.MatchString(email) {
		writeErr(w, http.StatusBadRequest, "邮箱格式不正确")
		return
	}
	ctx := r.Context()

	var userID string
	err := s.Auth.Pool.QueryRow(ctx,
		`SELECT id FROM users WHERE LOWER(email)=$1 AND deleted_at IS NULL LIMIT 1`, email).Scan(&userID)
	if err != nil { // unknown email: still report success (no enumeration)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	raw, hash := newResetToken()
	if _, err := s.Auth.Pool.Exec(ctx, `
		INSERT INTO password_reset_tokens (token_hash, user_id, email, expires_at)
		VALUES ($1,$2,$3,NOW()+make_interval(mins => $4))`,
		hash, userID, email, int(resetTokenTTL.Minutes())); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	link := webBaseURL() + "/#resetToken=" + raw + "&email=" + email
	emailBody := "点击以下链接重置你的 Cgpool 密码（30 分钟内有效）：\n\n" + link + "\n\n如果这不是你发起的操作，请忽略此邮件。"
	_, serr := agent.EmailSenderFromEnv().Send(ctx, "Cgpool <noreply@cgpool.ai>",
		"重置你的 Cgpool 密码", emailBody, []string{email}, nil, "", "", "reset-"+hash[:24])
	if serr != nil {
		log.Printf("[auth] reset email failed user=%s err=%v", userID, serr)
	}
	// Mock sender (no RESEND_API_KEY) discards the body — log the link so
	// local development can still complete the flow.
	if os.Getenv("RESEND_API_KEY") == "" {
		log.Printf("[auth] password reset link for %s: %s", email, link)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleResetPassword consumes a reset token and sets the new password,
// revoking every existing session (a reset invalidates all devices).
func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := jsonDecode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if len(body.Password) < passwordMinLen {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("密码至少 %d 位", passwordMinLen))
		return
	}
	ctx := r.Context()
	hash, err := HashPassword(body.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	err = tx.QueryRow(ctx, `
		SELECT user_id FROM password_reset_tokens
		 WHERE token_hash=$1 AND used_at IS NULL AND expires_at > NOW()`,
		HashToken(body.Token)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusBadRequest, "重置链接无效或已过期")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE password_reset_tokens SET used_at=NOW() WHERE token_hash=$1`, HashToken(body.Token)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash=$1 WHERE id=$2`, hash, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	auditEvent(ctx, s.Auth.Pool, userID, clientIP(r), r.UserAgent(), "password_reset")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMePassword sets/changes the caller's password. Legacy OAuth users
// (password_hash NULL) set one without a current password; everyone else
// must prove the current password.
func (s *Server) handleMePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := jsonDecode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	if len(body.NewPassword) < passwordMinLen {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("密码至少 %d 位", passwordMinLen))
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(userKey).(string)

	var stored *string
	if err := s.Auth.Pool.QueryRow(ctx,
		`SELECT password_hash FROM users WHERE id=$1`, userID).Scan(&stored); err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if stored != nil && !VerifyPassword(*stored, body.CurrentPassword) {
		writeErr(w, http.StatusUnauthorized, "当前密码错误")
		return
	}
	hash, err := HashPassword(body.NewPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := s.Auth.Pool.Exec(ctx,
		`UPDATE users SET password_hash=$1 WHERE id=$2`, hash, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	auditEvent(ctx, s.Auth.Pool, userID, clientIP(r), r.UserAgent(), "password_change")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
