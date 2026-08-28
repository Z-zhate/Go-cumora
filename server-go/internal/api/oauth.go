// OAuth2 Google/GitHub flow (server/src/oauth.ts parity, minimal
// complete loop): /auth/start/:provider mints a Redis state token and
// 302s to the provider; /auth/callback/:provider exchanges the code,
// fetches a verified profile, find-or-creates the user (identity link /
// email auto-link / new user), mints a session, and 302s to the app
// with the bearer token. Providers without env credentials stay 503.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
	"github.com/jackc/pgx/v5"
)

// oauthStateTTL mirrors oauth.ts createState's 5-minute window.
const oauthStateTTL = 5 * time.Minute

type oauthProviderConfig struct {
	ClientID     string
	ClientSecret string
	AuthorizeURL string
	TokenURL     string
	ProfileURL   string
	Scope        string
	RedirectPath string
}

// oauthConfigs is a package-level map variable so tests can point the
// providers at a mock server; buildOAuthConfigs re-reads env.
var oauthConfigs = buildOAuthConfigs()

func buildOAuthConfigs() map[string]oauthProviderConfig {
	return map[string]oauthProviderConfig{
		"google": {
			ClientID:     envOr("GOOGLE_CLIENT_ID", ""),
			ClientSecret: envOr("GOOGLE_CLIENT_SECRET", ""),
			AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:     "https://oauth2.googleapis.com/token",
			ProfileURL:   "https://openidconnect.googleapis.com/v1/userinfo",
			Scope:        "openid email profile",
			RedirectPath: "/auth/callback/google",
		},
		"github": {
			ClientID:     envOr("GITHUB_CLIENT_ID", ""),
			ClientSecret: envOr("GITHUB_CLIENT_SECRET", ""),
			AuthorizeURL: "https://github.com/login/oauth/authorize",
			TokenURL:     "https://github.com/login/oauth/access_token",
			ProfileURL:   "https://api.github.com/user",
			Scope:        "read:user user:email",
			RedirectPath: "/auth/callback/github",
		},
	}
}

func oauthStateKey(state string) string {
	sum := sha256.Sum256([]byte(state))
	return "oauth:state:" + base64.RawURLEncoding.EncodeToString(sum[:])
}

// oauthStateData is what createState persists (provider + optional
// return URL + invite token).
type oauthStateData struct {
	Provider    string `json:"provider"`
	ReturnURL   string `json:"returnUrl"`
	InviteToken string `json:"inviteToken"`
}

func newOAuthState() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// handleAuthStart mints a state token and 302s to the provider
// (oauth.ts authorizeUrl parity, including Google prompt=select_account).
func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	provider := strings.Trim(strings.TrimPrefix(r.URL.Path, "/auth/start/"), "/")
	provider = strings.Split(provider, "/")[0]
	cfg, ok := oauthConfigs[provider]
	if !ok {
		writeErr(w, 404, "unknown provider")
		return
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		writeErr(w, 503, provider+" oauth not configured")
		return
	}
	if s.Redis == nil {
		writeErr(w, 503, provider+" oauth not configured")
		return
	}
	state := newOAuthState()
	data := oauthStateData{
		Provider:  provider,
		ReturnURL: r.URL.Query().Get("returnUrl"),
	}
	if inv := r.URL.Query().Get("inviteToken"); inv != "" {
		data.InviteToken = inv
	}
	raw, _ := json.Marshal(data)
	_ = s.Redis.Set(r.Context(), oauthStateKey(state), string(raw), oauthStateTTL)

	redirect := r.URL.Query().Get("redirect")
	if redirect == "" {
		redirect = "http://localhost:8787"
	}
	base, _ := url.Parse(redirect)
	base.Path = cfg.RedirectPath
	params := url.Values{}
	params.Set("client_id", cfg.ClientID)
	params.Set("redirect_uri", base.String())
	params.Set("response_type", "code")
	params.Set("scope", cfg.Scope)
	params.Set("state", state)
	if provider == "google" {
		params.Set("prompt", "select_account")
		params.Set("access_type", "online")
	}
	http.Redirect(w, r, cfg.AuthorizeURL+"?"+params.Encode(), http.StatusFound)
}

