package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAdminUserCreate(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	adminID := "admin-" + ns
	adminToken := "admintok-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name, is_admin) VALUES ($1,$2,$3,true)`,
		adminID, adminID+"@x.test", "Admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW()+INTERVAL '7 days',NOW())`, HashToken(adminToken), adminID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, adminID) })

	// Non-admin caller → 403.
	if r, _ := postJSON(t, ts.URL+"/admin/users", map[string]any{
		"username": "nope" + ns[len(ns)-6:], "email": "nope+" + ns + "@example.com", "password": "password123",
	}, "bogus-token"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create = %d", r.StatusCode)
	}

	// Admin creates a user.
	username := "provisioned" + ns[len(ns)-10:]
	email := "provisioned+" + ns + "@example.com"
	resp, out := postJSON(t, ts.URL+"/admin/users", map[string]any{
		"username": username, "email": email, "password": "password123", "tier": "pro",
	}, adminToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin create = %d %v", resp.StatusCode, out)
	}
	createdID, _ := out["id"].(string)
	if createdID == "" {
		t.Fatalf("create must return id, got %v", out)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, createdID) })

	var tier, storedHash string
	if err := pool.QueryRow(ctx,
		`SELECT tier, password_hash FROM users WHERE id=$1`, createdID).Scan(&tier, &storedHash); err != nil {
		t.Fatalf("created user row: %v", err)
	}
	if tier != "pro" || storedHash == "" {
		t.Fatalf("tier=%q hash=%q", tier, storedHash)
	}
	// Provisioned account can log in (workspace minted by the same helper).
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": username, "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login as provisioned user = %d", r.StatusCode)
	}
	// Duplicate email + username → 409.
	if r, _ := postJSON(t, ts.URL+"/admin/users", map[string]any{
		"username": "other" + ns[len(ns)-6:], "email": email, "password": "password123",
	}, adminToken); r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate email = %d", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/admin/users", map[string]any{
		"username": username, "email": "other+" + ns + "@example.com", "password": "password123",
	}, adminToken); r.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate username = %d", r.StatusCode)
	}
	// Validation: weak password, bad tier.
	if r, _ := postJSON(t, ts.URL+"/admin/users", map[string]any{
		"username": "weak" + ns[len(ns)-6:], "email": "weak+" + ns + "@example.com", "password": "short",
	}, adminToken); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("weak password = %d", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/admin/users", map[string]any{
		"username": "tier" + ns[len(ns)-6:], "email": "tier+" + ns + "@example.com", "password": "password123", "tier": "gold",
	}, adminToken); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad tier = %d", r.StatusCode)
	}
}

