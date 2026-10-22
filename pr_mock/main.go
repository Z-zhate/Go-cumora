package main

// pr_mock — a mirror (reverse proxy) of the real 舆情分析平台 (元舆) HTTP API.
//
// Why a mirror instead of direct calls: pods inside k3s need one stable base URL
// and must not each carry the real API key; the real platform rate-limits at
// 120 req/min and every write (create task, run a crawl round) burns order
// quota. The mirror holds the key server-side, caches reads, and passes writes
// and SSE streams straight through — the caller sees upstream's own paths,
// envelope ({code,message,data}) and errors ({detail}) unchanged.
//
// It is NOT a mock: nothing is fabricated. If upstream is unreachable the
// caller gets a 502, not plausible-looking data.
//
// Auth model: no local authentication. Callers need no token; the mirror
// attaches YUANYU_API_KEY. A caller-supplied Authorization header is ignored
// whenever a server-side key exists.
//
// Run:  YUANYU_API_KEY=yqk_... go run . -addr :8897
//   or place YUANYU_API_KEY=... in ./pr_mock/.env (git-ignored) — loaded at
//   startup, explicit env vars still take precedence.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// loadDotEnv reads KEY=VALUE lines from dir/.env (if present) and exports
// them for keys not already in the environment. Explicit env always wins,
// so managed deployments (k8s secrets, systemd) are unaffected. Minimal
// parser: skips blanks and #-comments, strips matching single/double
// quotes. Called once at startup before flags/env are resolved.
func loadDotEnv(dir string) {
	path := filepath.Join(dir, ".env")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if _, exists := os.LookupEnv(name); !exists {
			_ = os.Setenv(name, value)
		}
	}
}

const (
	// maxUpstreamBody caps a buffered upstream reply. /monitoring/data with
	// page_size=500 is the largest realistic payload; 64 MiB is pure runaway
	// protection.
	maxUpstreamBody = 64 << 20
	// maxRequestSize caps a client request body. Writes here are small JSON
	// objects; batch-delete with many ids is the biggest.
	maxRequestSize = 8 << 20
	// cacheEntries bounds the LRU. 256 covers a pod's working set of
	// task/data/report reads without holding a whole data listing per page.
	cacheEntries = 256
)

var (
	flagAddr        = flag.String("addr", ":8897", "listen address")
	flagUpstream    = flag.String("upstream", "", "upstream base URL (default $YUANYU_BASE or the public platform)")
	flagCacheTTL    = flag.Float64("cache-ttl", 0, "global multiplier applied to every route TTL (default $YUANYU_CACHE_SCALE or 1.0; 0 disables caching)")
	flagTimeout     = flag.Int("timeout", 0, "per-request upstream timeout in seconds (default $YUANYU_TIMEOUT_SEC or 30)")
	flagStreamWait  = flag.Int("stream-wait", 0, "first-byte timeout for SSE endpoints in seconds (default $YUANYU_STREAM_WAIT_SEC or 180)")
	flagAllowCaller = flag.Bool("allow-caller-key", false, "allow a caller-supplied bearer token when $YUANYU_API_KEY is unset (default off: an unset key is fatal)")
)

// defaultUpstream is the production platform. Overridable so tests and local
// deployments can point at a stub.
const defaultUpstream = "https://aihub.cgpool.com/yuanyu/api/v1"

// route is one proxied endpoint. Paths are forwarded verbatim, so the pattern
// only selects behaviour (TTL / invalidation / streaming).
type route struct {
	pattern string // http.ServeMux pattern, e.g. "GET /monitoring/data/{id}"
	ttl     time.Duration
	stream  bool
	// invalidate lists upstream path prefixes to drop from the cache after a
	// successful write, in addition to the route's own path.
	invalidate []string
}