// handleAuthCallback exchanges the code, resolves the profile,
// find-or-creates the user, and redirects with the bearer token
// (oauth.ts handleCallback + findOrCreateUserByProfile parity).
func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	provider := strings.Trim(strings.TrimPrefix(r.URL.Path, "/auth/callback/"), "/")
	provider = strings.Split(provider, "/")[0]
	cfg, ok := oauthConfigs[provider]
	if !ok {
		writeErr(w, 404, "unknown provider")
		return
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" || s.Redis == nil {
		http.Redirect(w, r, "/#error=oauth_not_configured", http.StatusFound)
		return
	}
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if errMsg := r.URL.Query().Get("error"); errMsg != "" {
		http.Redirect(w, r, "/#error="+url.QueryEscape(errMsg), http.StatusFound)
		return
	}
	// Single-use state consume (GETDEL parity).
	dataRaw, err := s.Redis.Get(r.Context(), oauthStateKey(state))
	if err != nil || dataRaw == "" {
		http.Redirect(w, r, "/#error=invalid_state", http.StatusFound)
		return
	}
	_ = s.Redis.Del(r.Context(), oauthStateKey(state))
	var st oauthStateData
	if json.Unmarshal([]byte(dataRaw), &st) != nil || st.Provider != provider {
		http.Redirect(w, r, "/#error=invalid_state", http.StatusFound)
		return
	}

	// Exchange code → token.
	tok, err := exchangeOAuthCode(r.Context(), cfg, code, st.Provider)
	if err != nil {
		http.Redirect(w, r, "/#error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	// Fetch + normalize the verified profile.
	profile, err := fetchOAuthProfile(r.Context(), st.Provider, cfg, tok)
	if err != nil {
		http.Redirect(w, r, "/#error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	// Find-or-create the user (identity / email / new).
	// Waitlist / allowlist gate BEFORE user resolution (oauth.ts Path C):
	// a brand-new identity is enqueued instead of provisioned when the
	// waitlist is on and the email isn't an allow-listed admin.
	enqueued := false
	if s.oauthNewIdentity(r.Context(), st.Provider, profile) {
		on, _ := s.waitlistEnabled(r.Context())
		if on && !isAllowlistedAdminEmail(profile.Email) {
			if err := s.enqueueWaitlistEntry(r.Context(), st.Provider, profile); err != nil {
				http.Redirect(w, r, "/#error="+url.QueryEscape(err.Error()), http.StatusFound)
				return
			}
			enqueued = true
		}
	}
	if enqueued {
		http.Redirect(w, r, "/#waitlist=1&email="+url.QueryEscape(profile.Email), http.StatusFound)
		return
	}

	userID, err := s.findOrCreateOAuthUser(r.Context(), st.Provider, profile, st.InviteToken)
	if err != nil {
		http.Redirect(w, r, "/#error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}

	// Suspended-account gate (oauth.ts suspended branch): no session is
	// minted; the renderer shows the "account suspended" screen.
	var suspendedAt *time.Time
	var suspReason *string
	if err := s.Auth.Pool.QueryRow(r.Context(),
		`SELECT suspended_at, suspension_reason FROM users WHERE id=$1`, userID).Scan(&suspendedAt, &suspReason); err == nil && suspendedAt != nil {
		dest := "/#suspended=1&email=" + url.QueryEscape(profile.Email)
		if suspReason != nil && *suspReason != "" {
			dest += "&reason=" + url.QueryEscape(*suspReason)
		}
		http.Redirect(w, r, dest, http.StatusFound)
		return
	}
	// Mint a session (sessions token_hash parity with login).
	rawToken := newOAuthState() + newOAuthState()
	if _, err := s.Auth.Pool.Exec(r.Context(), `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at, ip, user_agent)
		VALUES ($1,$2,NOW()+INTERVAL '30 days',NOW(),$3,$4)`,
		HashToken(rawToken), userID, clientIP(r), r.UserAgent()); err != nil {
		http.Redirect(w, r, "/#error=session_failed", http.StatusFound)
		return
	}
	// Best-effort company resolution for the app's boot state.
	companyID := ""
	_ = s.Auth.Pool.QueryRow(r.Context(),
		`SELECT company_id FROM company_members WHERE user_id=$1 ORDER BY created_at LIMIT 1`, userID).Scan(&companyID)
	http.Redirect(w, r, "/#token="+rawToken+"&companyId="+companyID, http.StatusFound)
}

// exchangeOAuthCode POSTs the authorization code for an access token.
func exchangeOAuthCode(ctx context.Context, cfg oauthProviderConfig, code, provider string) (string, error) {
	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	form.Set("client_secret", cfg.ClientSecret)
	form.Set("code", code)
	form.Set("grant_type", "authorization_code")
	// redirect_uri must match the start step; derive from the same base.
	form.Set("redirect_uri", "http://localhost:8787"+cfg.RedirectPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("token exchange failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("bad token response")
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("oauth token error: %s", out.Error)
	}
	return out.AccessToken, nil
}

// oauthProfile is the normalized verified identity.
type oauthProfile struct {
	ProviderID  string
	Email       string
	DisplayName string
	AvatarURL   string
}

// fetchOAuthProfile GETs the provider profile and enforces email
// verification (Google email_verified; GitHub primary+verified).
func fetchOAuthProfile(ctx context.Context, provider string, cfg oauthProviderConfig, token string) (*oauthProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ProfileURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if provider == "github" {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("profile fetch failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if provider == "google" {
		var g struct {
			Sub           string `json:"sub"`
			Email         string `json:"email"`
			EmailVerified bool   `json:"email_verified"`
			Name          string `json:"name"`
			Picture       string `json:"picture"`
		}
		if err := json.Unmarshal(body, &g); err != nil || g.Sub == "" {
			return nil, fmt.Errorf("bad google profile")
		}
		if !g.EmailVerified || g.Email == "" {
			return nil, fmt.Errorf("google did not provide a verified email")
		}
		return &oauthProfile{ProviderID: g.Sub, Email: strings.ToLower(g.Email), DisplayName: g.Name, AvatarURL: g.Picture}, nil
	}
	// GitHub: profile + primary verified email.
	var gh struct {
		ID        int    `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"name"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.Unmarshal(body, &gh); err != nil || gh.ID == 0 {
		return nil, fmt.Errorf("bad github profile")
	}
	email, err := fetchGitHubPrimaryEmail(ctx, token)
	if err != nil || email == "" {
		return nil, fmt.Errorf("github did not provide a verified email")
	}
	name := gh.Name
	if name == "" {
		name = gh.Login
	}
	return &oauthProfile{ProviderID: fmt.Sprint(gh.ID), Email: strings.ToLower(email), DisplayName: name, AvatarURL: gh.AvatarURL}, nil
}

func fetchGitHubPrimaryEmail(ctx context.Context, token string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user/emails", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var list []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return "", err
	}
	for _, e := range list {
		if e.Primary && e.Verified {
			return e.Email, nil
		}
	}
	for _, e := range list {
		if e.Verified {
			return e.Email, nil
		}
	}
	return "", fmt.Errorf("no verified email")
}

// findOrCreateOAuthUser implements oauth.ts findOrCreateUserByProfile:
// A) identity linked → reuse; B) email exists → link identity; C) new
// user → mint. All in one transaction.
func (s *Server) findOrCreateOAuthUser(ctx context.Context, provider string, p *oauthProfile, inviteToken string) (string, error) {
	tx, err := s.Auth.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Path A: identity already linked.
	var linked string
	err = tx.QueryRow(ctx, `
		SELECT user_id FROM user_identities WHERE provider=$1 AND provider_id=$2`,
		provider, p.ProviderID).Scan(&linked)
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		return linked, nil
	}
	// Path B: cross-provider auto-link by email.
	var existing string
	err = tx.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email)=$1 LIMIT 1`, p.Email).Scan(&existing)
	if err == nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO user_identities (provider,provider_id,user_id,email_lower)
			 VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
			provider, p.ProviderID, existing, p.Email); err != nil {
			return "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		return existing, nil
	}
	// Path C: new user.
	userID := "u-" + newOAuthState()[:12]
	isAdmin := isAllowlistedAdminEmail(p.Email)
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, display_name, avatar_url, password_hash, email_verified_at, last_login_at, is_admin)
		 VALUES ($1,$2,$3,$4,NULL,NOW(),NOW(),$5)`,
		userID, p.Email, p.DisplayName, nullableString(p.AvatarURL), isAdmin); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_identities (provider,provider_id,user_id,email_lower)
		 VALUES ($1,$2,$3,$4)`,
		provider, p.ProviderID, userID, p.Email); err != nil {
		return "", err
	}
	// Path C also mints the personal workspace (oauth.ts:431-459) when
	// no invite token is involved. companyID is returned so the caller
	// can run the post-commit onboarding.
	companyID := ""
	if strings.TrimSpace(inviteToken) == "" {
		companyID = "co-" + shortID()
		slugSeed := slugify(strings.SplitN(p.Email, "@", 2)[0])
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
				companyID, p.DisplayName+"'s workspace", finalSlug, userID).Scan(&insertedID)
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
		initial := strings.ToUpper(p.DisplayName[:1])
		if _, err := tx.Exec(ctx, `
			INSERT INTO participants (id, kind, name, role, initial, avatar_bg, avatar_url, status, company_id)
			VALUES ($1,'human',$2,NULL,$3,'#FF8870',$4,'avail',$5)
			ON CONFLICT (id, company_id) DO NOTHING`,
			userID, p.DisplayName, initial, nullableString(p.AvatarURL), companyID); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	// Post-commit onboarding: free users are BYOA-only; paid users get
	// the managed cloud computer and starter team.
	var userTier string
	if companyID != "" && userTier != "free" && s.Computers != nil && s.Agent != nil {
		_ = s.Computers.EnsureCloudComputer(ctx, companyID)
		_ = s.Agent.OnboardStarterAgents(ctx, s.Redis, companyID, computer.CloudComputerID(companyID), "managed")
	}
	if companyID != "" && s.Agent != nil {
		_ = s.Agent.JoinAllHands(ctx, s.Redis, companyID, userID)
	}
	return userID, nil
}

func clientIP(r *http.Request) string {
	if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
		return strings.Split(xf, ",")[0]
	}
	return strings.Split(r.RemoteAddr, ":")[0]
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// oauthNewIdentity reports whether this provider identity has never been
// seen (no user_identities row) — the waitlist gate only applies to the
// brand-new path.
func (s *Server) oauthNewIdentity(ctx context.Context, provider string, p *oauthProfile) bool {
	var linked string
	err := s.Auth.Pool.QueryRow(ctx,
		`SELECT user_id FROM user_identities WHERE provider=$1 AND provider_id=$2`,
		provider, p.ProviderID).Scan(&linked)
	return err != nil // no row → new identity
}

func (s *Server) waitlistEnabled(ctx context.Context) (bool, error) {
	var v string
	err := s.Auth.Pool.QueryRow(ctx,
		`SELECT value FROM app_settings WHERE key='waitlist_enabled'`).Scan(&v)
	return v == "true" || v == "1", err
}

// envAllowlistedAdmins parses the comma-separated allow-list from env
// (admin.ts ALLOWLISTED_ADMIN_EMAILS parity).
func envAllowlistedAdmins() []string {
	raw := envOr("ALLOWLISTED_ADMIN_EMAILS", "")
	out := []string{}
	for _, e := range strings.Split(raw, ",") {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" {
			out = append(out, e)
		}
	}
	return out
}

func isAllowlistedAdminEmail(email string) bool {
	e := strings.ToLower(strings.TrimSpace(email))
	for _, a := range envAllowlistedAdmins() {
		if a == e {
			return true
		}
	}
	return false
}

// enqueueWaitlistEntry inserts a pending waitlist row for the new
// identity (idempotent per provider+provider_id).
func (s *Server) enqueueWaitlistEntry(ctx context.Context, provider string, p *oauthProfile) error {
	_, err := s.Auth.Pool.Exec(ctx, `
		INSERT INTO waitlist (id, provider, provider_id, email, display_name, avatar_url, status)
		VALUES ($1,$2,$3,$4,$5,$6,'pending')
		ON CONFLICT DO NOTHING`,
		"wl-"+newOAuthState()[:12], provider, p.ProviderID, p.Email, p.DisplayName, nullableString(p.AvatarURL))
	return err
}
