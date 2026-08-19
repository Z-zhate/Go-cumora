// Engine adapters — local LLM process behind one agent identity
// (server/src/agents/computer/engine.ts parity, Claude stream-json path).
//
// ClaudeSession spawns `claude -p --input-format stream-json
// --output-format stream-json [--resume <session>]` with a persistent
// stdin/stdout pipe: the process stays alive reading newline-delimited
// user messages and exits when stdin closes. Each send() writes one
// user message and resolves on that turn's `result` event — wakes 2..N
// skip the cold start. Session resume is handled by the daemon passing
// the prior sessionId via --resume.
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

// EngineUsage is the raw Anthropic token usage shape (cache-aware).
type EngineUsage struct {
	InputTokens        int `json:"input_tokens"`
	CacheCreationInput int `json:"cache_creation_input_tokens"`
	CacheReadInput     int `json:"cache_read_input_tokens"`
	OutputTokens       int `json:"output_tokens"`
}

// EngineHopReport is one outbound model call this turn (per-hop ledger
// raw material — assistant events carry message.usage).
type EngineHopReport struct {
	Model     string      `json:"model"`
	Usage     EngineUsage `json:"usage"`
	LatencyMs int64       `json:"latencyMs,omitempty"`
	HopIndex  int         `json:"hopIndex"`
	ToolUses  int         `json:"toolUses"`
	TextChars int         `json:"textChars"`
}

// EngineRunResult is the outcome of one send().
type EngineRunResult struct {
	ExitCode  int
	Error     string
	SessionID string
	Result    string // the turn's final text (from the result event)
	Usage     *EngineUsage
	Model     string
}

// ClaudeEngineConfig controls the persistent session.
type ClaudeEngineConfig struct {
	Bin    string   // claude binary (default "claude")
	Args   []string // extra args (e.g. --model)
	Home   string   // agent home dir (cwd for the child)
	Env    []string // extra env (KEY=VAL)
	Resume string   // session id to resume (--resume)
	// OnHopUsage fires per assistant event with usage (best-effort ledger).
	OnHopUsage func(EngineHopReport)
	// OnLog streams every engine line (daemon log tail).
	OnLog func(line string)
}

// ClaudeEngine is one persistent Claude Code process.
type ClaudeEngine struct {
	cfg     ClaudeEngineConfig
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	mu      sync.Mutex
	sid     string
	curMod  string
	pending *pendingRun
	closed  bool
}

type pendingRun struct {
	resolve func(EngineRunResult)
}

// NewClaudeEngine spawns the stream-json session.
func NewClaudeEngine(cfg ClaudeEngineConfig) (*ClaudeEngine, error) {
	if cfg.Bin == "" {
		cfg.Bin = "claude"
	}
	args := append([]string{"-p", "--input-format", "stream-json", "--output-format", "stream-json"}, cfg.Args...)
	if cfg.Resume != "" {
		args = append(args, "--resume", cfg.Resume)
	}
	cmd := exec.Command(cfg.Bin, args...)
	if cfg.Home != "" {
		cmd.Dir = cfg.Home
	}
	cmd.Env = append(os.Environ(), cfg.Env...)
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
	e := &ClaudeEngine{cfg: cfg, stdin: stdin, sid: cfg.Resume}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start claude: %w", err)
	}
	e.cmd = cmd

	go e.readLoop(stdout)
	go e.stderrLoop(stderr)
	return e, nil
}

// Alive reports whether the process is running and stdin writable.
func (e *ClaudeEngine) Alive() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.closed && e.cmd != nil && e.cmd.Process != nil && e.cmd.ProcessState == nil
}

// SessionID returns the current session id (may be nil until the first
// result event carries one).
func (e *ClaudeEngine) SessionID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sid
}

// Send writes one user message and resolves on the turn's result event.
func (e *ClaudeEngine) Send(ctx context.Context, prompt string) (EngineRunResult, error) {
	e.mu.Lock()
	if e.closed || e.pending != nil {
		e.mu.Unlock()
		return EngineRunResult{ExitCode: 1, Error: "engine session busy or closed"}, nil
	}
	ch := make(chan EngineRunResult, 1)
	e.pending = &pendingRun{resolve: func(r EngineRunResult) { ch <- r }}
	e.mu.Unlock()

	msg := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": prompt}},
		},
	}
	raw, _ := json.Marshal(msg)
	if _, err := e.stdin.Write(append(raw, '\n')); err != nil {
		e.settle(EngineRunResult{ExitCode: 1, Error: "write to engine: " + err.Error(), SessionID: e.SessionID()})
		return <-ch, nil
	}

	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		e.settle(EngineRunResult{ExitCode: 1, Error: "engine turn cancelled", SessionID: e.SessionID()})
		return <-ch, nil
	}
}

