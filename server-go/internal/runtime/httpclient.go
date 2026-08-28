// HttpRuntimeClient — AgentRuntimeClient impl that talks to the
// cumora server's /runtime/* endpoints over HTTP (http-client.ts
// parity). Used inside agent-runner pods: the process gets
// CUMORA_AGENT_RUNTIME_URL + CUMORA_AGENT_RUNTIME_TOKEN (JWT pinning
// agentId + companyId) and has NO direct DB/Redis access.
//
// Failure semantics mirror the Node client exactly: UX-only calls
// (status/typing/events/busy) swallow errors; finishRun retries
// (4 attempts, 500ms→5s backoff) then swallows; reads propagate.
package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// busyHeartbeatAlertThreshold is the consecutive-failure count that
// fires the degraded-steer alert (http-client.ts parity).
const busyHeartbeatAlertThreshold = 5

// HttpClientOptions configures HttpRuntimeClient.
type HttpClientOptions struct {
	// BaseURL is the server origin (no trailing slash).
	BaseURL string
	// Token is the signed agent-runtime JWT (Authorization: Bearer).
	Token string
	// Client overrides the HTTP transport (tests). Default 30s timeout
	// — agent reads can be slow when pgvector warms a cold HNSW index.
	Client *http.Client
	// OnBusyHeartbeatDegraded fires when the busy heartbeat misses
	// busyHeartbeatAlertThreshold consecutive calls (notifyAlert hook
	// parity; nil → log only).
	OnBusyHeartbeatDegraded func(agentID string, consecutive int, err error)
}

// HttpRuntimeClient implements AgentRuntimeClient over HTTP.
type HttpRuntimeClient struct {
	baseURL  string
	token    string
	client   *http.Client
	degraded func(agentID string, consecutive int, err error)

	busyFailures int
	mu           sync.Mutex
}

// NewHttpRuntimeClient builds the client (opts.BaseURL trailing
// slashes stripped, http-client.ts constructor parity).
func NewHttpRuntimeClient(opts HttpClientOptions) *HttpRuntimeClient {
	c := opts.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	return &HttpRuntimeClient{
		baseURL:  strings.TrimRight(opts.BaseURL, "/"),
		token:    opts.Token,
		client:   c,
		degraded: opts.OnBusyHeartbeatDegraded,
	}
}

