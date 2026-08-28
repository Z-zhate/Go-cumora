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
	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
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

// DaemonState is the observable lifecycle state (daemon.ts parity:
// the desktop app surfaces this in the tray UI).
type DaemonState string

const (
	StateStarting  DaemonState = "starting"  // constructed, not yet attached
	StateAttaching DaemonState = "attaching" // SSE wake stream connecting
	StateListening DaemonState = "listening" // stream live, waiting for wakes
	StateTurning   DaemonState = "turning"   // engine running a turn
	StatePolling   DaemonState = "polling"   // SSE dead, inbox-poll fallback
	StateBackoff   DaemonState = "backoff"   // repeated failures, cooling down
	StateStopped   DaemonState = "stopped"   // ctx cancelled / Close called
)

// backoff schedule for consecutive turn failures (daemon.ts
// rate-limit backoff parity): 5s → 10s → 20s → 40s → 80s, capped.
const (
	daemonBackoffBase       = 5 * time.Second
	daemonBackoffMax        = 80 * time.Second
	daemonBackoffResetAfter = 3 // consecutive successes reset the ladder
)

// BYOADaemon is the runnable sidecarrier for one agent identity.
type BYOADaemon struct {
	cfg BYOADaemonConfig
	hc  *http.Client

	mu          sync.Mutex
	state       DaemonState
	engine      *ClaudeEngine // persistent engine session (reused across turns)
	consecFails int           // consecutive turn failures driving backoff
	consecOKs   int           // consecutive successes (reset the ladder)
	backoffFor  time.Duration // current backoff delay
	turnsDone   int
	lastErr     string
}

// NewBYOADaemon builds the daemon (no network until Run).
func NewBYOADaemon(cfg BYOADaemonConfig) *BYOADaemon {
	if cfg.ClaudeBin == "" {
		cfg.ClaudeBin = "claude"
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 20 * time.Second
	}
	return &BYOADaemon{cfg: cfg, hc: &http.Client{Timeout: 60 * time.Second}, state: StateStarting}
}

// State returns the current lifecycle state (thread-safe).
func (d *BYOADaemon) State() DaemonState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

// Stats returns the lifetime counters (thread-safe).
func (d *BYOADaemon) Stats() (turns int, consecFails int, lastErr string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.turnsDone, d.consecFails, d.lastErr
}

