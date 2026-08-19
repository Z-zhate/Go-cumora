// Codex JSON-RPC engine (server/src/agents/computer/engine.ts
// CodexSession parity). Persistent session over
// `codex app-server --listen stdio://` — Codex's NATIVE context
// management + auto-compaction. Handshake: initialize → initialized →
// thread/start|resume (developerInstructions carry the standing
// prompt); each wake is one turn/start, resolved on turn/completed.
// Per-turn usage is the delta of the running thread token total.
package computer

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// CodexEngineConfig controls the app-server session.
type CodexEngineConfig struct {
	Bin    string   // codex binary (default "codex")
	Args   []string // extra spawn args
	Home   string   // cwd (must be a git repo for app-server)
	Model  string   // codex model (e.g. codex-mini / codex-latest)
	Resume string   // thread id to resume
	// StandingPrompt becomes developerInstructions on thread/start.
	StandingPrompt string
	OnHopUsage     func(EngineHopReport)
	OnLog          func(line string)
}

// CodexEngine is one persistent app-server session.
type CodexEngine struct {
	cfg   CodexEngineConfig
	cmd   *exec.Cmd
	stdin io.WriteCloser
	mu    sync.Mutex

	reqID           int
	initID          int
	threadReqID     int
	threadWasResume bool
	threadID        string
	activeTurn      string
	ready           bool
	queued          string
	closed          bool
	pending         *pendingRun

	cum      codexTokens
	turnBase codexTokens
}

type codexTokens struct {
	input, cached, output int64
}

// NewCodexEngine spawns app-server and begins the handshake.
func NewCodexEngine(cfg CodexEngineConfig) (*CodexEngine, error) {
	if cfg.Bin == "" {
		cfg.Bin = "codex"
	}
	args := append([]string{"app-server", "--listen", "stdio://"}, cfg.Args...)
	cmd := exec.Command(cfg.Bin, args...)
	if cfg.Home != "" {
		cmd.Dir = cfg.Home
	}
	cmd.Env = append(os.Environ(), "CODEX_HOME="+cfg.Home)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}
	e := &CodexEngine{
		cfg: cfg, stdin: stdin,
		threadID: cfg.Resume, threadWasResume: cfg.Resume != "",
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex: %w", err)
	}
	e.cmd = cmd
	go e.readLoop(stdout)
	go e.stderrLoop(stderr)
	// Begin handshake (queueMicrotask parity).
	e.mu.Lock()
	e.initID = e.reqLocked("initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "cumora-daemon", "version": "1.0.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	})
	e.mu.Unlock()
	return e, nil
}

func (e *CodexEngine) Alive() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.closed && e.cmd != nil && e.cmd.Process != nil && e.cmd.ProcessState == nil
}

func (e *CodexEngine) SessionID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.threadID
}

func (e *CodexEngine) reqLocked(method string, params map[string]any) int {
	e.reqID++
	id := e.reqID
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	_, _ = e.stdin.Write(append(raw, '\n'))
	return id
}

func (e *CodexEngine) notifyLocked(method string, params map[string]any) {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	_, _ = e.stdin.Write(append(raw, '\n'))
}

// Send queues one wake prompt; resolves on turn/completed.
func (e *CodexEngine) Send(ctx context.Context, prompt string) (EngineRunResult, error) {
	e.mu.Lock()
	if e.closed || e.pending != nil {
		e.mu.Unlock()
		return EngineRunResult{ExitCode: 1, Error: "engine session busy or closed", SessionID: e.threadID}, nil
	}
	ch := make(chan EngineRunResult, 1)
	e.pending = &pendingRun{resolve: func(r EngineRunResult) { ch <- r }}
	ready := e.ready
	threadID := e.threadID
	if ready && threadID != "" {
		e.startTurnLocked(prompt)
	} else {
		e.queued = prompt
	}
	e.mu.Unlock()

	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		e.failPending("engine turn cancelled")
		return <-ch, nil
	}
}

func (e *CodexEngine) startTurnLocked(prompt string) {
	e.turnBase = e.cum
	e.reqLocked("turn/start", map[string]any{
		"threadId": e.threadID,
		"input":    []any{map[string]any{"type": "text", "text": prompt}},
	})
}

// Close terminates the session.
func (e *CodexEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.stdin != nil {
		_ = e.stdin.Close()
	}
	if e.cmd != nil && e.cmd.Process != nil {
		_ = e.cmd.Process.Kill()
	}
	return nil
}

