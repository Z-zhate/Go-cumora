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

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/redis/go-redis/v9"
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
	LoadAgentInbox(ctx context.Context, agentID string) ([]InboxWire, error)
	CreateRun(ctx context.Context, agentID, convoID, companyID string) (string, error)
	LoadPersona(ctx context.Context, agentID string) (*PersonaWire, error)
	ConversationCompanyID(ctx context.Context, convoID string) (string, error)
	IsConversationMember(ctx context.Context, convoID, agentID, companyID string) (bool, error)
	LoadAgentContext(ctx context.Context, agentID string, convoIDs []string) ([]ContextWire, error)
	RecordAgentEvent(ctx context.Context, runID, agentID, companyID, kind, level, title string, data map[string]any, stage string) error
	TouchAgentRun(ctx context.Context, runID string) error
	FinishAgentRun(ctx context.Context, runID, status, summary, errorMsg string, toolCallCount, tokenCount int, model string) error
	SetParticipantStatus(ctx context.Context, agentID, status string) error
	MarkConversationRead(ctx context.Context, agentID, convoID, upToMessageID string) error
	PostSystemNotice(ctx context.Context, convoID, companyID, agentID, noticeKind, text, dedupeKey string, dedupeTTL time.Duration) (bool, error)
	LoadAgentMemory(ctx context.Context, agentID, queryText string, limit int) ([]MemoryWire, error)
	LoadClimate(ctx context.Context, agentID string) ([]ClimateWire, error)
	LoadFaces(ctx context.Context, participantIDs []string) ([]FaceWire, error)
	SkillFiles(ctx context.Context, agentID string) ([]SkillWire, error)
	AgentCompany(ctx context.Context, agentID string) (string, error)
	AgentStatuses(ctx context.Context, companyID string) ([]StatusWire, error)
	BuildTeamRosterText(ctx context.Context, companyID, selfID string) (string, error)
	WorkspaceListDir(ctx context.Context, agentID, dir string) ([]FuseEntryWire, error)
	WorkspaceRead(ctx context.Context, agentID, path string) (string, error)
	WorkspaceWrite(ctx context.Context, agentID, path, body, companyID string) error
	WorkspaceDelete(ctx context.Context, agentID, path string) error
	WorkspaceStat(ctx context.Context, agentID, path string) (FuseStatWire, error)
}

// PersonaWire mirrors Node's normalized persona row.
type PersonaWire struct {
	ID        string  `json:"id"`
	CompanyID string  `json:"companyId"`
	Name      string  `json:"name"`
	Role      string  `json:"role"`
	Status    string  `json:"-"`
	Style     string  `json:"style"`
	Model     *string `json:"model"`
}

// InboxWire mirrors Node runtime inbox row serialization.
type InboxWire struct {
	ID                string                      `json:"id"`
	ConversationID    string                      `json:"conversation_id"`
	CompanyID         *string                     `json:"company_id"`
	ConversationTitle string                      `json:"conversation_title"`
	ConversationKind  string                      `json:"conversation_kind"`
	ConversationTopic *string                     `json:"conversation_topic"`
	AuthorID          string                      `json:"author_id"`
	AuthorKind        *string                     `json:"author_kind"`
	AuthorName        string                      `json:"author_name"`
	Body              string                      `json:"body"`
	Kind              string                      `json:"kind"`
	Sequence          int64                       `json:"sequence"`
	CreatedAt         time.Time                   `json:"created_at"`
	Attachment        json.RawMessage             `json:"attachment"`
	QuotedMessageID   *string                     `json:"quoted_message_id"`
	Quoted            *agent.QuotedMessageSummary `json:"quoted"`
}

// ContextWire mirrors Node ContextRow (one message per row).
type ContextWire struct {
	ID                string                `json:"id"`
	ConversationID    string                `json:"conversation_id"`
	CompanyID         *string               `json:"company_id"`
	ConversationTitle string                `json:"conversation_title"`
	ConversationKind  string                `json:"conversation_kind"`
	ConversationTopic *string               `json:"conversation_topic"`
	AuthorID          string                `json:"author_id"`
	AuthorKind        *string               `json:"author_kind"`
	AuthorName        string                `json:"author_name"`
	Body              string                `json:"body"`
	Kind              string                `json:"kind"`
	Sequence          int64                 `json:"sequence"`
	CreatedAt         any                   `json:"created_at"`
	Attachment        json.RawMessage       `json:"attachment"`
	QuotedMessageID   *string               `json:"quoted_message_id"`
	Quoted            json.RawMessage       `json:"quoted"`
	ProjectName       *string               `json:"project_name"`
	IsUnread          bool                  `json:"is_unread"`
	IsSelf            bool                  `json:"is_self"`
	Reactions         []ContextReactionWire `json:"reactions"`
	HumanReactedAt    any                   `json:"human_reacted_at"`
	HumanLastReadAt   any                   `json:"human_last_read_at"`
}