// routes is the full surface of the real API that agents use, with the cache
// policy from the design (read-mostly data cached briefly; a 30s run-status
// poll and all SSE endpoints are never cached).
var routes = []route{
	// ── auth ────────────────────────────────────────────────────────────
	{pattern: "GET /auth/me", ttl: 60 * time.Second},

	// ── monitoring tasks ────────────────────────────────────────────────
	{pattern: "GET /monitoring/tasks", ttl: 30 * time.Second},
	{pattern: "POST /monitoring/tasks", invalidate: []string{"/monitoring/tasks"}},
	{pattern: "POST /monitoring/tasks/batch-delete", invalidate: []string{"/monitoring/tasks"}},
	{pattern: "GET /monitoring/tasks/quota", ttl: 30 * time.Second},
	// run-status is the polling endpoint: it must reflect the current round.
	{pattern: "GET /monitoring/tasks/{id}/run-status"},
	{pattern: "GET /monitoring/tasks/{id}/logs", ttl: 60 * time.Second},
	// start burns one order-quota unit, so the cached quota reading must go.
	{pattern: "POST /monitoring/tasks/{id}/start", invalidate: []string{"/monitoring/tasks"}},
	{pattern: "POST /monitoring/tasks/{id}/stop"},
	{pattern: "POST /monitoring/tasks/{id}/analyze", stream: true},
	{pattern: "PUT /monitoring/tasks/{id}", invalidate: []string{"/monitoring/tasks"}},
	{pattern: "DELETE /monitoring/tasks/{id}", invalidate: []string{"/monitoring/tasks"}},

	// ── monitoring data ─────────────────────────────────────────────────
	{pattern: "GET /monitoring/data", ttl: 30 * time.Second},
	{pattern: "GET /monitoring/data/{id}", ttl: 120 * time.Second},
	{pattern: "GET /monitoring/data/{id}/comments", ttl: 120 * time.Second},
	{pattern: "POST /monitoring/data/{id}/correct", invalidate: []string{"/monitoring/data"}},
	{pattern: "POST /monitoring/export"},

	// ── vector / semantic search ────────────────────────────────────────
	{pattern: "POST /vector/search", ttl: 60 * time.Second},
	{pattern: "POST /vector/hybrid-search", ttl: 60 * time.Second},
	{pattern: "GET /vector/similar/{id}", ttl: 60 * time.Second},
	{pattern: "GET /vector/topics", ttl: 60 * time.Second},
	{pattern: "GET /vector/topics/evolution", ttl: 60 * time.Second},
	{pattern: "GET /vector/topics/{cluster_id}", ttl: 60 * time.Second},
	{pattern: "GET /vector/status", ttl: 60 * time.Second},
	{pattern: "POST /vector/vectorize"},

	// ── alerts ──────────────────────────────────────────────────────────
	{pattern: "GET /alerts", ttl: 30 * time.Second},
	{pattern: "POST /alerts/{id}/acknowledge", invalidate: []string{"/alerts"}},
	{pattern: "POST /alerts/{id}/ignore", invalidate: []string{"/alerts"}},

	// ── reports ─────────────────────────────────────────────────────────
	{pattern: "GET /reports", ttl: 60 * time.Second},
	{pattern: "GET /reports/{id}", ttl: 60 * time.Second},
	{pattern: "POST /reports", invalidate: []string{"/reports"}},
	{pattern: "DELETE /reports/{id}", invalidate: []string{"/reports"}},
	{pattern: "POST /reports/stream", stream: true},
	{pattern: "POST /reports/{id}/verify", stream: true},
	{pattern: "POST /reports/{id}/export", invalidate: []string{"/reports"}},

	// ── dashboard ───────────────────────────────────────────────────────
	{pattern: "GET /dashboard/overview", ttl: 60 * time.Second},
	{pattern: "GET /dashboard/realtime", ttl: 60 * time.Second},
	{pattern: "GET /dashboard/trends", ttl: 60 * time.Second},
	{pattern: "GET /dashboard/insights", ttl: 60 * time.Second},

	// ── big screens (poll-driven: the six frontends poll single-screen
	// state every 2s, so reads must never be cached; a show write is
	// uncached by nature and drops both screen reads).
	{pattern: "GET /screens"},
	{pattern: "GET /screens/{id}"},
	{pattern: "POST /screens/{id}/show", invalidate: []string{"/screens"}},

	// ── per-task live poll endpoints backing the crawl / sentiment screens.
	{pattern: "GET /monitoring/tasks/{id}/crawl-live"},
	{pattern: "GET /monitoring/tasks/{id}/sentiment-live"},

	// ── keyword AI, notifications, exports ──────────────────────────────
	{pattern: "POST /keyword-ai/generate", ttl: 300 * time.Second},
	{pattern: "GET /notifications", ttl: 30 * time.Second},
	{pattern: "PUT /notifications/read-all"},
	{pattern: "GET /export/csv"},
	{pattern: "GET /health"},
}