// setState transitions the state machine and logs real transitions.
func (d *BYOADaemon) setState(s DaemonState) {
	d.mu.Lock()
	changed := d.state != s
	d.state = s
	d.mu.Unlock()
	if changed {
		d.logf("[daemon] state → %s", s)
	}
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
	defer d.setState(StateStopped)

	for {
		if ctx.Err() != nil {
			return nil
		}
		d.setState(StateAttaching)
		d.logf("[daemon] attaching wake stream for %s", d.cfg.AgentID)
		err := d.attachAndServe(ctx, coord)
		if ctx.Err() != nil {
			return nil
		}
		d.setState(StatePolling)
		d.logf("[daemon] wake stream dropped (%v) — falling back to inbox poll", err)
		// INBOX_POLL_MS fallback: poll the triage payload; non-empty
		// inbox means work arrived while disconnected.
		if err := d.pollOnce(ctx, coord); err != nil {
			d.logf("[daemon] poll error: %v", err)
		}
		// Consecutive failures put the daemon into a backoff state so
		// a downed server doesn't spin the poll loop (daemon.ts
		// rate-limit backoff parity). Successes reset the ladder.
		delay := d.cfg.PollInterval
		d.mu.Lock()
		if d.consecFails > 0 {
			delay = d.backoffFor
			if delay < d.cfg.PollInterval {
				delay = d.cfg.PollInterval
			}
			d.mu.Unlock()
			d.setState(StateBackoff)
			d.mu.Lock()
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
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
	d.setState(StateListening)
	sc := bufio.NewScanner(resp.Body)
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
	var payload triagePayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return err
	}
	if payload.Verdict != nil && !payload.Verdict.Actionable {
		return nil
	}
	if len(payload.Inbox) == 0 && payload.Input == "" {
		return nil
	}
	return coord.Submit(ctx, Wake{AgentID: d.cfg.AgentID, Reason: "inbox-poll"})
}

// handleTurn runs one debounced batch as a single local turn. The
// engine session is reused across turns (persistent stream-json
// session, daemon.ts parity); a failed or dead session is torn down
// and cold-started on the next turn. Consecutive failures drive the
// Run-loop backoff ladder; successes reset it.
func (d *BYOADaemon) handleTurn(ctx context.Context, agentID string, wakes []Wake) error {
	if agentID != d.cfg.AgentID {
		return nil
	}
	start := time.Now()
	d.setState(StateTurning)
	defer func() {
		// The Run loop's next attach/poll cycle restores listening/polling.
		if ctx.Err() == nil {
			d.setState(StateListening)
		}
	}()
	d.logf("[daemon] turn start: %d wakes", len(wakes))

	fail := func(err error) error {
		d.mu.Lock()
		d.consecFails++
		d.consecOKs = 0
		d.lastErr = err.Error()
		d.backoffFor = daemonBackoffBase << min(d.consecFails-1, 4)
		if d.backoffFor > daemonBackoffMax {
			d.backoffFor = daemonBackoffMax
		}
		fails := d.consecFails
		d.mu.Unlock()
		// A broken engine session must not poison the next turn:
		// tear it down so the next turn cold-starts fresh.
		d.mu.Lock()
		if d.engine != nil {
			_ = d.engine.Close()
			d.engine = nil
		}
		d.mu.Unlock()
		d.logf("[daemon] turn failed (%d consecutive): %v — backoff %s", fails, err, d.backoffFor)
		return err
	}

	// Fetch the triage payload (persona + inbox + context).
	payload, err := d.fetchTriagePayload(ctx)
	if err != nil {
		return fail(err)
	}
	prompt := renderTurnPrompt(payload)
	if strings.TrimSpace(prompt) == "" {
		d.logf("[daemon] no actionable inbox — skipping turn")
		return nil
	}

	// Reuse the persistent engine session; spawn on first use.
	d.mu.Lock()
	engine := d.engine
	d.mu.Unlock()
	if engine == nil {
		engine, err = NewClaudeEngine(ClaudeEngineConfig{
			Bin:  d.cfg.ClaudeBin,
			Args: d.cfg.EngineArgs,
			Home: d.cfg.Home,
			OnHopUsage: func(r EngineHopReport) {
				d.logf("[daemon] hop usage: %s in=%d out=%d tools=%d chars=%d", r.Model, r.Usage.InputTokens, r.Usage.OutputTokens, r.ToolUses, r.TextChars)
			},
			OnLog: func(line string) { d.logf("[claude] %s", line) },
		})
		if err != nil {
			return fail(fmt.Errorf("spawn engine: %w", err))
		}
		d.mu.Lock()
		d.engine = engine
		d.mu.Unlock()
	}

	res, err := engine.Send(ctx, prompt)
	if err != nil {
		return fail(err)
	}
	if res.ExitCode != 0 {
		d.logf("[daemon] engine error: %s", res.Error)
		// Engine-level failure counts toward backoff but the reply
		// path stays silent (nothing to post).
		_ = fail(fmt.Errorf("engine exit %d: %s", res.ExitCode, res.Error))
		return nil
	}
	d.logf("[daemon] engine result (%d ms): %s", time.Since(start).Milliseconds(), truncateStr(res.Result, 120))

	// Post the reply back through /runtime/cli.
	if err := d.postReply(ctx, payload.ConvoID, res.Result); err != nil {
		return fail(fmt.Errorf("reply post: %w", err))
	}

	// Success: reset the backoff ladder.
	d.mu.Lock()
	d.turnsDone++
	d.consecFails = 0
	d.consecOKs++
	d.lastErr = ""
	d.backoffFor = 0
	d.mu.Unlock()
	if d.cfg.OnTurn != nil {
		d.cfg.OnTurn(fmt.Sprintf("turn-%d", start.UnixMilli()), res)
	}
	return nil
}

type triagePayload struct {
	AgentID      string           `json:"agentId"`
	Inbox        []map[string]any `json:"inbox"`
	Input        string           `json:"input"`
	Instructions string           `json:"instructions"`
	FailClosed   bool             `json:"failClosed"`
	ConvoID      string
	Verdict      *struct {
		Actionable bool `json:"actionable"`
	} `json:"verdict,omitempty"`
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
	if p.Verdict != nil && !p.Verdict.Actionable {
		return &p, nil
	}
	if p.Verdict != nil && p.Verdict.Actionable || (p.Verdict == nil && p.Input != "" && len(p.Inbox) == 0) {
		inboxReq, err := http.NewRequestWithContext(ctx, http.MethodGet, d.cfg.RuntimeBase+"/runtime/inbox?probe=1", nil)
		if err != nil {
			return nil, err
		}
		inboxReq.Header.Set("Authorization", "Bearer "+d.cfg.Token)
		inboxResp, err := d.hc.Do(inboxReq)
		if err != nil {
			return nil, err
		}
		defer inboxResp.Body.Close()
		if inboxResp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("inbox status %d", inboxResp.StatusCode)
		}
		var snapshot struct {
			Rows []map[string]any `json:"rows"`
		}
		if err := json.NewDecoder(inboxResp.Body).Decode(&snapshot); err != nil {
			return nil, err
		}
		p.Inbox = snapshot.Rows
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
