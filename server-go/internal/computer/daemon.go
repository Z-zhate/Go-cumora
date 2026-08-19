// BYOA daemon main loop (server/src/agents/computer/daemon.ts parity,
// minimal closed loop). The daemon connects to the server's
// /runtime/wake-stream SSE with a per-agent JWT, feeds wakes into the
// WakeCoordinator (debounce + coalesce + busy rerun), and runs each
// debounced batch as ONE local turn: fetch the triage payload, render
// the inbox into a prompt, run the local Claude engine, and post the
// reply back through /runtime/cli. INBOX_POLL fallback keeps the loop
// alive when the SSE connection drops.
package computer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// BYOADaemonConfig wires the daemon to its server + local engine.
type BYOADaemonConfig struct {
	RuntimeBase string // e.g. http://127.0.0.1:8787 — /runtime prefix assumed
	AgentID     string
	CompanyID   string
	Token       string // per-agent runtime JWT
	Home        string // agent home dir (engine cwd)
	ClaudeBin   string // claude binary (default "claude")
	EngineArgs  []string
	// OnTurn fired with the engine output after a successful reply post
	// (observability hook; nil-safe).
	OnTurn func(turnID string, result EngineRunResult)
	// Logger streams daemon lines (nil-safe).
	Logger func(line string)
	// PollInterval is the INBOX_POLL_MS fallback cadence (default 20s).
	PollInterval time.Duration
}

// PairingRequest is the code the desktop app redeems via POST /computers/pair.
type PairingRequest struct {
	CompanyID string
	OwnerID   string
}

// ComputerPayloadRow is the daemon-side placeholder for richer per-host
// state that still lives in daemon.ts; the REST registry surface uses the
// Computer type in registry.go.
type ComputerPayloadRow struct {
	ID        string          `json:"id"`
	CompanyID string          `json:"companyId"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
}

// Registry is the pairing + lifecycle seam exercised by
// POST /computers, /computers/:id/repair, /computers/:id etc. The
// concrete PG implementation is provided by the caller via the agent
// store so tests can inject the same pool the API tests already use.
type Registry struct {
	Store *agent.Store
	Redis agent.RedisAccess
}


// BYOADaemon is the runnable sidecarrier for one agent identity.
type BYOADaemon struct {
	cfg BYOADaemonConfig
	hc  *http.Client
}

// NewBYOADaemon builds the daemon (no network until Run).
func NewBYOADaemon(cfg BYOADaemonConfig) *BYOADaemon {
	if cfg.ClaudeBin == "" {
		cfg.ClaudeBin = "claude"
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 20 * time.Second
	}
	return &BYOADaemon{cfg: cfg, hc: &http.Client{Timeout: 60 * time.Second}}
}

func (d *BYOADaemon) logf(format string, args ...any) {
	if d.cfg.Logger != nil {
		d.cfg.Logger(fmt.Sprintf(format, args...))
	}
}

// Run drives the loop until ctx is cancelled: attach to the SSE wake
// stream; on each wake event run one debounced turn; when the stream
// dies, fall back to INBOX_POLL polling so wakes are never missed.
func (d *BYOADaemon) Run(ctx context.Context) error {
	coord := NewWakeCoordinator(DefaultCoordinatorConfig(), d.handleTurn)
	defer coord.Close()

	for {
		if ctx.Err() != nil {
			return nil
		}
		d.logf("[daemon] attaching wake stream for %s", d.cfg.AgentID)
		err := d.attachAndServe(ctx, coord)
		if ctx.Err() != nil {
			return nil
		}
		d.logf("[daemon] wake stream dropped (%v) — falling back to inbox poll", err)
		// INBOX_POLL_MS fallback: poll the triage payload; non-empty
		// inbox means work arrived while disconnected.
		if err := d.pollOnce(ctx, coord); err != nil {
			d.logf("[daemon] poll error: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(d.cfg.PollInterval):
		}
	}
}

// attachAndServe reads the SSE stream and submits each wake to the
// coordinator. Returns when the stream closes or ctx cancels.
func (d *BYOADaemon) attachAndServe(ctx context.Context, coord *WakeCoordinator) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.RuntimeBase+"/runtime/wake-stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	resp, err := d.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("wake-stream status %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var event, data strings.Builder
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event.Reset()
			event.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "event: ")))
		case strings.HasPrefix(line, "data: "):
			data.Reset()
			data.WriteString(strings.TrimPrefix(line, "data: "))
			raw := []byte(strings.TrimSpace(data.String()))
			if len(raw) == 0 {
				continue
			}
			var frame struct {
				ConversationID string `json:"conversationId"`
				Reason         string `json:"reason"`
			}
			if err := json.Unmarshal(raw, &frame); err != nil {
				d.logf("[daemon] bad wake frame: %v", err)
				continue
			}
			reason := frame.Reason
			if reason == "" && event.Len() > 0 {
				reason = event.String()
			}
			wake := Wake{AgentID: d.cfg.AgentID, ConversationID: frame.ConversationID, Reason: reason}
			d.logf("[daemon] wake: %s", reason)
			if err := coord.Submit(ctx, wake); err != nil {
				d.logf("[daemon] submit: %v", err)
			}
		case line == "":
			event.Reset()
			data.Reset()
		}
	}
	return sc.Err()
}

// pollOnce is the INBOX_POLL fallback: fetch the triage payload; a
// non-empty inbox is a wake (the coordinator dedupes against the SSE
// path via fingerprint-free coalescing — a duplicate just reruns with
// the same unread snapshot, which is correctness-safe).
func (d *BYOADaemon) pollOnce(ctx context.Context, coord *WakeCoordinator) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.RuntimeBase+"/runtime/inbox-triage/payload", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	resp, err := d.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("triage payload status %d", resp.StatusCode)
	}
	var payload struct {
		Inbox []any `json:"inbox"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return err
	}
	if len(payload.Inbox) == 0 {
		return nil
	}
	return coord.Submit(ctx, Wake{AgentID: d.cfg.AgentID, Reason: "inbox-poll"})
}

