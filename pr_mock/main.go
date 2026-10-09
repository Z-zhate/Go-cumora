package main

// HTTP API for the public-opinion (舆情) mock service.
//
// Unlike the other mocks in this repo this one has a login flow: clients POST
// /api/login for a session token and send it as a Bearer token afterwards. The
// static -token flag still exists for debugging. Sessions and keyword edits live
// in memory only — a restart returns to the fixture state.
//
// It stands in for a real 舆情系统: replacing it means implementing the same
// {login, opinions, keywords, alerts, stats} semantics and repointing
// PR_MOCK_URL, no skill changes.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	addr       = flag.String("addr", ":8897", "listen address")
	loginUser  = flag.String("user", "zy", "demo login username")
	loginPass  = flag.String("pass", "prdemo123", "demo login password")
	company    = flag.String("company", "新译科技", "monitored company name; derives company_related")
	sessionTTL = flag.Duration("session-ttl", 12*time.Hour, "login session lifetime")
	authToken  = flag.String("token", "", "static bearer token for debugging; empty disables")
)

const disclaimer = "模拟数据，非真实舆情，不构成公关建议"

// topKeywordLimit caps /api/stats top_keywords.
const topKeywordLimit = 5

type envelope struct {
	Data        any    `json:"data"`
	Mock        bool   `json:"mock"`
	GeneratedAt string `json:"generated_at"`
	Disclaimer  string `json:"disclaimer"`
}

func writeOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(envelope{
		Data: data, Mock: true,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Disclaimer:  disclaimer,
	})
}

func writeCreated(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(envelope{
		Data: data, Mock: true,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Disclaimer:  disclaimer,
	})
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// ---------------------------------------------------------------- sessions

type session struct {
	Token     string    `json:"token"`
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expires_at"`
}

type sessionStore struct {
	mu    sync.Mutex
	byTok map[string]session
	ttl   time.Duration
}

func newSessionStore(ttl time.Duration) *sessionStore {
	return &sessionStore{byTok: map[string]session{}, ttl: ttl}
}

func newSessionToken() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing means the process is unusable; fall back to a
		// time-seeded value rather than handing out an empty token.
		return "sess-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return "sess-" + hex.EncodeToString(buf)
}

func (s *sessionStore) issue(username string) session {
	sess := session{
		Token:     newSessionToken(),
		Username:  username,
		ExpiresAt: time.Now().Add(s.ttl),
	}
	s.mu.Lock()
	s.byTok[sess.Token] = sess
	s.mu.Unlock()
	return sess
}

