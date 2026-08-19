package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// mockOAuthServer fakes the Google token + userinfo endpoints so the
// callback flow can be exercised without real credentials.
func mockOAuthServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") == "" {
			http.Error(w, `{"error":"bad code"}`, 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-token", "token_type": "Bearer"})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub": "google-sub-123", "email": "alice@example.com",
			"email_verified": true, "name": "Alice", "picture": "https://x.test/a.png",
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestOAuthCallbackFlow: start mints a state + 302s; callback exchanges
// the mock code, resolves the profile, creates the user + identity +
// session, and redirects with the token. Second login reuses the user
// via identity link (no duplicate).
func TestOAuthCallbackFlow(t *testing.T) {
	mock := mockOAuthServer(t)
	os.Setenv("GOOGLE_CLIENT_ID", "cid")
	os.Setenv("GOOGLE_CLIENT_SECRET", "csec")
	t.Cleanup(func() {
		os.Unsetenv("GOOGLE_CLIENT_ID")
		os.Unsetenv("GOOGLE_CLIENT_SECRET")
	})
	// Point the google config at the mock by overriding the config map.
	cfg := buildOAuthConfigs()
	cfg["google"] = oauthProviderConfig{
		ClientID: "cid", ClientSecret: "csec",
		AuthorizeURL: mock.URL + "/auth", TokenURL: mock.URL + "/token",
		ProfileURL: mock.URL + "/userinfo", Scope: "openid email profile",
		RedirectPath: "/auth/callback/google",
	}
	oauthConfigs = cfg

	pool, r, ctx := testStack(t)
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}, Redis: r}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Step 1: start → 302 to the provider with a state param (no
	// redirect following — the mock /auth endpoint doesn't exist).
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Get(ts.URL + "/auth/start/google")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 {
		t.Fatalf("start status %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Host != mock.URL[7:] && !strings.HasPrefix(loc.String(), mock.URL) {
		t.Fatalf("start location: %s", loc)
	}
	state := loc.Query().Get("state")
	if state == "" {
		t.Fatal("no state param")
	}

	// Step 2: callback with the state + code.
	resp2, err := noRedirect.Get(ts.URL + "/auth/callback/google?state=" + state + "&code=abc123")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 302 {
		t.Fatalf("callback status %d", resp2.StatusCode)
	}
	cbLoc := resp2.Header.Get("Location")
	if !strings.Contains(cbLoc, "token=") {
		t.Fatalf("callback location missing token: %s", cbLoc)
	}
	token := strings.Split(strings.Split(cbLoc, "token=")[1], "&")[0]

	// User + identity + session rows exist.
	var userID, email string
	if err := pool.QueryRow(ctx, `SELECT id, email FROM users WHERE LOWER(email)='alice@example.com'`).Scan(&userID, &email); err != nil {
		t.Fatalf("user row: %v", err)
	}
	if email != "alice@example.com" {
		t.Fatalf("email = %q", email)
	}
	var identCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM user_identities WHERE provider='google' AND provider_id='google-sub-123'`).Scan(&identCount); err != nil {
		t.Fatal(err)
	}
	if identCount != 1 {
		t.Fatalf("identities = %d", identCount)
	}
	// Session resolves.
	uid, err := srv.Auth.ResolveSession(ctx, token)
	if err != nil || uid != userID {
		t.Fatalf("session resolve: uid=%q err=%v", uid, err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM user_identities WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	})

	// Login again → identity path reuses the same user.
	resp3, err := noRedirect.Get(ts.URL + "/auth/start/google")
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	loc3, _ := url.Parse(resp3.Header.Get("Location"))
	state3 := loc3.Query().Get("state")
	resp4, err := noRedirect.Get(ts.URL + "/auth/callback/google?state=" + state3 + "&code=again")
	if err != nil {
		t.Fatal(err)
	}
	resp4.Body.Close()
	cbLoc4 := resp4.Header.Get("Location")
	if !strings.Contains(cbLoc4, "token=") {
		t.Fatalf("second login: %s", cbLoc4)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE LOWER(email)='alice@example.com'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("duplicate user created: %d", count)
	}
	t.Logf("OAuth flow OK: user=%s token=%s… second login reused", userID, token[:8])
}

// TestOAuthStateSingleUse: replaying the same state → invalid_state.
func TestOAuthStateSingleUse(t *testing.T) {
	pool, r, ctx := testStack(t)
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}, Redis: r}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	state := newOAuthState()
	raw, _ := json.Marshal(oauthStateData{Provider: "google"})
	_ = r.Set(ctx, oauthStateKey(state), string(raw), time.Minute)
	// Config not set → callback redirects with oauth_not_configured (the
	// 503 path), but the state is consumed first only after config check
	// — here we just verify unknown state handling with config stubbed.
	os.Setenv("GOOGLE_CLIENT_ID", "cid")
	os.Setenv("GOOGLE_CLIENT_SECRET", "csec")
	t.Cleanup(func() {
		os.Unsetenv("GOOGLE_CLIENT_ID")
		os.Unsetenv("GOOGLE_CLIENT_SECRET")
	})
	// No mock token server → exchange fails → error redirect; but the
	// state was consumed (GETDEL). Replay should now be invalid_state.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, _ := noRedirect.Get(ts.URL + "/auth/callback/google?state=" + state + "&code=x")
	resp.Body.Close()
	resp2, _ := noRedirect.Get(ts.URL + "/auth/callback/google?state=" + state + "&code=y")
	resp2.Body.Close()
	if !strings.Contains(resp2.Header.Get("Location"), "invalid_state") {
		t.Fatalf("replayed state: %s", resp2.Header.Get("Location"))
	}
	t.Log("state single-use OK")
}