// handleTurn runs one debounced batch as a single local turn.
func (d *BYOADaemon) handleTurn(ctx context.Context, agentID string, wakes []Wake) error {
	if agentID != d.cfg.AgentID {
		return nil
	}
	start := time.Now()
	d.logf("[daemon] turn start: %d wakes", len(wakes))

	// Fetch the triage payload (persona + inbox + context).
	payload, err := d.fetchTriagePayload(ctx)
	if err != nil {
		return err
	}
	prompt := renderTurnPrompt(payload)
	if strings.TrimSpace(prompt) == "" {
		d.logf("[daemon] no actionable inbox — skipping turn")
		return nil
	}

	// Run the local engine (persistent session; cold start on first).
	engine, err := NewClaudeEngine(ClaudeEngineConfig{
		Bin:  d.cfg.ClaudeBin,
		Args: d.cfg.EngineArgs,
		Home: d.cfg.Home,
		OnHopUsage: func(r EngineHopReport) {
			d.logf("[daemon] hop usage: %s in=%d out=%d tools=%d chars=%d", r.Model, r.Usage.InputTokens, r.Usage.OutputTokens, r.ToolUses, r.TextChars)
		},
		OnLog: func(line string) { d.logf("[claude] %s", line) },
	})
	if err != nil {
		return fmt.Errorf("spawn engine: %w", err)
	}
	defer engine.Close()
	res, err := engine.Send(ctx, prompt)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		d.logf("[daemon] engine error: %s", res.Error)
		return nil
	}
	d.logf("[daemon] engine result (%d ms): %s", time.Since(start).Milliseconds(), truncateStr(res.Result, 120))

	// Post the reply back through /runtime/cli.
	if err := d.postReply(ctx, payload.ConvoID, res.Result); err != nil {
		d.logf("[daemon] reply post failed: %v", err)
		return err
	}
	if d.cfg.OnTurn != nil {
		d.cfg.OnTurn(fmt.Sprintf("turn-%d", start.UnixMilli()), res)
	}
	return nil
}

type triagePayload struct {
	AgentID string           `json:"agentId"`
	Inbox   []map[string]any `json:"inbox"`
	ConvoID string
}

func (d *BYOADaemon) fetchTriagePayload(ctx context.Context) (*triagePayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.RuntimeBase+"/runtime/inbox-triage/payload", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("triage payload status %d", resp.StatusCode)
	}
	var p triagePayload
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return nil, err
	}
	// First unread conversation (the wake target).
	for _, m := range p.Inbox {
		if cid, ok := m["conversation_id"].(string); ok && cid != "" {
			p.ConvoID = cid
			break
		}
	}
	return &p, nil
}

// renderTurnPrompt builds the local-brain prompt from the payload
// (persona + inbox lines + context tail).
func renderTurnPrompt(p *triagePayload) string {
	var b strings.Builder
	for _, m := range p.Inbox {
		author, _ := m["author_name"].(string)
		body, _ := m["body"].(string)
		if author == "" {
			author, _ = m["author_id"].(string)
		}
		if body == "" {
			continue
		}
		fmt.Fprintf(&b, "[%s] %s: %s\n", m["conversation_id"], author, truncateStr(body, 400))
	}
	return b.String()
}

// postReply posts the engine's final text as a reply via /runtime/cli.
func (d *BYOADaemon) postReply(ctx context.Context, convoID, text string) error {
	body, _ := json.Marshal(map[string]any{
		"argv": []string{"reply", convoID, text},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.cfg.RuntimeBase+"/runtime/cli", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("reply post status %d: %s", resp.StatusCode, raw)
	}
	var out struct {
		ExitCode int    `json:"exitCode"`
		Text     string `json:"text"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.ExitCode != 0 {
		return fmt.Errorf("reply HELD: %s", out.Text)
	}
	return nil
}