type server struct {
	up    *upstream
	cache *lruCache
	scale float64
	addr  string
}

func newServer(up *upstream, scale float64, addr string) *server {
	return &server{up: up, cache: newLRUCache(cacheEntries), scale: scale, addr: addr}
}

// scaled applies the global TTL multiplier. A scale <= 0 disables caching.
func (s *server) scaled(d time.Duration) time.Duration {
	if d == 0 || s.scale <= 0 {
		return 0
	}
	return time.Duration(float64(d) * s.scale)
}

func newMux(s *server) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	for _, rt := range routes {
		rt := rt
		mux.HandleFunc(rt.pattern, func(w http.ResponseWriter, r *http.Request) {
			if rt.stream {
				s.proxyStream(w, r)
				return
			}
			s.proxy(w, r, rt)
		})
	}
	return mux
}

// ---------------------------------------------------------------- middleware

// GET /healthz — local only; never touches upstream.
func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"upstream_base": s.up.base,
		"cache_ttl_sec": int(s.scaled(30 * time.Second).Seconds()),
		"cache_scale":   s.scale,
		"cache_entries": s.cache.Len(),
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeDetail emits the platform's error shape. Every failure the mirror itself
// produces uses it so callers only ever parse one error format.
func writeDetail(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]any{"detail": detail})
}

// cacheKey identifies a response: method + escaped path + normalised query +
// body hash. url.Values.Encode sorts keys, so ?a=1&b=2 and ?b=2&a=1 share a slot.
func cacheKey(r *http.Request, body []byte) string {
	var b strings.Builder
	b.WriteString(r.Method)
	b.WriteByte(' ')
	b.WriteString(r.URL.EscapedPath())
	if q := r.URL.Query().Encode(); q != "" {
		b.WriteByte('?')
		b.WriteString(q)
	}
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		b.WriteString("#")
		b.WriteString(hex.EncodeToString(sum[:8]))
	}
	return b.String()
}

// cacheable reports whether a response body may be stored: HTTP 200 whose
// envelope says code==200. Anything else (4xx, 5xx, {"detail":...}) is a
// failure and must never be replayed from cache.
func cacheable(status int, body []byte) bool {
	if status != http.StatusOK {
		return false
	}
	var env struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return false
	}
	return env.Code != nil && *env.Code == 200
}

// ---------------------------------------------------------------- handlers

// proxy forwards one buffered request, reading from and filling the cache.
func (s *server) proxy(w http.ResponseWriter, r *http.Request, rt route) {
	body, err := readBody(w, r)
	if err != nil {
		return // readBody already answered
	}

	ttl := s.scaled(rt.ttl)
	key := cacheKey(r, body)
	if ttl > 0 {
		if item, ok := s.cache.Get(key); ok {
			w.Header().Set("Content-Type", item.ContentType)
			w.Header().Set("X-Yuanyu-Cache", "hit")
			w.WriteHeader(item.Status)
			_, _ = w.Write(item.Body)
			return
		}
	}

	res, payload, err := s.up.do(r.Context(), r.Method, r.URL.Path, r.URL.RawQuery,
		r.Header.Get("Content-Type"), r.Header.Get("Authorization"), body, isRead(r.Method))
	if err != nil {
		s.writeUpstreamError(w, err)
		return
	}
	defer res.Body.Close()

	ct := res.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	if ttl > 0 {
		w.Header().Set("X-Yuanyu-Cache", "miss")
	}
	w.WriteHeader(res.StatusCode)
	_, _ = w.Write(payload)

	if ttl > 0 && cacheable(res.StatusCode, payload) {
		s.cache.Put(cacheItem{
			Key: key, Path: r.URL.Path, Status: res.StatusCode,
			ContentType: ct, Body: payload,
			Expires: time.Now().Add(ttl),
		})
	}

	// Invalidate after a successful write only: a 422 "bad body" must not
	// evict good cached reads.
	if len(rt.invalidate) > 0 && res.StatusCode >= 200 && res.StatusCode < 300 {
		for _, prefix := range rt.invalidate {
			if n := s.cache.InvalidatePrefix(prefix); n > 0 {
				log.Printf("cache: invalidated %d entries under %s (%s)", n, prefix, rt.pattern)
			}
		}
	}
}

