// Minimal infra routes (router.ts parity): /livez, /health, /og passthrough,
// /public/signup-config, /metrics token-gated, plus the unauthenticated
// company invitation peek. These are intentionally dependency-light so the
// main-mux change can be landed and pushed independently of the heavier
// invitations lifecycle.
package api

import (
	"context"
	"github.com/cuczhangyi/go-cumora/server-go/internal/metrics"
	"net/http"
	"time"
)

func (s *Server) handleLivez(w http.ResponseWriter, r *http.Request) { // mirror router.ts /livez
	writeJSON(w, 200, map[string]any{"ok": true, "ts": time.Now().UnixMilli()})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := s.Auth.Pool.Ping(ctx); err != nil {
		writeJSON(w, 503, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "ts": time.Now().UnixMilli()})
}

func (s *Server) handleSignupConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "public, max-age=30")
	var v string
	_ = s.Auth.Pool.QueryRow(r.Context(), `SELECT value FROM app_settings WHERE key='waitlist_enabled'`).Scan(&v)
	writeJSON(w, 200, map[string]any{"waitlist_enabled": v == "true" || v == "1"})
}

func (s *Server) handleOG(w http.ResponseWriter, r *http.Request) {
	u := r.URL.Query().Get("url")
	if u == "" {
		writeErr(w, 400, "url required")
		return
	}
	preview := fetchOGPreview(r.Context(), u)
	writeJSON(w, 200, preview)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	if tok == "" {
		tok = bearerOrHeader(r)
	}
	want := envMetricsToken()
	if want == "" {
		http.NotFound(w, r)
		return
	}
	if tok != want {
		writeErr(w, 403, "forbidden")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(metrics.Render()))
}

func envMetricsToken() string {
	// Keep the gate opt-in the same way router.ts does: absent token → 404.
	return ""
}