func (e *CodexEngine) settle(r EngineRunResult) {
	e.mu.Lock()
	p := e.pending
	e.pending = nil
	e.mu.Unlock()
	if p != nil {
		p.resolve(r)
	}
}

func (e *CodexEngine) failPending(msg string) {
	e.settle(EngineRunResult{ExitCode: 1, Error: msg, SessionID: e.SessionID()})
}

func (e *CodexEngine) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "{") {
			if e.cfg.OnLog != nil {
				e.cfg.OnLog(line)
			}
			continue
		}
		var msg struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
			Result *struct {
				Thread *struct {
					ID string `json:"id"`
				} `json:"thread"`
				Turn *struct {
					ID string `json:"id"`
				} `json:"turn"`
				TurnID string `json:"turnId"`
			} `json:"result"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			if e.cfg.OnLog != nil {
				e.cfg.OnLog(line)
			}
			continue
		}
		e.handle(msg)
	}
	e.failPending("codex process closed stdin")
}

func (e *CodexEngine) stderrLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if e.cfg.OnLog != nil {
			e.cfg.OnLog("[stderr] " + sc.Text())
		}
	}
}

func (e *CodexEngine) handle(msg struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Result *struct {
		Thread *struct {
			ID string `json:"id"`
		} `json:"thread"`
		Turn *struct {
			ID string `json:"id"`
		} `json:"turn"`
		TurnID string `json:"turnId"`
	} `json:"result"`
	Params map[string]any `json:"params"`
}) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// initialize response → initialized + open the thread.
	if msg.ID != 0 && msg.ID == e.initID {
		e.initID = 0
		if msg.Error != nil {
			e.failPendingLocked("codex initialize failed: " + msg.Error.Message)
			return
		}
		e.notifyLocked("initialized", map[string]any{})
		if e.threadWasResume && e.threadID != "" {
			e.threadReqID = e.reqLocked("thread/resume", map[string]any{"threadId": e.threadID, "cwd": e.cfg.Home, "approvalPolicy": "never", "sandbox": "danger-full-access"})
		} else {
			e.threadReqID = e.reqLocked("thread/start", e.baseThreadParamsLocked())
		}
		return
	}
	// thread/resume failure → fresh thread.
	if msg.Error != nil && msg.ID != 0 && msg.ID == e.threadReqID {
		if e.threadWasResume {
			if e.cfg.OnLog != nil {
				e.cfg.OnLog("[codex] thread/resume failed — starting a fresh thread")
			}
			e.threadWasResume = false
			e.threadID = ""
			e.threadReqID = e.reqLocked("thread/start", e.baseThreadParamsLocked())
			return
		}
		e.failPendingLocked("codex thread start failed: " + msg.Error.Message)
		return
	}
	// thread ready.
	threadID := ""
	if msg.Result != nil && msg.Result.Thread != nil {
		threadID = msg.Result.Thread.ID
	} else if msg.Method == "thread/started" {
		if t, ok := e.paramMap(msg.Params, "thread"); ok {
			threadID, _ = t["id"].(string)
		}
	}
	if threadID != "" {
		e.threadID = threadID
		e.ready = true
		if e.queued != "" && e.pending != nil {
			p := e.queued
			e.queued = ""
			e.startTurnLocked(p)
		}
		return
	}
	// turn id (steering).
	turnID := ""
	if msg.Result != nil {
		if msg.Result.Turn != nil {
			turnID = msg.Result.Turn.ID
		} else {
			turnID = msg.Result.TurnID
		}
	} else if msg.Method == "turn/started" {
		if t, ok := e.paramMap(msg.Params, "turn"); ok {
			turnID, _ = t["id"].(string)
		}
	}
	if turnID != "" {
		e.activeTurn = turnID
	}
	// Running thread token total → per-turn delta usage.
	if msg.Method == "thread/tokenUsage/updated" {
		if tu, ok := e.paramMap(msg.Params, "tokenUsage"); ok {
			e.updateUsageLocked(tu)
		}
		return
	}
	// Item signals (compaction / commands / answers).
	if msg.Method == "item/started" || msg.Method == "item/completed" {
		if item, ok := e.paramMap(msg.Params, "item"); ok {
			ty, _ := item["type"].(string)
			if ty == "contextCompaction" && e.cfg.OnLog != nil {
				e.cfg.OnLog("[codex] native context compaction " + map[bool]string{true: "started", false: "finished"}[msg.Method == "item/started"])
			} else if ty == "commandExecution" && msg.Method == "item/started" && e.cfg.OnLog != nil {
				if cmd, ok := item["command"].(string); ok {
					e.cfg.OnLog("[codex] $ " + truncateStr(strings.Join(strings.Fields(cmd), " "), 200))
				}
			} else if ty == "agentMessage" && msg.Method == "item/completed" && e.cfg.OnLog != nil {
				if text, ok := item["text"].(string); ok && strings.TrimSpace(text) != "" {
					e.cfg.OnLog("[codex] » " + truncateStr(strings.Join(strings.Fields(text), " "), 200))
				}
			}
		}
		return
	}
	// Request-level error → fail the in-flight turn.
	if msg.Error != nil && msg.ID != 0 {
		e.failPendingLocked("codex app-server request failed: " + msg.Error.Message)
		return
	}
	// Turn finished.
	if msg.Method == "turn/completed" {
		failed := ""
		if turn, ok := e.paramMap(msg.Params, "turn"); ok {
			if status, _ := turn["status"].(string); status == "failed" {
				if errMap, ok := turn["error"].(map[string]any); ok {
					failed, _ = errMap["message"].(string)
				}
				if failed == "" {
					failed = "codex turn failed"
				}
			}
		}
		// Per-hop trajectory: Codex reports only turn-level totals → one
		// row per turn with the delta (hopIndex 1).
		if failed == "" && e.cfg.OnHopUsage != nil && e.cfg.Model != "" {
			delta := codexTokens{
				input:  e.cum.input - e.turnBase.input,
				cached: e.cum.cached - e.turnBase.cached,
				output: e.cum.output - e.turnBase.output,
			}
			e.cfg.OnHopUsage(EngineHopReport{
				Model:    e.cfg.Model,
				Usage:    EngineUsage{InputTokens: int(delta.input), CacheReadInput: int(delta.cached), OutputTokens: int(delta.output)},
				HopIndex: 1,
			})
		}
		e.activeTurn = ""
		r := EngineRunResult{ExitCode: 0, SessionID: e.threadID}
		if failed != "" {
			r = EngineRunResult{ExitCode: 1, Error: failed, SessionID: e.threadID}
		}
		e.settleLocked(r)
		return
	}
	if msg.Method == "error" {
		msgErr := "codex app-server error"
		if m, ok := msg.Params["message"].(string); ok && m != "" {
			msgErr = m
		}
		e.failPendingLocked(msgErr)
	}
}

func (e *CodexEngine) baseThreadParamsLocked() map[string]any {
	p := map[string]any{
		"cwd": e.cfg.Home, "approvalPolicy": "never",
		"sandbox": "danger-full-access", "experimentalRawEvents": true,
	}
	if e.cfg.StandingPrompt != "" {
		p["developerInstructions"] = e.cfg.StandingPrompt
	}
	if e.cfg.Model != "" {
		p["model"] = e.cfg.Model
	}
	return p
}

func (e *CodexEngine) paramMap(params map[string]any, key string) (map[string]any, bool) {
	if params == nil {
		return nil, false
	}
	m, ok := params[key].(map[string]any)
	return m, ok
}

func (e *CodexEngine) updateUsageLocked(total map[string]any) {
	// thread/tokenUsage/updated params.tokenUsage.total = {inputTokens,
	// cachedInputTokens, outputTokens} — the running thread total.
	inner, ok := total["total"].(map[string]any)
	if !ok {
		inner = total
	}
	num := func(v any) int64 {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		}
		return 0
	}
	e.cum = codexTokens{
		input:  num(inner["inputTokens"]),
		cached: num(inner["cachedInputTokens"]),
		output: num(inner["outputTokens"]),
	}
}

// settleLocked/failPendingLocked must be called with e.mu held.
func (e *CodexEngine) settleLocked(r EngineRunResult) {
	p := e.pending
	e.pending = nil
	if p != nil {
		p.resolve(r)
	}
}

func (e *CodexEngine) failPendingLocked(msg string) {
	e.settleLocked(EngineRunResult{ExitCode: 1, Error: msg, SessionID: e.threadID})
}

var _ = time.Second