// call performs one HTTP round-trip. Non-2xx → error carrying the
// endpoint's {error} field when parseable.
func (h *HttpRuntimeClient) call(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		msg := strings.TrimSpace(string(data))
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return fmt.Errorf("runtime %s %s → %d: %s", method, path, resp.StatusCode, msg)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

// callWithRetry retries with exponential backoff (callWithRetry parity).
func (h *HttpRuntimeClient) callWithRetry(ctx context.Context, method, path string, body any, out any, attempts, baseDelay, maxDelay time.Duration) error {
	var lastErr error
	for attempt := 0; attempt < int(attempts); attempt++ {
		if err := h.call(ctx, method, path, body, out); err != nil {
			lastErr = err
			if attempt == int(attempts)-1 {
				break
			}
			delay := baseDelay * time.Duration(1<<uint(attempt))
			if delay > maxDelay {
				delay = maxDelay
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		} else {
			return nil
		}
	}
	return lastErr
}

// swallow logs a best-effort call failure (console.warn parity).
func swallow(what string, err error) {
	if err != nil {
		fmt.Printf("[runtime] %s failed — dropping: %v\n", what, err)
	}
}

// --- reads ----------------------------------------------------------------

func (h *HttpRuntimeClient) LoadPersona(ctx context.Context, _ string) (*Persona, error) {
	var out struct {
		Persona *Persona `json:"persona"`
	}
	if err := h.call(ctx, http.MethodGet, "/runtime/persona", nil, &out); err != nil {
		return nil, err
	}
	return out.Persona, nil
}

func (h *HttpRuntimeClient) GetConversationCompanyID(ctx context.Context, conversationID string) (string, error) {
	var out struct {
		CompanyID string `json:"companyId"`
	}
	err := h.call(ctx, http.MethodPost, "/runtime/conversation/company-id",
		map[string]string{"conversationId": conversationID}, &out)
	return out.CompanyID, err
}

func (h *HttpRuntimeClient) LoadInbox(ctx context.Context, _ string) ([]InboxMessage, error) {
	var out struct {
		Rows []InboxMessage `json:"rows"`
	}
	err := h.call(ctx, http.MethodGet, "/runtime/inbox", nil, &out)
	return out.Rows, err
}

func (h *HttpRuntimeClient) LoadMemory(ctx context.Context, _, queryText string, opts MemoryLimits) ([]MemoryRow, error) {
	var out struct {
		Rows []MemoryRow `json:"rows"`
	}
	body := map[string]any{"queryText": queryText, "limits": opts}
	err := h.call(ctx, http.MethodPost, "/runtime/memory/query", body, &out)
	return out.Rows, err
}

func (h *HttpRuntimeClient) LoadContext(ctx context.Context, _ string, conversationIDs []string) ([]ContextRow, error) {
	var out struct {
		Rows []ContextRow `json:"rows"`
	}
	err := h.call(ctx, http.MethodPost, "/runtime/context",
		map[string]any{"conversationIds": conversationIDs}, &out)
	return out.Rows, err
}

func (h *HttpRuntimeClient) LoadClimate(ctx context.Context, _ string) ([]ClimateRow, error) {
	var out struct {
		Rows []ClimateRow `json:"rows"`
	}
	err := h.call(ctx, http.MethodGet, "/runtime/climate", nil, &out)
	return out.Rows, err
}

func (h *HttpRuntimeClient) LoadSkillsIndex(ctx context.Context, _ string) ([]SkillIndexEntry, error) {
	var out struct {
		Rows []SkillIndexEntry `json:"rows"`
	}
	err := h.call(ctx, http.MethodGet, "/runtime/skills", nil, &out)
	return out.Rows, err
}

func (h *HttpRuntimeClient) LoadFaces(ctx context.Context, participantIDs []string) ([]FaceRow, error) {
	var out struct {
		Rows []FaceRow `json:"rows"`
	}
	err := h.call(ctx, http.MethodPost, "/runtime/faces",
		map[string]any{"participantIds": participantIDs}, &out)
	return out.Rows, err
}

func (h *HttpRuntimeClient) BuildSystemPrompt(ctx context.Context, _ string) (string, error) {
	var out struct {
		Prompt string `json:"prompt"`
	}
	// The Go /runtime server composes the prompt on the persona
	// endpoint's sibling path; Node exposes /system-prompt. Try the
	// Node path first, fall back to persona synthesis.
	if err := h.call(ctx, http.MethodGet, "/runtime/system-prompt", nil, &out); err == nil {
		return out.Prompt, nil
	}
	p, err := h.LoadPersona(ctx, "")
	if err != nil || p == nil {
		return "", err
	}
	return fmt.Sprintf("You are %s (id=%s, company=%s).", p.Name, p.ID, p.CompanyID), nil
}

// --- status + presence ------------------------------------------------------

func (h *HttpRuntimeClient) SetStatus(ctx context.Context, _ string, status AgentStatus) error {
	err := h.call(ctx, http.MethodPost, "/runtime/status", map[string]string{"status": string(status)}, nil)
	swallow(fmt.Sprintf("SetStatus(%s)", status), err)
	return nil
}

func (h *HttpRuntimeClient) HeartbeatStatus(ctx context.Context, _ string, status AgentStatus) error {
	err := h.call(ctx, http.MethodPost, "/runtime/status/heartbeat", map[string]string{"status": string(status)}, nil)
	swallow(fmt.Sprintf("HeartbeatStatus(%s)", status), err)
	return nil
}

func (h *HttpRuntimeClient) PublishTyping(ctx context.Context, conversationID, _ string, done bool, _ string) error {
	err := h.call(ctx, http.MethodPost, "/runtime/typing",
		map[string]any{"conversationId": conversationID, "done": done}, nil)
	swallow(fmt.Sprintf("PublishTyping(done=%v)", done), err)
	return nil
}

// --- thinking claim ---------------------------------------------------------

func (h *HttpRuntimeClient) MarkThinking(ctx context.Context, _ string, conversationIDs []string, ttlSec int) error {
	if len(conversationIDs) == 0 {
		return nil
	}
	err := h.call(ctx, http.MethodPost, "/runtime/thinking/mark",
		map[string]any{"conversationIds": conversationIDs, "ttlSec": ttlSec}, nil)
	swallow("MarkThinking", err)
	return nil
}

func (h *HttpRuntimeClient) UnmarkThinking(ctx context.Context, _ string, conversationIDs []string) error {
	if len(conversationIDs) == 0 {
		return nil
	}
	err := h.call(ctx, http.MethodPost, "/runtime/thinking/unmark",
		map[string]any{"conversationIds": conversationIDs}, nil)
	swallow("UnmarkThinking", err)
	return nil
}

func (h *HttpRuntimeClient) PeekThinking(ctx context.Context, conversationID string) ([]ThinkingClaim, error) {
	var out struct {
		Agents []ThinkingClaim `json:"agents"`
	}
	err := h.call(ctx, http.MethodGet,
		"/runtime/thinking/peek?conversationId="+url.QueryEscape(conversationID), nil, &out)
	if err != nil {
		swallow("PeekThinking", err)
		return nil, nil
	}
	return out.Agents, nil
}

// --- worklog dedup ----------------------------------------------------------

func (h *HttpRuntimeClient) ClaimWork(ctx context.Context, args ClaimWorkArgs) (ClaimWorkResult, error) {
	var out ClaimWorkResult
	err := h.call(ctx, http.MethodPost, "/runtime/worklog/claim", map[string]any{
		"scopeKey": args.ScopeKey, "taskType": string(args.TaskType),
		"subject": args.Subject, "ttlSec": args.TTLSec,
	}, &out)
	if err != nil {
		swallow("ClaimWork", err)
		return ClaimWorkResult{Accepted: true}, nil // fail-open parity
	}
	return out, nil
}

func (h *HttpRuntimeClient) ReleaseWork(ctx context.Context, args ReleaseWorkArgs) error {
	err := h.call(ctx, http.MethodPost, "/runtime/worklog/release", map[string]any{
		"scopeKey": args.ScopeKey, "taskType": string(args.TaskType), "subject": args.Subject,
	}, nil)
	swallow("ReleaseWork", err)
	return nil
}

func (h *HttpRuntimeClient) PeekWorklog(ctx context.Context, scopeKey string) ([]WorklogEntry, error) {
	var out struct {
		Entries []WorklogEntry `json:"entries"`
	}
	err := h.call(ctx, http.MethodGet,
		"/runtime/worklog/peek?scopeKey="+url.QueryEscape(scopeKey), nil, &out)
	if err != nil {
		swallow("PeekWorklog", err)
		return nil, nil
	}
	return out.Entries, nil
}

func (h *HttpRuntimeClient) HumanRecentlyActive(_ context.Context, _ string, _ int) (bool, error) {
	// Supervision signal is a server-side DB fact; the HTTP runtime
	// never builds triage requests itself — conservatively "no human
	// watching" (http-client.ts:461 parity).
	return false, nil
}

// --- observability ----------------------------------------------------------

func (h *HttpRuntimeClient) CreateRun(ctx context.Context, args CreateRunArgs) (string, error) {
	var out struct {
		RunID string `json:"runId"`
	}
	err := h.call(ctx, http.MethodPost, "/runtime/runs", map[string]any{
		"trigger": args.Trigger, "inputMessageIds": args.InputMessageIDs,
		"inboxCount": args.InboxCount, "fingerprint": args.Fingerprint,
	}, &out)
	return out.RunID, err
}

func (h *HttpRuntimeClient) RecordEvent(ctx context.Context, event RecordEventArgs) error {
	err := h.call(ctx, http.MethodPost, "/runtime/events", map[string]any{
		"runId": event.RunID, "kind": event.Kind, "level": event.Level,
		"title": event.Title, "data": event.Data, "stage": event.Stage,
	}, nil)
	swallow(fmt.Sprintf("RecordEvent(%s)", event.Kind), err)
	return nil
}

func (h *HttpRuntimeClient) FinishRun(ctx context.Context, args FinishRunArgs) error {
	body := map[string]any{
		"status": args.Status, "summary": args.Summary, "error": args.Error,
		"toolCallCount": args.ToolCallCount, "tokenCount": args.TokenCount,
		"model": args.Model,
	}
	err := h.callWithRetry(ctx, http.MethodPost,
		"/runtime/runs/"+url.PathEscape(args.RunID)+"/finish", body, nil,
		4, 500*time.Millisecond, 5*time.Second)
	swallow(fmt.Sprintf("FinishRun(%s,%s)", args.RunID, args.Status), err)
	return nil
}

func (h *HttpRuntimeClient) PostSystemNotice(ctx context.Context, args PostSystemNoticeArgs) (bool, error) {
	var out struct {
		Posted bool `json:"posted"`
	}
	err := h.call(ctx, http.MethodPost, "/runtime/notices", map[string]any{
		"conversationId": args.ConversationID, "companyId": args.CompanyID,
		"agentId": args.AgentID, "noticeKind": args.NoticeKind,
		"text": args.Text, "dedupeKey": args.DedupeKey,
		"dedupeTtlSec": args.DedupeTTLSec,
	}, &out)
	return out.Posted, err
}

// --- steering busy heartbeat -------------------------------------------------

func (h *HttpRuntimeClient) RecordBusyHeartbeat(ctx context.Context, agentID string, ttlSec int) error {
	err := h.call(ctx, http.MethodPost, "/runtime/busy/heartbeat",
		map[string]int{"ttlSec": ttlSec}, nil)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil {
		h.busyFailures = 0
		return nil
	}
	h.busyFailures++
	fmt.Printf("[runtime] RecordBusyHeartbeat failed — dropping (consecutive=%d): %v\n", h.busyFailures, err)
	if h.busyFailures == busyHeartbeatAlertThreshold {
		if h.degraded != nil {
			h.degraded(agentID, h.busyFailures, err)
		} else {
			fmt.Printf("[runtime] pod.busy_heartbeat_degraded agent=%s consecutive=%d — steer routing degraded to wake-only\n",
				agentID, h.busyFailures)
		}
	}
	return nil
}

func (h *HttpRuntimeClient) ClearBusyHeartbeat(ctx context.Context, _ string) error {
	err := h.call(ctx, http.MethodPost, "/runtime/busy/clear", map[string]any{}, nil)
	swallow("ClearBusyHeartbeat", err)
	return nil
}

// SelectRuntimeClient picks the client mode from env: RUNTIME_MODE=http
// (or CUMORA_AGENT_RUNTIME_URL set) → HTTP, else the InProc impl
// (pod-agent.ts select parity).
func SelectRuntimeClient(inproc AgentRuntimeClient) AgentRuntimeClient {
	mode := strings.TrimSpace(strings.ToLower(envOr("RUNTIME_MODE", "")))
	baseURL := strings.TrimSpace(envOr("CUMORA_AGENT_RUNTIME_URL", ""))
	token := strings.TrimSpace(envOr("CUMORA_AGENT_RUNTIME_TOKEN", ""))
	if mode == "http" || (baseURL != "" && token != "") {
		if baseURL != "" && token != "" {
			return NewHttpRuntimeClient(HttpClientOptions{BaseURL: baseURL, Token: token})
		}
	}
	return inproc
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