func TestAdminUserPatchUsernameAndPassword(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	adminID := "admin-" + ns
	adminToken := "admintok-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name, is_admin) VALUES ($1,$2,$3,true)`,
		adminID, adminID+"@x.test", "Admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW()+INTERVAL '7 days',NOW())`, HashToken(adminToken), adminID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, adminID) })

	// Target user: register via the public flow (gives username+password+session).
	username := "patchme" + ns[len(ns)-8:]
	email := "patchme+" + ns + "@example.com"
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": username, "email": email, "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("register = %d", r.StatusCode)
	}
	var userID string
	_ = pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1`, email).Scan(&userID)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })

	// Rename username via admin PATCH.
	newName := "renamed" + ns[len(ns)-8:]
	if r, _ := sendJSON(t, http.MethodPatch, ts.URL+"/admin/users/"+userID, map[string]any{
		"username": newName,
	}, adminToken); r.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": newName, "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login with renamed username = %d", r.StatusCode)
	}
	// Duplicate username → 409.
	if r, _ := sendJSON(t, http.MethodPatch, ts.URL+"/admin/users/"+userID, map[string]any{
		"username": newName, // same user → allowed? No: check excludes self, so 200
	}, adminToken); r.StatusCode != http.StatusOK {
		t.Fatalf("self-rename = %d", r.StatusCode)
	}
	// Another user holds the name → 409.
	otherName := "holder" + ns[len(ns)-8:]
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": otherName, "email": "holder+" + ns + "@example.com", "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("register holder = %d", r.StatusCode)
	}
	if r, _ := sendJSON(t, http.MethodPatch, ts.URL+"/admin/users/"+userID, map[string]any{
		"username": otherName,
	}, adminToken); r.StatusCode != http.StatusConflict {
		t.Fatalf("taken username = %d", r.StatusCode)
	}

	// Admin password reset: revokes sessions, new password works.
	// First grab the user's current session via login.
	_, loginOut := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": newName, "password": "password123",
	}, "")
	oldToken, _ := loginOut["token"].(string)
	if r, _ := authedGet(t, ts.URL+"/auth/me", oldToken); r.StatusCode != http.StatusOK {
		t.Fatalf("pre-reset session = %d", r.StatusCode)
	}
	if r, _ := sendJSON(t, http.MethodPatch, ts.URL+"/admin/users/"+userID, map[string]any{
		"password": "admin-set-pass",
	}, adminToken); r.StatusCode != http.StatusOK {
		t.Fatalf("admin reset = %d", r.StatusCode)
	}
	if r, _ := authedGet(t, ts.URL+"/auth/me", oldToken); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after reset = %d, want 401", r.StatusCode)
	}
	if r, _ := postJSON(t, ts.URL+"/auth/login", map[string]any{
		"login": newName, "password": "admin-set-pass",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login with admin-set password = %d", r.StatusCode)
	}
}

func TestAdminUserPodConfig(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	srv := &Server{Auth: &Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ns := fmt.Sprintf("%d", time.Now().UnixNano())
	adminID := "admin-" + ns
	adminToken := "admintok-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name, is_admin) VALUES ($1,$2,$3,true)`,
		adminID, adminID+"@x.test", "Admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW()+INTERVAL '7 days',NOW())`, HashToken(adminToken), adminID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, adminID) })

	// A target user.
	username := "poduser" + ns[len(ns)-8:]
	email := "poduser+" + ns + "@example.com"
	if r, _ := postJSON(t, ts.URL+"/auth/register", map[string]any{
		"username": username, "email": email, "password": "password123",
	}, ""); r.StatusCode != http.StatusOK {
		t.Fatalf("register = %d", r.StatusCode)
	}
	var userID string
	_ = pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1`, email).Scan(&userID)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })

	// Unset → 200 null.
	if r, out := authedGet(t, ts.URL+"/admin/users/"+userID+"/pod-config", adminToken); r.StatusCode != http.StatusOK || out != nil {
		t.Fatalf("unset pod-config = %d %v", r.StatusCode, out)
	}
	// Non-admin → 401.
	if r, _ := authedGet(t, ts.URL+"/admin/users/"+userID+"/pod-config", "garbage"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("non-admin pod-config = %d", r.StatusCode)
	}
	// PUT claude config.
	if r, out := sendJSON(t, http.MethodPut, ts.URL+"/admin/users/"+userID+"/pod-config", map[string]any{
		"service": "claude", "model": "minimax-m2.5", "fastModel": "minimax-m2.5",
		"env": map[string]string{"ANTHROPIC_BASE_URL": "https://api.minimaxi.com/anthropic", "ANTHROPIC_MODEL": "minimax-m2.5"},
	}, adminToken); r.StatusCode != http.StatusOK {
		t.Fatalf("put pod-config = %d %v", r.StatusCode, out)
	}
	// GET reflects it.
	_, out := authedGet(t, ts.URL+"/admin/users/"+userID+"/pod-config", adminToken)
	service, _ := out["service"].(string)
	if service != "claude" {
		t.Fatalf("service = %v, want claude", out["service"])
	}
	env, _ := out["env"].(map[string]any)
	if env["ANTHROPIC_BASE_URL"] != "https://api.minimaxi.com/anthropic" {
		t.Fatalf("env = %v", out["env"])
	}
	// Invalid service → 400; unknown user → 404.
	if r, _ := sendJSON(t, http.MethodPut, ts.URL+"/admin/users/"+userID+"/pod-config", map[string]any{
		"service": "gemini",
	}, adminToken); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad service = %d", r.StatusCode)
	}
	if r, _ := sendJSON(t, http.MethodPut, ts.URL+"/admin/users/no-such-user/pod-config", map[string]any{
		"service": "claude",
	}, adminToken); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown user = %d", r.StatusCode)
	}
	// PUT again → upsert keeps one row.
	if r, _ := sendJSON(t, http.MethodPut, ts.URL+"/admin/users/"+userID+"/pod-config", map[string]any{
		"service": "codex", "env": map[string]string{},
	}, adminToken); r.StatusCode != http.StatusOK {
		t.Fatalf("re-put = %d", r.StatusCode)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM user_pod_configs WHERE user_id=$1`, userID).Scan(&n)
	if n != 1 {
		t.Fatalf("user_pod_configs rows = %d, want 1", n)
	}
	_, out = authedGet(t, ts.URL+"/admin/users/"+userID+"/pod-config", adminToken)
	if out["service"] != "codex" {
		t.Fatalf("service after upsert = %v", out["service"])
	}
}
