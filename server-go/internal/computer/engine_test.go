package computer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeClaude writes a tiny Python script that speaks the stream-json
// protocol (Python flushes per line, unlike shell block-buffered pipes):
// it reads one user line per turn, emits an assistant event with usage,
// then a result event with the session_id + echoed text.
func fakeClaude(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "claude")
	script := `#!/usr/bin/env python3
import sys, json
sid = "sess_42"
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    result = "echo: " + line
    sys.stdout.write(json.dumps({"type": "assistant", "session_id": sid, "message": {"model": "claude-fake", "usage": {"input_tokens": 10, "output_tokens": 5, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 2}, "content": [{"type": "text", "text": "hello from fake"}]}}) + "\n")
    sys.stdout.write(json.dumps({"type": "result", "session_id": sid, "result": result, "usage": {"input_tokens": 10, "output_tokens": 5, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 2}}) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// TestClaudeEnginePersistentSessionRoundTrip spawns the fake claude
// and verifies: session_id is learned from the result event, send()
// resolves with the echoed text + usage, and a second send() reuses the
// same process without respawn (persistent session).
func TestClaudeEnginePersistentSessionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	bin := fakeClaude(t, dir)

	engine, err := NewClaudeEngine(ClaudeEngineConfig{
		Bin:  bin,
		Home: dir,
		OnHopUsage: func(r EngineHopReport) {
			if r.Model != "claude-fake" {
				t.Errorf("hop model = %q", r.Model)
			}
			if r.Usage.InputTokens != 10 {
				t.Errorf("hop input tokens = %d", r.Usage.InputTokens)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	ctx := context.Background()
	r1, err := engine.Send(ctx, "first prompt")
	if err != nil {
		t.Fatal(err)
	}
	if r1.ExitCode != 0 || r1.Error != "" {
		t.Fatalf("run 1: exit=%d err=%q", r1.ExitCode, r1.Error)
	}
	if !strings.Contains(r1.Result, "first prompt") {
		t.Fatalf("run 1 result = %q", r1.Result)
	}
	if r1.Usage == nil || r1.Usage.InputTokens != 10 || r1.Usage.OutputTokens != 5 {
		t.Fatalf("run 1 usage = %+v", r1.Usage)
	}
	if r1.SessionID == "" {
		t.Fatal("run 1 session id empty")
	}
	if engine.SessionID() != r1.SessionID {
		t.Fatalf("engine sid %q != result sid %q", engine.SessionID(), r1.SessionID)
	}

	// Second turn on the same process — alive, same session.
	if !engine.Alive() {
		t.Fatal("engine not alive after first turn")
	}
	r2, err := engine.Send(ctx, "second prompt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r2.Result, "second prompt") {
		t.Fatalf("run 2 result = %q", r2.Result)
	}
	if engine.SessionID() != r1.SessionID {
		t.Fatalf("session changed across turns: %q -> %q", r1.SessionID, engine.SessionID())
	}
	t.Logf("persistent session OK: sid=%s turn1=%q turn2=%q", r1.SessionID, r1.Result, r2.Result)
}

// TestClaudeEngineResumeArgs verifies --resume is passed when a session
// id is configured (daemon cold-start catch-up path).
func TestClaudeEngineResumeArgs(t *testing.T) {
	dir := t.TempDir()
	bin := fakeClaude(t, dir)
	// Wrap the fake to capture argv.
	capture := filepath.Join(dir, "argv.txt")
	orig := filepath.Join(dir, "claude-real")
	if err := os.Rename(bin, orig); err != nil {
		t.Fatal(err)
	}
	wrapper := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > %s
exec %s "$@"
`, capture, orig)
	if err := os.WriteFile(bin, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}

	engine, err := NewClaudeEngine(ClaudeEngineConfig{
		Bin:    bin,
		Home:   dir,
		Resume: "sess_abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	if _, err := engine.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	argv, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), "--resume") || !strings.Contains(string(argv), "sess_abc") {
		t.Fatalf("resume args missing: %q", string(argv))
	}
	t.Logf("resume args OK: %q", string(argv))
}

// TestClaudeEngineErrorEvent verifies an is_error result surfaces as
// exit code 1 with the error text (no hang).
func TestClaudeEngineErrorEvent(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := `#!/usr/bin/env python3
import sys, json
for line in sys.stdin:
    sys.stdout.write(json.dumps({"type": "result", "session_id": "sess_err", "result": "boom", "is_error": True, "subtype": "max_turns"}) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	engine, err := NewClaudeEngine(ClaudeEngineConfig{Bin: bin, Home: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	r, err := engine.Send(context.Background(), "trigger error")
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 1 || !strings.Contains(r.Error, "boom") {
		t.Fatalf("error event: exit=%d err=%q", r.ExitCode, r.Error)
	}
	t.Logf("error event OK: %q", r.Error)
}

// TestEngineResultJSONShape pins the result wire shape (daemon parses
// the same fields turn.ts consumes).
func TestEngineResultJSONShape(t *testing.T) {
	raw := `{"type":"result","session_id":"sess_1","result":"the answer","usage":{"input_tokens":12,"output_tokens":7,"cache_creation_input_tokens":0,"cache_read_input_tokens":3},"model":"claude-fake"}`
	var ev struct {
		Type      string `json:"type"`
		SessionID string `json:"session_id"`
		Result    string `json:"result"`
		Model     string `json:"model"`
	}
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != "result" || ev.SessionID != "sess_1" || ev.Result != "the answer" {
		t.Fatalf("result shape: %+v", ev)
	}
	_ = time.Second // keep time import warm for future timeout tests
}
