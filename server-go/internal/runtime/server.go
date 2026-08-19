// Package runtime implements the minimal /runtime surface for the
// phase-1 skeleton: JWT auth (HS256, scope agent-runner, matching
// server/src/agents/runtime/jwt.ts) plus inbox / runs / llm-calls
// endpoints. The full surface (cli, wake-stream SSE, triage payload,
// heartbeat) lands with the CLI port (phase 2).
package runtime

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Claims is the JWT payload shape (parity with AgentRuntimeClaims).
type Claims struct {
	Sub       string `json:"sub"`
	CompanyID string `json:"companyId"`
	Scope     string `json:"scope"`
	Iat       int64  `json:"iat"`
	Exp       int64  `json:"exp"`
}

const scopeAgentRunner = "agent-runner"

func b64urlEncode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func b64urlDecode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}

// SignAgentToken mints a per-agent token (1h default), wire-compatible
// with the Node signAgentToken.
func SignAgentToken(secret, agentID, companyID string, ttl time.Duration) (string, error) {
	now := time.Now().Unix()
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	claims := Claims{
		Sub: agentID, CompanyID: companyID, Scope: scopeAgentRunner,
		Iat: now, Exp: now + int64(ttl.Seconds()),
	}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	pb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	hb64, pb64 := b64urlEncode(hb), b64urlEncode(pb)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(hb64 + "." + pb64))
	return hb64 + "." + pb64 + "." + b64urlEncode(mac.Sum(nil)), nil
}

// VerifyAgentToken checks signature, expiry, and scope; returns claims.
func VerifyAgentToken(secret, token string) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("bad token shape")
	}
	hb64, pb64, sigB64 := parts[0], parts[1], parts[2]

	sig, err := b64urlDecode(sigB64)
	if err != nil {
		return nil, errors.New("bad signature encoding")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(hb64 + "." + pb64))
	want := mac.Sum(nil)
	if subtle.ConstantTimeCompare(sig, want) != 1 {
		return nil, errors.New("bad signature")
	}

	hb, err := b64urlDecode(hb64)
	if err != nil || !strings.Contains(string(hb), "HS256") {
		return nil, errors.New("bad header")
	}
	payload, err := b64urlDecode(pb64)
	if err != nil {
		return nil, errors.New("bad payload")
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, errors.New("bad claims")
	}
	if c.Scope != scopeAgentRunner {
		return nil, fmt.Errorf("wrong scope %q", c.Scope)
	}
	now := time.Now().Unix()
	if c.Exp <= now {
		return nil, errors.New("token expired")
	}
	if c.Iat > now+60 {
		return nil, errors.New("token issued in the future")
	}
	return &c, nil
}

// --- HTTP surface ---------------------------------------------------------

// Store is the DB surface the endpoints need (satisfied by agent.Store).
type Store interface {
	LoadInbox(ctx context.Context, convoID string, limit int) ([]any, error)
	CreateRun(ctx context.Context, agentID, convoID, companyID string) (string, error)
}

// Ledger records llm_calls rows (satisfied by agent.Ledger via the
// adapter). agentID/companyID come from the JWT claims.
type Ledger interface {
	Record(ctx context.Context, agentID, companyID string, call LlmCallWire) error
}

// LlmCallWire is the /runtime/llm-calls request body (parity with the
// Node endpoint's usage payload).
type LlmCallWire struct {
	RunID         string `json:"runId"`
	ConversationID string `json:"conversationId"`
	Purpose       string `json:"purpose"`
	Source        string `json:"source"`
	Model         string `json:"model"`
	Status        string `json:"status"`
	Error         string `json:"error"`
	LatencyMs     int    `json:"latencyMs"`
	Usage         struct {
		InputTokens        int `json:"inputTokens"`
		CachedInputTokens  int `json:"cachedInputTokens"`
		OutputTokens       int `json:"outputTokens"`
		ReasoningTokens    int `json:"reasoningTokens"`
	} `json:"usage"`
}

// Server is the minimal /runtime HTTP server.
type Server struct {
	Secret string
	Store  Store
	Ledger Ledger
	// Now is injectable for token-expiry tests.
	Now func() time.Time
}

// Handler builds the mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/runtime/inbox", s.withAgent(s.handleInbox))
	mux.HandleFunc("/runtime/runs", s.withAgent(s.handleRuns))
	mux.HandleFunc("/runtime/llm-calls", s.withAgent(s.handleLlmCalls))
	return mux
}

type ctxKey int

const claimsKey ctxKey = 0

func (s *Server) withAgent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		token := strings.TrimPrefix(auth, "Bearer ")
		if token == "" || token == auth {
			writeErr(w, 401, "missing bearer token")
			return
		}
		claims, err := VerifyAgentToken(s.Secret, token)
		if err != nil {
			writeErr(w, 401, err.Error())
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), claimsKey, claims)))
	}
}

func claimsFrom(ctx context.Context) *Claims {
	c, _ := ctx.Value(claimsKey).(*Claims)
	return c
}

// handleInbox returns the conversation inbox and advances the seen
// cursor ("shown ⇒ seen", same as the Node /runtime/inbox).
func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	convoID := r.URL.Query().Get("conversationId")
	if convoID == "" {
		writeErr(w, 400, "conversationId required")
		return
	}
	rows, err := s.Store.LoadInbox(r.Context(), convoID, 50)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"messages": rows, "agentId": claimsFrom(r.Context()).Sub})
}

func (s *Server) handleRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		ConversationID string `json:"conversationId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	c := claimsFrom(r.Context())
	runID, err := s.Store.CreateRun(r.Context(), c.Sub, body.ConversationID, c.CompanyID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"runId": runID})
}

func (s *Server) handleLlmCalls(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var call LlmCallWire
	if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
		writeErr(w, 400, "bad body")
		return
	}
	c := claimsFrom(r.Context())
	if err := s.Ledger.Record(r.Context(), c.Sub, c.CompanyID, call); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	w.WriteHeader(200)
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
