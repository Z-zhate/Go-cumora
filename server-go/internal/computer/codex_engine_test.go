package computer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeCodex writes a Python fake of `codex app-server --listen stdio://`
// implementing the JSON-RPC handshake + one turn/completed round-trip:
// initialize → initialized notify → thread/start → thread/started →
// turn/start → turn/completed with the echoed text.
func fakeCodex(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "codex")
	script := `#!/usr/bin/env python3
import sys, json

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

reqid = 0
thread_id = "thread_42"
total_tokens = 0
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        reqid = mid
        send({"jsonrpc": "2.0", "id": mid, "result": {"capabilities": {"experimentalApi": True}}})
        send({"jsonrpc": "2.0", "method": "initialized"})
    elif method == "thread/start" or method == "thread/resume":
        send({"jsonrpc": "2.0", "id": mid, "result": {"thread": {"id": thread_id}}})
        send({"jsonrpc": "2.0", "method": "thread/started", "params": {"thread": {"id": thread_id}}})
    elif method == "turn/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"turn": {"id": "turn_1"}}})
        send({"jsonrpc": "2.0", "method": "turn/started", "params": {"turn": {"id": "turn_1"}}})
        total_tokens += 100
        send({"jsonrpc": "2.0", "method": "thread/tokenUsage/updated", "params": {"tokenUsage": {"total": {"inputTokens": total_tokens, "cachedInputTokens": total_tokens // 5, "outputTokens": total_tokens * 2 // 5}}}})
        text = "answer"
        inp = msg.get("params", {}).get("input", [])
        if isinstance(inp, list) and inp:
            item = inp[0]
            if isinstance(item, dict) and item.get("type") == "text":
                text = "answer: " + str(item.get("text", ""))
        send({"jsonrpc": "2.0", "method": "item/completed", "params": {"item": {"type": "agentMessage", "text": text}}})
        send({"jsonrpc": "2.0", "method": "turn/completed", "params": {"turn": {"status": "completed"}}})
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// TestCodexEngineJSONRPCRoundTrip drives the fake app-server: handshake
// → thread/start → turn/start → turn/completed resolves send() with the
// echoed answer; session id = thread id; a second turn reuses the same
// thread (no cold start).
func TestCodexEngineJSONRPCRoundTrip(t *testing.T) {
	dir := t.TempDir()
	bin := fakeCodex(t, dir)
	home := t.TempDir()
	// app-server needs a git repo in cwd; the fake doesn't check, but
	// keep the contract honest by creating one.
	_ = os.MkdirAll(filepath.Join(home, ".git"), 0o755)

	engine, err := NewCodexEngine(CodexEngineConfig{
		Bin:            bin,
		Home:           home,
		Model:          "codex-mini",
		StandingPrompt: "You are a teammate.",
		OnHopUsage: func(r EngineHopReport) {
			if r.Model != "codex-mini" || r.HopIndex != 1 {
				t.Errorf("hop report: %+v", r)
			}
			if r.Usage.InputTokens != 100 || r.Usage.OutputTokens != 40 {
				t.Errorf("hop usage: %+v", r.Usage)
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
	if engine.SessionID() != "thread_42" {
		t.Fatalf("session id = %q, want thread_42", engine.SessionID())
	}

	// Second turn — same thread, no re-handshake.
	r2, err := engine.Send(ctx, "second prompt")
	if err != nil {
		t.Fatal(err)
	}
	if r2.ExitCode != 0 {
		t.Fatalf("run 2 exit=%d err=%q", r2.ExitCode, r2.Error)
	}
	if engine.SessionID() != "thread_42" {
		t.Fatalf("thread changed: %q", engine.SessionID())
	}
	t.Logf("codex JSON-RPC OK: thread=%s turn1=%q turn2=%q", engine.SessionID(), r1.Result, r2.Result)
}

// TestCodexEngineResumeFallbackToFreshThread: thread/resume failure
// falls back to thread/start (stale id / engine switch recovery).
func TestCodexEngineResumeFallbackToFreshThread(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	script := `#!/usr/bin/env python3
import sys, json

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"capabilities": {}}})
        send({"jsonrpc": "2.0", "method": "initialized"})
    elif method == "thread/resume":
        send({"jsonrpc": "2.0", "id": mid, "error": {"message": "thread not found"}})
    elif method == "thread/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"thread": {"id": "fresh_thread"}}})
        send({"jsonrpc": "2.0", "method": "thread/started", "params": {"thread": {"id": "fresh_thread"}}})
    elif method == "turn/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"turn": {"id": "t1"}}})
        send({"jsonrpc": "2.0", "method": "turn/completed", "params": {"turn": {"status": "completed"}}})
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	engine, err := NewCodexEngine(CodexEngineConfig{Bin: bin, Home: home, Resume: "stale_thread"})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	r, err := engine.Send(context.Background(), "hi")
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 0 {
		t.Fatalf("resume fallback failed: %+v", r)
	}
	if engine.SessionID() != "fresh_thread" {
		t.Fatalf("session = %q, want fresh_thread", engine.SessionID())
	}
	t.Logf("resume→fresh fallback OK: %q", engine.SessionID())
}

// TestCodexTurnFailedSurfacesError: turn/completed with status failed
// resolves the send with exit code 1 + the error message.
func TestCodexTurnFailedSurfacesError(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	script := `#!/usr/bin/env python3
import sys, json

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    method = msg.get("method")
    mid = msg.get("id")
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"capabilities": {}}})
        send({"jsonrpc": "2.0", "method": "initialized"})
    elif method == "thread/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"thread": {"id": "t"}}})
        send({"jsonrpc": "2.0", "method": "thread/started", "params": {"thread": {"id": "t"}}})
    elif method == "turn/start":
        send({"jsonrpc": "2.0", "id": mid, "result": {"turn": {"id": "t1"}}})
        send({"jsonrpc": "2.0", "method": "turn/completed", "params": {"turn": {"status": "failed", "error": {"message": "usage limit reached"}}}})
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	engine, err := NewCodexEngine(CodexEngineConfig{Bin: bin, Home: home})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	r, err := engine.Send(context.Background(), "hi")
	if err != nil {
		t.Fatal(err)
	}
	if r.ExitCode != 1 || !strings.Contains(r.Error, "usage limit") {
		t.Fatalf("failed turn: exit=%d err=%q", r.ExitCode, r.Error)
	}
	t.Logf("failed turn OK: %q", r.Error)
}

var _ = fmt.Sprintf
var _ = time.Second