// writeUpstreamError maps a transport-level failure onto the platform's error
// shape. Upstream 4xx/5xx are NOT errors here — they are forwarded verbatim by
// the caller, because their bodies carry the actionable detail.
func (s *server) writeUpstreamError(w http.ResponseWriter, err error) {
	if errors.Is(err, errNoAPIKey) {
		writeDetail(w, http.StatusUnauthorized, "upstream api key not configured")
		return
	}
	// A ResponseHeaderTimeout surfaces as a *url.Error wrapping context.DeadlineExceeded,
	// and a client disconnect surfaces as context.Canceled — both are timeouts from
	// the caller's point of view, not "the upstream is down".
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		(errors.As(err, &netErr) && netErr.Timeout()) {
		writeDetail(w, http.StatusGatewayTimeout, "upstream timeout")
		return
	}
	log.Printf("upstream error: %v", err)
	writeDetail(w, http.StatusBadGateway, "upstream unreachable")
}

// readBody slurps the request body once (it is needed both as the cache key and
// as the upstream payload). Oversized bodies get 413 from MaxBytesReader.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestSize))
	if err != nil {
		writeDetail(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, err
	}
	return body, nil
}

// isRead decides 429-retry eligibility: idempotent reads retry, writes do not.
func isRead(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// ---------------------------------------------------------------- bootstrap

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	// Executable-adjacent .env first (./pr_mock/.env when running the checked-in
	// binary), then CWD/.env. First file wins per key; explicit env wins over both.
	if exe, err := os.Executable(); err == nil {
		loadDotEnv(filepath.Dir(exe))
	}
	loadDotEnv(".")
	flag.Parse()

	base := envOr("YUANYU_BASE", defaultUpstream)
	if *flagUpstream != "" {
		base = *flagUpstream
	}
	key := strings.TrimSpace(os.Getenv("YUANYU_API_KEY"))

	scale := 1.0
	if v := strings.TrimSpace(os.Getenv("YUANYU_CACHE_SCALE")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			log.Fatalf("YUANYU_CACHE_SCALE=%q is not a number", v)
		}
		scale = f
	}
	if *flagCacheTTL != 0 {
		scale = *flagCacheTTL
	}

	timeout := 30 * time.Second
	if v := strings.TrimSpace(os.Getenv("YUANYU_TIMEOUT_SEC")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			log.Fatalf("YUANYU_TIMEOUT_SEC=%q is not a positive integer", v)
		}
		timeout = time.Duration(n) * time.Second
	}
	if *flagTimeout > 0 {
		timeout = time.Duration(*flagTimeout) * time.Second
	}

	streamWait := defaultStreamHeaderTimeout
	if v := strings.TrimSpace(os.Getenv("YUANYU_STREAM_WAIT_SEC")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			log.Fatalf("YUANYU_STREAM_WAIT_SEC=%q is not a positive integer", v)
		}
		streamWait = time.Duration(n) * time.Second
	}
	if *flagStreamWait > 0 {
		streamWait = time.Duration(*flagStreamWait) * time.Second
	}

	// This mirror exists to hold the key. Without one it can only relay a
	// caller's own token, which is an explicit opt-in (-allow-caller-key) so a
	// misconfigured deployment fails at boot instead of 401ing in production.
	allowCaller := *flagAllowCaller || envOr("YUANYU_ALLOW_CALLER_KEY", "") == "1"
	if key == "" && !allowCaller {
		log.Fatal("YUANYU_API_KEY is required (set it, or pass -allow-caller-key / YUANYU_ALLOW_CALLER_KEY=1 to relay caller tokens)")
	}
	if key == "" {
		log.Printf("warning: YUANYU_API_KEY unset — relaying caller-supplied bearer tokens (opt-in mode)")
	}

	srv := newServer(newUpstream(base, key, timeout, streamWait), scale, *flagAddr)
	log.Printf("pr_mock mirror listening on %s (upstream=%s cache_scale=%.2f timeout=%s stream_wait=%s key=%s)",
		*flagAddr, base, scale, timeout, streamWait, keyState(key))
	log.Fatal(http.ListenAndServe(*flagAddr, newMux(srv)))
}

// keyState describes the credential situation without ever logging the key.
func keyState(key string) string {
	if key == "" {
		return "caller-supplied"
	}
	return "server-side"
}
