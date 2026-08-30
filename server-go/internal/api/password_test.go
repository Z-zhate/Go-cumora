package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func postJSON(t *testing.T, url string, body map[string]any, token string) (*http.Response, map[string]any) {
	return sendJSON(t, http.MethodPost, url, body, token)
}

// sendJSON issues body as the given method with an optional Bearer token.
func sendJSON(t *testing.T, method, url string, body map[string]any, token string) (*http.Response, map[string]any) {
	t.Helper()
	buf, _ := json.Marshal(body)
	req, err := http.NewRequest(method, url, bytes.NewReader(buf))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func authedGet(t *testing.T, url, token string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "bcrypt:") {
		t.Fatalf("hash must carry bcrypt prefix, got %q", h)
	}
	if !VerifyPassword(h, "s3cret-pass") {
		t.Fatal("correct password must verify")
	}
	if VerifyPassword(h, "wrong-pass") {
		t.Fatal("wrong password must not verify")
	}
	if VerifyPassword("scrypt:abc:def", "x") {
		t.Fatal("legacy non-bcrypt hashes must never verify")
	}
	if VerifyPassword("", "x") {
		t.Fatal("empty stored hash must never verify")
	}
}

func TestRegisterAndLogin(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	email := "alice+" + ns + "@example.com"
	username := "alice" + ns

	// Register: 200, session + workspace minted.
	resp, out := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": username, "email": email, "password": "password123",
	}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("register = %d %v", resp.StatusCode, out)
	}
	regToken, _ := out["token"].(string)
	companyID, _ := out["companyId"].(string)
	if regToken == "" || companyID == "" {
		t.Fatalf("register must return token+companyId, got %v", out)
	}

	var userID, storedUsername, storedHash string
	if err := pool.QueryRow(ctx, `
		SELECT id, username, password_hash FROM users WHERE LOWER(email)=$1`, email).
		Scan(&userID, &storedUsername, &storedHash); err != nil {
		t.Fatalf("user row: %v", err)
	}
	if storedUsername != username {
		t.Fatalf("username = %q, want %q", storedUsername, username)
	}
	if !strings.HasPrefix(storedHash, "bcrypt:") {
		t.Fatalf("password_hash must be bcrypt, got %q", storedHash)
	}
	var role string
	if err := pool.QueryRow(ctx, `
		SELECT role FROM company_members WHERE company_id=$1 AND user_id=$2`, companyID, userID).Scan(&role); err != nil {
		t.Fatalf("company membership: %v", err)
	}
	if role != "owner" {
		t.Fatalf("role = %q, want owner", role)
	}
	var pcount int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM participants WHERE id=$1 AND company_id=$2`, userID, companyID).Scan(&pcount); err != nil {
		t.Fatal(err)
	}
	if pcount != 1 {
		t.Fatalf("participant rows = %d, want 1", pcount)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, userID, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	})

	// Register session is immediately usable.
	if r, _ := authedGet(t, ts.URL+"/auth/me", regToken); r.StatusCode != http.StatusOK {
		t.Fatalf("register session /auth/me = %d", r.StatusCode)
	}

	// Login by username.
	resp, out = postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": username, "password": "password123",
	}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login by username = %d %v", resp.StatusCode, out)
	}
	loginToken, _ := out["token"].(string)
	if loginToken == "" || loginToken == regToken {
		t.Fatalf("login must mint a fresh token, got %v", out)
	}
	if out["companyId"] != companyID {
		t.Fatalf("login companyId = %v, want %s", out["companyId"], companyID)
	}

	// Login by email, case-insensitive.
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": strings.ToUpper(email), "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login by uppercased email = %d", r.StatusCode)
	}

	// Wrong password + unknown user → 401 with generic message (no enumeration).
	if r, out := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": username, "password": "wrong-password",
	}, ""); r.StatusCode != http.StatusUnauthorized || out["error"] != "用户名/邮箱或密码错误" {
		t.Fatalf("wrong password = %d %v", r.StatusCode, out)
	}
	if r, out := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": "nobody" + ns, "password": "whatever123",
	}, ""); r.StatusCode != http.StatusUnauthorized || out["error"] != "用户名/邮箱或密码错误" {
		t.Fatalf("unknown user = %d %v", r.StatusCode, out)
	}

	// Registration conflicts + validation.
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": "another" + ns[len(ns)-8:], "email": email, "password": "password123",
	}, ""); r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate email register = %d", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": username, "email": "other+" + ns + "@example.com", "password": "password123",
	}, ""); r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate username register = %d", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": "Bad!Name", "email": "bad+" + ns + "@example.com", "password": "password123",
	}, ""); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad username register = %d", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": "shorty" + ns[len(ns)-6:], "email": "weak+" + ns + "@example.com", "password": "short",
	}, ""); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("weak password register = %d", r.StatusCode)
	}
}

func TestLoginLockout(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	email := "lock+" + ns + "@example.com"
	username := "lock" + ns
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": username, "email": email, "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("register = %d", r.StatusCode)
	}
	var userID string
	_ = pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1`, email).Scan(&userID)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })

	// lockoutAfter consecutive failures → 429.
	var lastCode int
	for i := 0; i <= lockoutAfter; i++ {
		r, out := postJSON(t, ts.URL+"/auth/login", map[string]any{
			"login": username, "password": "wrong-password",
		}, "")
		lastCode = r.StatusCode
		if r.StatusCode != http.StatusUnauthorized && r.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("attempt %d = %d %v", i, r.StatusCode, out)
		}
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after %d failures, got %d", lockoutAfter, lastCode)
	}
	// Correct password is also refused while locked.
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": username, "password": "password123",
	}, ""); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("correct password while locked = %d", r.StatusCode)
	}
}

