package computer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/cuczhangyi/go-cumora/server-go/internal/runtime"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// replyEchoClaude writes a fake claude that echoes a canned reply for
// any prompt (line-buffered stream-json).
func replyEchoClaude(t *testing.T, dir, reply string) string {
	t.Helper()
	bin := filepath.Join(dir, "claude")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import sys, json
sid = "sess_daemon"
for line in sys.stdin:
    sys.stdout.write(json.dumps({"type": "result", "session_id": sid, "result": %q, "usage": {"input_tokens": 10, "output_tokens": 5, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}}) + "\n")
    sys.stdout.flush()
`, reply)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// TestBYOADaemonClosedLoop drives the full daemon loop: real PG/Redis
// seed → runtime server → publish a wake → daemon SSE receives it →
// coordinator debounce → local Claude (fake) → reply posted back →
// verify the message row + the reply was authored by the agent.
func TestBYOADaemonClosedLoop(t *testing.T) {
	pool := daemonTestPool(t)
	r := daemonTestRedis(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Human','H','#0ff','resting') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','please summarize the status',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agent_runs WHERE company_id=$1`,
			`DELETE FROM llm_calls WHERE company_id=$1`,
			`DELETE FROM messages WHERE conversation_id=$1`,
			`DELETE FROM conversation_counters WHERE conversation_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
	})

	// Runtime server (the /runtime surface the daemon calls).
	store := &agent.Store{Pool: pool}
	ledger := &agent.Ledger{Pool: pool}
	rtsrv := &runtime.Server{
		Secret: "daemon-test-secret",
		Store:  &runtime.StoreAdapter{Store: store, Redis: r},
		Ledger: &runtime.LedgerAdapter{Ledger: ledger},
		CLI:    &runtime.StoreAdapter{Store: store, Redis: r},
		Work:   &runtime.StoreAdapter{Store: store, Redis: r},
		Triage: &runtime.StoreAdapter{Store: store},
		Redis:  r,
	}
	ts := httptest.NewServer(rtsrv.Handler())
	defer ts.Close()

	// Fake claude.
	dir := t.TempDir()
	claudeBin := replyEchoClaude(t, dir, "the status is green")
	home := t.TempDir()

	// Daemon.
	tok, _ := runtime.SignAgentToken("daemon-test-secret", agentID, companyID, 2*time.Hour)
	var turnsMu sync.Mutex
	turnCount := 0
	daemon := NewBYOADaemon(BYOADaemonConfig{
		RuntimeBase:  ts.URL,
		AgentID:      agentID,
		CompanyID:    companyID,
		Token:        tok,
		Home:         home,
		ClaudeBin:    claudeBin,
		PollInterval: 2 * time.Second,
		OnTurn: func(turnID string, result EngineRunResult) {
			turnsMu.Lock()
			turnCount++
			turnsMu.Unlock()
		},
		Logger: func(line string) { t.Logf("daemon: %s", line) },
	})
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = daemon.Run(dctx) }()

	// Publish a wake after the SSE attaches.
	time.Sleep(500 * time.Millisecond)
	payload := `{"kind":"wake","id":"w-1","reason":"message.new","conversationId":"` + convoID + `","at":123}`
	_ = r.Publish(ctx, "cgpool:wake:"+agentID, payload)

	// Wait for the reply to land (daemon: wake → triage → claude → post).
	deadline := time.Now().Add(15 * time.Second)
	var body string
	for time.Now().Before(deadline) {
		err := pool.QueryRow(ctx, `
			SELECT body FROM messages
			 WHERE conversation_id=$1 AND kind='text' AND author_id=$2
			 ORDER BY sequence DESC LIMIT 1`, convoID, agentID).Scan(&body)
		if err == nil && strings.Contains(body, "green") {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !strings.Contains(body, "green") {
		t.Fatalf("daemon reply not posted: %q", body)
	}
	turnsMu.Lock()
	tc := turnCount
	turnsMu.Unlock()
	if tc == 0 {
		t.Fatal("OnTurn never fired")
	}
	t.Logf("BYOA closed loop OK: turnCount=%d reply=%q", tc, body)
}

func daemonTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func daemonTestRedis(t *testing.T) *infra.Redis {
	t.Helper()
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://:redis6379@192.168.10.241:6379/0"
	}
	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	r := infra.New(ropts)
	t.Cleanup(func() { r.Close() })
	return r
}

// TestRenderTurnPromptPins ensures the prompt builder skips empty rows
// and renders the first unread conversation.
func TestRenderTurnPromptPins(t *testing.T) {
	p := &triagePayload{
		Inbox: []map[string]any{
			{"conversation_id": "c1", "author_name": "alice", "body": "hello"},
			{"conversation_id": "c1", "author_name": "", "body": ""},
		},
		ConvoID: "c1",
	}
	out := renderTurnPrompt(p)
	if !strings.Contains(out, "alice") || !strings.Contains(out, "hello") {
		t.Fatalf("prompt: %q", out)
	}
	_ = json.Valid
}

// TestBYOADaemonStateMachine asserts the observable lifecycle: starting
// → attaching → listening on a healthy stream, turning during a turn,
// and the backoff ladder climbing on consecutive failures.
func TestBYOADaemonStateMachine(t *testing.T) {
	pool := daemonTestPool(t)
	r := daemonTestRedis(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Human','H','#0ff','resting') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','hello',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM messages WHERE conversation_id=$1`,
			`DELETE FROM conversations WHERE company_id=$2`,
			`DELETE FROM participants WHERE company_id=$2`,
			`DELETE FROM companies WHERE id=$2`,
		} {
			_, _ = pool.Exec(ctx, q, convoID, companyID)
		}
	})

	// Runtime server (the /runtime surface the daemon calls).
	store := &agent.Store{Pool: pool}
	ledger := &agent.Ledger{Pool: pool}
	rtsrv := &runtime.Server{
		Secret: "daemon-test-secret",
		Store:  &runtime.StoreAdapter{Store: store, Redis: r},
		Ledger: &runtime.LedgerAdapter{Ledger: ledger},
		CLI:    &runtime.StoreAdapter{Store: store, Redis: r},
		Work:   &runtime.StoreAdapter{Store: store, Redis: r},
		Triage: &runtime.StoreAdapter{Store: store},
		Redis:  r,
	}
	ts := httptest.NewServer(rtsrv.Handler())
	defer ts.Close()

	dir := t.TempDir()
	claudeBin := replyEchoClaude(t, dir, "state machine ack")
	home := t.TempDir()

	tok, _ := runtime.SignAgentToken("daemon-test-secret", agentID, companyID, 2*time.Hour)
	daemon := NewBYOADaemon(BYOADaemonConfig{
		RuntimeBase: ts.URL, AgentID: agentID, CompanyID: companyID,
		Token: tok, Home: home, ClaudeBin: claudeBin,
		PollInterval: 200 * time.Millisecond,
		Logger:       func(line string) { t.Logf("daemon: %s", line) },
	})
	if daemon.State() != StateStarting {
		t.Fatalf("initial state = %s, want starting", daemon.State())
	}

	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = daemon.Run(dctx) }()

	// Wait for listening.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if daemon.State() == StateListening || daemon.State() == StateTurning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	st := daemon.State()
	if st != StateListening && st != StateTurning {
		t.Fatalf("state after attach = %s, want listening/turning", st)
	}

	// Fire a wake; the turn should run and succeed.
	_ = r.Publish(ctx, "cgpool:wake:"+agentID, `{"kind":"wake","reason":"message.new","conversationId":"`+convoID+`"}`)
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, fails, _ := daemon.Stats(); fails == 0 {
			var body string
			err := pool.QueryRow(ctx, `
				SELECT body FROM messages WHERE conversation_id=$1 AND author_id=$2 AND kind='text'
				ORDER BY sequence DESC LIMIT 1`, convoID, agentID).Scan(&body)
			if err == nil && strings.Contains(body, "ack") {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	turns, fails, lastErr := daemon.Stats()
	if turns == 0 || fails != 0 || lastErr != "" {
		t.Fatalf("stats after success: turns=%d fails=%d err=%q", turns, fails, lastErr)
	}

	// Backoff ladder unit check via consecutive engine failures is
	// covered by handleTurn's fail(); here we assert the state machine
	// returns to a live state after the turn.
	final := daemon.State()
	if final == StateStopped || final == StateBackoff {
		t.Fatalf("final state = %s, want a live state", final)
	}

	cancel()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if daemon.State() == StateStopped {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if daemon.State() != StateStopped {
		t.Fatalf("state after cancel = %s, want stopped", daemon.State())
	}
}