// Close terminates the process (closes stdin → child exits).
func (e *ClaudeEngine) Close() error {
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

func (e *ClaudeEngine) settle(r EngineRunResult) {
	e.mu.Lock()
	p := e.pending
	e.pending = nil
	e.mu.Unlock()
	if p != nil {
		p.resolve(r)
	}
}

func (e *ClaudeEngine) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		e.onLine(line)
	}
	// EOF: process exited without a result — settle any pending.
	e.settle(EngineRunResult{ExitCode: 1, Error: "engine process closed stdin", SessionID: e.SessionID()})
}

func (e *ClaudeEngine) stderrLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if e.cfg.OnLog != nil {
			e.cfg.OnLog("[stderr] " + sc.Text())
		}
	}
}

func (e *ClaudeEngine) onLine(line string) {
	if !strings.HasPrefix(line, "{") {
		if e.cfg.OnLog != nil {
			e.cfg.OnLog(line)
		}
		return
	}
	var ev struct {
		Type      string `json:"type"`
		SessionID string `json:"session_id"`
		IsError   bool   `json:"is_error"`
		Subtype   string `json:"subtype"`
		Status    string `json:"status"`
		Result    string `json:"result"`
		Model     string `json:"model"`
		Usage     *struct {
			InputTokens        int `json:"input_tokens"`
			CacheCreationInput int `json:"cache_creation_input_tokens"`
			CacheReadInput     int `json:"cache_read_input_tokens"`
			OutputTokens       int `json:"output_tokens"`
		} `json:"usage"`
		Message *struct {
			Model string `json:"model"`
			Usage *struct {
				InputTokens        int `json:"input_tokens"`
				CacheCreationInput int `json:"cache_creation_input_tokens"`
				CacheReadInput     int `json:"cache_read_input_tokens"`
				OutputTokens       int `json:"output_tokens"`
			} `json:"usage"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		if e.cfg.OnLog != nil {
			e.cfg.OnLog(line)
		}
		return
	}
	if ev.SessionID != "" {
		e.mu.Lock()
		e.sid = ev.SessionID
		e.mu.Unlock()
	}
	if ev.Message != nil && ev.Message.Model != "" {
		e.mu.Lock()
		e.curMod = ev.Message.Model
		e.mu.Unlock()
	}
	// Per-hop trajectory: assistant events carry per-call usage.
	if ev.Type == "assistant" && ev.Message != nil && ev.Message.Usage != nil && ev.Message.Model != "" && e.cfg.OnHopUsage != nil {
		u := ev.Message.Usage
		toolUses, textChars := countAssistantContent(ev.Message.Content)
		e.cfg.OnHopUsage(EngineHopReport{
			Model:    ev.Message.Model,
			Usage:    EngineUsage{InputTokens: u.InputTokens, CacheCreationInput: u.CacheCreationInput, CacheReadInput: u.CacheReadInput, OutputTokens: u.OutputTokens},
			HopIndex: -1, ToolUses: toolUses, TextChars: textChars,
		})
	}
	// Native compaction telemetry.
	if ev.Subtype == "status" && ev.Status == "compacting" && e.cfg.OnLog != nil {
		e.cfg.OnLog("[claude] native context compaction started")
	}
	if ev.Type == "result" {
		u := ev.Usage
		var usage *EngineUsage
		if u != nil {
			usage = &EngineUsage{InputTokens: u.InputTokens, CacheCreationInput: u.CacheCreationInput, CacheReadInput: u.CacheReadInput, OutputTokens: u.OutputTokens}
		}
		e.mu.Lock()
		model := e.curMod
		e.mu.Unlock()
		exit := 0
		errMsg := ""
		if ev.IsError {
			exit = 1
			errMsg = "engine turn error"
			if ev.Result != "" {
				errMsg += ": " + truncateStr(ev.Result, 400)
			}
		}
		e.settle(EngineRunResult{
			ExitCode: exit, Error: errMsg, SessionID: e.SessionID(),
			Result: ev.Result, Usage: usage, Model: model,
		})
	}
}

// countAssistantContent counts tool_use blocks + text length in an
// assistant message's content array (engine.ts countAssistantContent).
func countAssistantContent(content []struct {
	Type string `json:"type"`
	Text string `json:"text"`
	ID   string `json:"id"`
	Name string `json:"name"`
}) (toolUses, textChars int) {
	for _, c := range content {
		if c.Type == "tool_use" {
			toolUses++
		} else {
			textChars += len(c.Text)
		}
	}
	return toolUses, textChars
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// NewClaudeEngineFromConfig is a convenience for tests: spawn with a
// fake claude binary scripted to emit stream-json lines.
func newClaudeEngineForTest(cfg ClaudeEngineConfig) (*ClaudeEngine, error) {
	return NewClaudeEngine(cfg)
}

var _ = time.Second