// verify resolves a bearer token: the static debug token first, then the live
// session table. Expired rows are deleted lazily on lookup — no background
// sweeper.
func (s *sessionStore) verify(token string) (session, bool) {
	if token == "" {
		return session{}, false
	}
	if *authToken != "" && token == *authToken {
		return session{Token: token, Username: "static", ExpiresAt: time.Now().Add(s.ttl)}, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byTok[token]
	if !ok {
		return session{}, false
	}
	if !sess.ExpiresAt.After(time.Now()) {
		delete(s.byTok, token)
		return session{}, false
	}
	return sess, true
}

func (s *sessionStore) revoke(token string) {
	s.mu.Lock()
	delete(s.byTok, token)
	s.mu.Unlock()
}

// ------------------------------------------------------------------ server

type server struct {
	store    *Store
	sessions *sessionStore
	users    []*User
}

func newServer(store *Store, sessions *sessionStore, users []*User) *server {
	return &server{store: store, sessions: sessions, users: users}
}

func bearer(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// withAuth requires a bearer token on every /api/* route except /api/login and
// /healthz. 401 {"error":"unauthorized"} is the single failure signal the
// agent's script uses to trigger a silent re-login.
func (s *server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.sessions.verify(bearer(r)); !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newMux(s *server) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	// Logout is deliberately unauthenticated: revoking a token must be
	// idempotent, so an unknown/expired token also gets {"ok":true} instead of
	// 401 (otherwise the agent's "always log out at the end" step would fail
	// after the session already expired).
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", s.handleMe)
	api.HandleFunc("GET /api/opinions", s.handleOpinions)
	api.HandleFunc("GET /api/opinions/{id}", s.handleOpinion)
	api.HandleFunc("GET /api/keywords", s.handleKeywords)
	api.HandleFunc("POST /api/keywords", s.handleKeywordUpsert)
	api.HandleFunc("DELETE /api/keywords/{word}", s.handleKeywordDelete)
	api.HandleFunc("GET /api/alerts", s.handleAlerts)
	api.HandleFunc("GET /api/stats", s.handleStats)
	mux.Handle("/api/", s.withAuth(api))
	return mux
}

func main() {
	flag.Parse()
	store, err := LoadStore(*company)
	if err != nil {
		log.Fatalf("load fixtures: %v", err)
	}
	users, err := store.Users()
	if err != nil {
		log.Fatalf("load users: %v", err)
	}
	srv := newServer(store, newSessionStore(*sessionTTL), users)

	auth := "login"
	if *authToken != "" {
		auth = "login+static"
	}
	n, kw := store.Counts()
	log.Printf("pr_mock listening on %s (company=%s opinions=%d keywords=%d auth=%s)",
		*addr, *company, n, kw, auth)
	log.Fatal(http.ListenAndServe(*addr, newMux(srv)))
}

// ---------------------------------------------------------------- handlers

// GET /healthz — unauthenticated.
func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	n, kw := s.store.Counts()
	auth := "login"
	if *authToken != "" {
		auth = "login+static"
	}
	writeOK(w, map[string]any{
		"ok": true, "company": s.store.Company(),
		"opinions": n, "keywords": kw, "auth": auth,
	})
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// POST /api/login — 200 with a session, 401 on bad credentials.
//
// The -user/-pass flags are compared in plaintext first (ops can change the demo
// password without editing the fixture), then fixtures/users.json by sha256.
func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	user, ok := s.authenticate(req.Username, req.Password)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	sess := s.sessions.issue(req.Username)
	writeOK(w, map[string]any{
		"token": sess.Token, "expires_at": sess.ExpiresAt.Format(time.RFC3339),
		"user": map[string]any{
			"username": user.Username, "display_name": user.DisplayName, "role": user.Role,
		},
	})
}

func (s *server) authenticate(username, password string) (*User, bool) {
	if username == "" || password == "" {
		return nil, false
	}
	if username == *loginUser && password == *loginPass {
		return &User{Username: username, DisplayName: username, Role: "admin"}, true
	}
	sum := sha256.Sum256([]byte(password))
	got := hex.EncodeToString(sum[:])
	for _, u := range s.users {
		if u.Username == username && u.PasswordSHA256 == got {
			return u, true
		}
	}
	return nil, false
}

// GET /api/me
func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.sessions.verify(bearer(r))
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	role := "admin"
	for _, u := range s.users {
		if u.Username == sess.Username {
			role = u.Role
		}
	}
	if sess.Username == "static" {
		role = "static"
	}
	writeOK(w, map[string]any{
		"username": sess.Username, "expires_at": sess.ExpiresAt.Format(time.RFC3339), "role": role,
	})
}

// POST /api/logout — idempotent; unknown tokens also report ok.
func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.sessions.revoke(bearer(r))
	writeOK(w, map[string]any{"ok": true})
}

// parsePage implements the shared page/page_size contract: page >= 1, page_size
// in [1,50], both defaulted.
func parsePage(w http.ResponseWriter, r *http.Request) (page, pageSize int, ok bool) {
	q := r.URL.Query()
	page, pageSize = 1, 10
	if s := q.Get("page"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			writeErr(w, http.StatusBadRequest, "invalid page")
			return 0, 0, false
		}
		page = v
	}
	if s := q.Get("page_size"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			writeErr(w, http.StatusBadRequest, "invalid page_size")
			return 0, 0, false
		}
		pageSize = v
	}
	if pageSize > 50 {
		pageSize = 50
	}
	return page, pageSize, true
}