func TestMePassword(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Legacy OAuth user: no password_hash, existing session.
	userID, _, token := seedAuthFixture(t, pool, ctx)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })

	// Set a first password without a current one (OAuth → password bridge).
	if r, out := postJSON(t, ts.URL+"/me/password", map[string]any{
		"newPassword": "brand-new-pass",
	}, token); r.StatusCode != http.StatusOK {
		t.Fatalf("set first password = %d %v", r.StatusCode, out)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1`, userID).Scan(&stored); err != nil || !strings.HasPrefix(stored, "bcrypt:") {
		t.Fatalf("stored hash after set: %q %v", stored, err)
	}
	// The new password now logs in.
	email := userID + "@poc.test"
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": email, "password": "brand-new-pass",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login with new password = %d", r.StatusCode)
	}
	// Wrong current password → 401.
	if r, _ := postJSON(t, ts.URL+"/me/password", map[string]any{
		"currentPassword": "nope", "newPassword": "another-pass",
	}, token); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong current password = %d", r.StatusCode)
	}
	// Correct current password → 200.
	if r, _ := postJSON(t, ts.URL+"/me/password", map[string]any{
		"currentPassword": "brand-new-pass", "newPassword": "changed-pass",
	}, token); r.StatusCode != http.StatusOK {
		t.Fatalf("change password = %d", r.StatusCode)
	}
}

func TestResetPasswordFlow(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "")
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	email := "reset+" + ns + "@example.com"
	username := "reset" + ns
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": username, "email": email, "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("register = %d", r.StatusCode)
	}
	var userID string
	_ = pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1`, email).Scan(&userID)
	// A pre-existing session that must be revoked by the reset.
	sessToken := "reset-sess-" + ns
	_, _ = pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW()+INTERVAL '30 days',NOW())`, HashToken(sessToken), userID)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })

	// Request reset for a known email → row minted; unknown email → still 200.
	if r, _ := postJSON(t, ts.URL+"/auth/request-reset", map[string]any{"email": email}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("request-reset = %d", r.StatusCode)
	}
	var tokCount int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM password_reset_tokens WHERE user_id=$1`, userID).Scan(&tokCount)
	if tokCount != 1 {
		t.Fatalf("reset token rows = %d, want 1", tokCount)
	}
	if r, _ := postJSON(t, ts.URL+"/auth/request-reset", map[string]any{"email": "ghost+" + ns + "@example.com"}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("request-reset unknown = %d", r.StatusCode)
	}

	// Consume the token via the real handler path: mint one directly (the raw
	// token travels only by email, which the mock sender discards).
	raw, hash := newResetToken()
	_, _ = pool.Exec(ctx, `
		INSERT INTO password_reset_tokens (token_hash, user_id, email, expires_at)
		VALUES ($1,$2,$3,NOW()+make_interval(mins => 30))`, hash, userID, email)

	if r, out := postJSON(t, ts.URL+"/auth/reset-password", map[string]any{
		"token": raw, "password": "reset-new-pass",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("reset-password = %d %v", r.StatusCode, out)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1`, userID).Scan(&stored); err != nil || !VerifyPassword(stored, "reset-new-pass") {
		t.Fatalf("password after reset: %q %v", stored, err)
	}
	// All sessions revoked → old session dead.
	if r, _ := authedGet(t, ts.URL+"/auth/me", sessToken); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after reset = %d, want 401", r.StatusCode)
	}
	// New password logs in.
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": email, "password": "reset-new-pass",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login after reset = %d", r.StatusCode)
	}
	// Token reuse → 400 (one-shot).
	if r, _ := postJSON(t, ts.URL+"/auth/reset-password", map[string]any{
		"token": raw, "password": "again-new-pass",
	}, ""); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("reset token reuse = %d", r.StatusCode)
	}
	// Expired token → 400.
	raw2, hash2 := newResetToken()
	_, _ = pool.Exec(ctx, `
		INSERT INTO password_reset_tokens (token_hash, user_id, email, expires_at)
		VALUES ($1,$2,$3,NOW()-make_interval(mins => 1))`, hash2, userID, email)
	if r, _ := postJSON(t, ts.URL+"/auth/reset-password", map[string]any{
		"token": raw2, "password": "expired-new-pass",
	}, ""); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expired token = %d", r.StatusCode)
	}
}