type ContextReactionWire struct {
	Emoji string   `json:"emoji"`
	Users []string `json:"users"`
}

// MemoryWire is one memory row (memory/query).
type MemoryWire struct {
	ID        string `json:"id"`
	About     string `json:"about"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	Pinned    bool   `json:"pinned"`
	CreatedAt any    `json:"created_at"`
}

// ClimateWire is one agent_climate row.
type ClimateWire struct {
	AboutID   string  `json:"about_id"`
	Affinity  float64 `json:"affinity"`
	Trust     float64 `json:"trust"`
	LastNote  string  `json:"last_note"`
	UpdatedAt any     `json:"updated_at"`
}

// FaceWire is one participant portrait row.
type FaceWire struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Role      *string `json:"role"`
	AvatarURL *string `json:"avatar_url"`
}

// SkillWire is one SKILL.md row.
type SkillWire struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// FuseEntryWire is one row in a /fs/list response.
type FuseEntryWire struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
}

// FuseStatWire is the /fs/stat response shape.
type FuseStatWire struct {
	Exists bool `json:"exists"`
	IsDir  bool `json:"isDir"`
	Size   int  `json:"size"`
}

// StatusWire is one roster row.
type StatusWire struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Kind   string `json:"kind"`
}

// Ledger records llm_calls rows (satisfied by agent.Ledger via the
// adapter). agentID/companyID come from the JWT claims.
type Ledger interface {
	Record(ctx context.Context, agentID, companyID string, call LlmCallWire) error
}

// LlmCallWire is the /runtime/llm-calls request body (parity with the
// Node endpoint's usage payload).
type LlmCallWire struct {
	RunID          string `json:"runId"`
	ConversationID string `json:"conversationId"`
	Purpose        string `json:"purpose"`
	Source         string `json:"source"`
	Model          string `json:"model"`
	Status         string `json:"status"`
	Error          string `json:"error"`
	LatencyMs      int    `json:"latencyMs"`
	Extras         map[string]any `json:"extras"`
	Usage          struct {
		InputTokens        int  `json:"inputTokens"`
		CachedInputTokens  int  `json:"cachedInputTokens"`
		CacheCreationTokens int `json:"cacheCreationTokens"`
		OutputTokens       int  `json:"outputTokens"`
		ReasoningTokens    int  `json:"reasoningTokens"`
		// Measured mirrors the Node ledger: a caller with no usage block must
		// not be recorded as a real zero-token measurement.
		Measured bool `json:"measured"`
	} `json:"usage"`
}

// Server is the /runtime HTTP server.
type Server struct {
	Secret string
	Store  Store
	Ledger Ledger
	CLI    CliRunner
	Work   WorkOps
	Triage TriageOps
	// AgendaModel is the small-model-compatible provider used by /agenda.
	// It is optional so the runtime remains available without credentials.
	AgendaModel agent.TurnModel
	Redis       RedisOps
	Now         func() time.Time
}

// RedisOps is the Redis surface the runtime endpoints need (satisfied
// by *infra.Redis).
type RedisOps interface {
	Publish(ctx context.Context, channel, payload string) error
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	Get(ctx context.Context, key string) (string, error)
	GetDel(ctx context.Context, key string) (string, error)
	ConsumeTurnToken(ctx context.Context, agentID string, perMin int64) bool
	Incr(ctx context.Context, key string) (int64, error)
	Subscribe(ctx context.Context, channels ...string) *redis.PubSub
	ZAddNX(ctx context.Context, key string, score float64, member string) (bool, error)
	ZRem(ctx context.Context, key, member string) (int64, error)
	ZRangeWithScores(ctx context.Context, key string) ([]redis.Z, error)
	HSetNX(ctx context.Context, key, field, value string) (bool, error)
	HGetAll(ctx context.Context, key string) (map[string]string, error)
	RecordSeen(ctx context.Context, agentID, convoID string, seq int64)
	GetSeen(ctx context.Context, agentID, convoID string) int64
	RecordComposeAnchor(ctx context.Context, agentID, convoID string, tsMs int64)
	GetComposeAnchor(ctx context.Context, agentID, convoID string) int64
	ClearComposeAnchor(ctx context.Context, agentID, convoID string)
	Claim(ctx context.Context, key string, ttl time.Duration) bool
	Expire(ctx context.Context, key string, ttl time.Duration) error
	Del(ctx context.Context, keys ...string) error
}

// CliRunner executes a cgpool subcommand for the pinned agent (the
// cloud-side action surface). Satisfied by the StoreAdapter.
type CliRunner interface {
	RunCli(ctx context.Context, agentID string, argv []string) (CliResult, error)
}

// WorkOps covers the anti-duplicate-work claims (satisfied by the
// StoreAdapter delegating to agent.ClaimWork/ReleaseWork).
type WorkOps interface {
	ClaimWork(ctx context.Context, scopeKey, agentID, taskType, subject string, ttl time.Duration) (WorkClaimResult, error)
	ReleaseWork(ctx context.Context, scopeKey, agentID, taskType, subject string)
}

// WorkClaimResult mirrors agent.ClaimWorkResult.
type WorkClaimResult struct {
	Accepted bool
	Existing *WorklogWire
}

// WorklogWire mirrors agent.WorklogEntry.
type WorklogWire struct {
	AgentID   string `json:"agentId"`
	TaskType  string `json:"taskType"`
	Subject   string `json:"subject"`
	StartedAt int64  `json:"startedAt"`
}

// TriageOps records one BYOA triage (agent_triages parity).
type TriageOps interface {
	RecordTriage(ctx context.Context, agentID, companyID, source, model string, actionable bool, reason string) error
}

// Handler builds the mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/runtime/wake-stream", s.withAgent(s.handleWakeStream))
	mux.HandleFunc("/runtime/cli", s.withAgent(s.handleCli))
	mux.HandleFunc("/runtime/persona", s.withAgent(s.handlePersona))
	mux.HandleFunc("/runtime/system-prompt", s.withAgent(s.handleSystemPrompt))
	mux.HandleFunc("/runtime/conversation/company-id", s.withAgent(s.handleConversationCompanyID))
	mux.HandleFunc("/runtime/inbox", s.withAgent(s.handleInbox))
	mux.HandleFunc("/runtime/inbox-triage/payload", s.withAgent(s.handleInboxTriagePayload))
	mux.HandleFunc("/runtime/agenda", s.withAgent(s.handleAgenda))
	mux.HandleFunc("/runtime/memory/query", s.withAgent(s.handleMemoryQuery))
	mux.HandleFunc("/runtime/context", s.withAgent(s.handleContext))
	mux.HandleFunc("/runtime/climate", s.withAgent(s.handleClimate))
	mux.HandleFunc("/runtime/skills", s.withAgent(s.handleSkills))
	mux.HandleFunc("/runtime/faces", s.withAgent(s.handleFaces))
	mux.HandleFunc("/runtime/roster", s.withAgent(s.handleRoster))
	mux.HandleFunc("/runtime/status/heartbeat", s.withAgent(s.handleStatusHeartbeat))
	mux.HandleFunc("/runtime/status", s.withAgent(s.handleStatus))
	mux.HandleFunc("/runtime/thinking/mark", s.withAgent(s.handleThinkingMark))
	mux.HandleFunc("/runtime/thinking/unmark", s.withAgent(s.handleThinkingUnmark))
	mux.HandleFunc("/runtime/thinking/peek", s.withAgent(s.handleThinkingPeek))
	mux.HandleFunc("/runtime/worklog/claim", s.withAgent(s.handleWorklogClaim))
	mux.HandleFunc("/runtime/worklog/release", s.withAgent(s.handleWorklogRelease))
	mux.HandleFunc("/runtime/worklog/peek", s.withAgent(s.handleWorklogPeek))
	mux.HandleFunc("/runtime/conversation/mark-read", s.withAgent(s.handleConversationMarkRead))
	mux.HandleFunc("/runtime/runs", s.withAgent(s.handleRuns))
	mux.HandleFunc("/runtime/notices", s.withAgent(s.handleNotices))
	mux.HandleFunc("/runtime/typing", s.withAgent(s.handleTyping))
	mux.HandleFunc("/runtime/events", s.withAgent(s.handleEvents))
	mux.HandleFunc("/runtime/triage", s.withAgent(s.handleTriage))
	mux.HandleFunc("/runtime/llm-calls", s.withAgent(s.handleLlmCalls))
	mux.HandleFunc("/runtime/runs/", s.withAgent(s.handleRunSubroutes))
	mux.HandleFunc("/runtime/busy/heartbeat", s.withAgent(s.handleBusyHeartbeat))
	mux.HandleFunc("/runtime/busy/clear", s.withAgent(s.handleBusyClear))
	mux.HandleFunc("/runtime/fs/list", s.withAgent(s.handleFsList))
	mux.HandleFunc("/runtime/fs/read", s.withAgent(s.handleFsRead))
	mux.HandleFunc("/runtime/fs/write", s.withAgent(s.handleFsWrite))
	mux.HandleFunc("/runtime/fs/unlink", s.withAgent(s.handleFsUnlink))
	mux.HandleFunc("/runtime/fs/stat", s.withAgent(s.handleFsStat))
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

// handleRuns creates the run row (createRun parity).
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
	var body struct {
		Source         string `json:"source"`
		RunID          string `json:"runId"`
		ConversationID string `json:"conversationId"`
		Purpose        string `json:"purpose"`
		Model          string `json:"model"`
		Status         string `json:"status"`
		Error          string `json:"error"`
		LatencyMs      int    `json:"latencyMs"`
		Extras         map[string]any `json:"extras"`
		Usage          struct {
			InputTokens        int  `json:"inputTokens"`
			CachedInputTokens  int  `json:"cachedInputTokens"`
			CacheCreationTokens int `json:"cacheCreationTokens"`
			OutputTokens       int  `json:"outputTokens"`
			ReasoningTokens    int  `json:"reasoningTokens"`
		} `json:"usage"`
		Hops []struct {
			RunID          string `json:"runId"`
			ConversationID string `json:"conversationId"`
			Purpose        string `json:"purpose"`
			Model          string `json:"model"`
			Status         string `json:"status"`
			Error          string `json:"error"`
			LatencyMs      int    `json:"latencyMs"`
			Extras         map[string]any `json:"extras"`
			Usage          *struct {
				InputTokens        int  `json:"inputTokens"`
				CachedInputTokens  int  `json:"cachedInputTokens"`
				CacheCreationTokens int `json:"cacheCreationTokens"`
				OutputTokens       int  `json:"outputTokens"`
				ReasoningTokens    int  `json:"reasoningTokens"`
			} `json:"usage"`
		} `json:"hops"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "bad body")
		return
	}
	c := claimsFrom(r.Context())
	if len(body.Hops) == 0 && body.Model != "" {
		call := LlmCallWire{RunID: body.RunID, ConversationID: body.ConversationID, Purpose: body.Purpose, Source: body.Source, Model: body.Model, Status: body.Status, Error: body.Error, LatencyMs: body.LatencyMs}
		call.Usage.InputTokens = body.Usage.InputTokens
		call.Usage.CachedInputTokens = body.Usage.CachedInputTokens
		call.Usage.CacheCreationTokens = body.Usage.CacheCreationTokens
		call.Usage.OutputTokens = body.Usage.OutputTokens
		call.Usage.ReasoningTokens = body.Usage.ReasoningTokens
		call.Usage.Measured = true
		if call.Purpose == "" {
			call.Purpose = "agent-turn"
		}
		if call.Source == "" {
			call.Source = "byoa-claude"
		}
		if call.Status == "" {
			call.Status = "ok"
		}
		if err := s.Ledger.Record(r.Context(), c.Sub, c.CompanyID, call); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "inserted": 1})
		return
	}
	if len(body.Hops) == 0 {
		writeJSON(w, 200, map[string]any{"ok": true, "inserted": 0})
		return
	}
	inserted := 0
	for _, h := range body.Hops {
		call := LlmCallWire{RunID: h.RunID, ConversationID: h.ConversationID, Purpose: h.Purpose, Source: body.Source, Model: h.Model, Status: h.Status, Error: h.Error, LatencyMs: h.LatencyMs, Extras: h.Extras}
		if h.Usage != nil {
			call.Usage.InputTokens = h.Usage.InputTokens
			call.Usage.CachedInputTokens = h.Usage.CachedInputTokens
			call.Usage.CacheCreationTokens = h.Usage.CacheCreationTokens
			call.Usage.OutputTokens = h.Usage.OutputTokens
			call.Usage.ReasoningTokens = h.Usage.ReasoningTokens
			call.Usage.Measured = true
		}
		if call.Purpose == "" {
			call.Purpose = "agent-turn"
		}
		if call.Model == "" {
			call.Model = "<unknown>"
		}
		if call.Source == "" {
			// A hops[] batch comes from a cloud pod's turn loop; the single-call
			// shape above is the BYOA daemon's. Label them so the rollup can
			// tell cloud spend from operator-local spend.
			call.Source = "cloud"
		}
		if call.Status == "" {
			call.Status = "ok"
		}
		if err := s.Ledger.Record(r.Context(), c.Sub, c.CompanyID, call); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		inserted++
	}
	writeJSON(w, 200, map[string]any{"ok": true, "inserted": inserted})
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