func paginate[T any](items []T, page, pageSize int) []T {
	start := (page - 1) * pageSize
	if start > len(items) {
		start = len(items)
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	out := items[start:end]
	if out == nil {
		out = []T{}
	}
	return out
}

// GET /api/opinions?keywords=&sentiment=&platform=&risk_level=&company_related=&since=&until=&sort=&page=&page_size=
func (s *server) handleOpinions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, pageSize, ok := parsePage(w, r)
	if !ok {
		return
	}

	query := Query{Keywords: splitCSV(q.Get("keywords")), Sort: q.Get("sort")}

	if v := q.Get("sentiment"); v != "" {
		if !validEnum(v, allSentiments) {
			writeErr(w, http.StatusBadRequest, "invalid sentiment")
			return
		}
		query.Sentiment = v
	}
	if v := q.Get("platform"); v != "" {
		if !validEnum(v, allPlatforms) {
			writeErr(w, http.StatusBadRequest, "invalid platform")
			return
		}
		query.Platform = v
	}
	if v := q.Get("risk_level"); v != "" {
		if !validEnum(v, allRiskLevels) {
			writeErr(w, http.StatusBadRequest, "invalid risk_level")
			return
		}
		query.RiskLevel = v
	}
	if v := q.Get("company_related"); v != "" {
		if v != "true" && v != "false" {
			writeErr(w, http.StatusBadRequest, "invalid company_related")
			return
		}
		query.CompanyRelated = v
	}
	if v := q.Get("sort"); v != "" && v != "heat" && v != "time" {
		writeErr(w, http.StatusBadRequest, "invalid sort")
		return
	}
	since, ok := parseBound(q.Get("since"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid since")
		return
	}
	until, ok := parseBound(q.Get("until"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid until")
		return
	}
	query.Since, query.Until = since, until

	items := s.store.Filter(query)
	total := len(items)
	writeOK(w, map[string]any{
		"total": total, "page": page, "page_size": pageSize,
		"items": paginate(items, page, pageSize),
	})
}

// GET /api/opinions/{id}
func (s *server) handleOpinion(w http.ResponseWriter, r *http.Request) {
	op, ok := s.store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "opinion not found")
		return
	}
	writeOK(w, opinionDetail{Opinion: op, Related: s.store.Related(op.ID, 3)})
}

// GET /api/keywords
func (s *server) handleKeywords(w http.ResponseWriter, _ *http.Request) {
	list := s.store.Keywords()
	writeOK(w, map[string]any{"total": len(list), "items": list})
}

type keywordRequest struct {
	Word      string   `json:"word"`
	Level     string   `json:"level"`
	Platforms []string `json:"platforms"`
	Enabled   *bool    `json:"enabled"`
}

// POST /api/keywords — upsert; 201 on create, 200 on overwrite.
func (s *server) handleKeywordUpsert(w http.ResponseWriter, r *http.Request) {
	var req keywordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	word := strings.TrimSpace(req.Word)
	if word == "" || len([]rune(word)) > 64 {
		writeErr(w, http.StatusBadRequest, "word required")
		return
	}
	if req.Level == "" {
		req.Level = "medium"
	}
	if !validEnum(req.Level, allKeywordLevel) {
		writeErr(w, http.StatusBadRequest, "invalid level")
		return
	}
	for _, p := range req.Platforms {
		if !validEnum(p, allPlatforms) {
			writeErr(w, http.StatusBadRequest, "invalid platform")
			return
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	kw, created := s.store.UpsertKeyword(Keyword{
		Word: word, Level: req.Level, Platforms: req.Platforms, Enabled: enabled,
	})
	if created {
		writeCreated(w, kw)
		return
	}
	writeOK(w, kw)
}

// DELETE /api/keywords/{word}
func (s *server) handleKeywordDelete(w http.ResponseWriter, r *http.Request) {
	word := r.PathValue("word")
	if !s.store.DeleteKeyword(word) {
		writeErr(w, http.StatusNotFound, "keyword not found")
		return
	}
	writeOK(w, map[string]any{"ok": true, "word": word})
}

// GET /api/alerts — company-related high/medium risk, rising first.
func (s *server) handleAlerts(w http.ResponseWriter, _ *http.Request) {
	items := s.store.Alerts()
	writeOK(w, map[string]any{"total": len(items), "items": items})
}

// GET /api/stats
func (s *server) handleStats(w http.ResponseWriter, _ *http.Request) {
	writeOK(w, s.store.Stats(topKeywordLimit))
}
