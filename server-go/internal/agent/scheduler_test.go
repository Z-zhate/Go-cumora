package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/redis/go-redis/v9"
)

// ---- pure mute-policy tests --------------------------------------------

func TestShouldDeliverToMutedAgent(t *testing.T) {
	cases := []struct {
		name           string
		agentID        string
		kind           string
		body           string
		quotedAuthorID string
		want           bool
	}{
		{"direct always delivered", "agent-1", "direct", "anything", "", true},
		{"quoted reply to me", "agent-1", "group", "noise", "agent-1", true},
		{"quoted reply to other", "agent-1", "group", "noise", "agent-2", false},
		{"plain group message muted", "agent-1", "group", "hi everyone", "", false},
		{"explicit mention", "agent-1", "group", "hey @agent-1 please look", "", true},
		{"mention at line start", "agent-1", "group", "@agent-1 start", "", true},
		{"mention mid-word no", "agent-1", "group", "x@agent-1 no", "", false},
		{"mention suffix word-char no", "agent-1", "group", "hi @agent-1suffix", "", false},
		{"mention followed by dash no", "agent-1", "group", "hi @agent-1-tool", "", false},
		{"mention followed by punctuation yes", "agent-1", "group", "hi @agent-1!", "", true},
		{"mention followed by end yes", "agent-1", "group", "hi @agent-1", "", true},
		{"mention case-insensitive", "agent-1", "group", "hi @AGENT-1 ok", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := shouldDeliverToMutedAgent(c.agentID, c.kind, c.body, c.quotedAuthorID)
			if got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// ---- integration: wake routing ------------------------------------------

// fakeSink records wakes.
type fakeSink struct {
	mu    sync.Mutex
	wakes []string // agentID:reason:convoID
}

func (f *fakeSink) Wake(_ context.Context, agentID, reason, convoID string, _ *SteerWakePayload, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wakes = append(f.wakes, agentID+":"+reason+":"+convoID)
	return nil
}

func (f *fakeSink) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.wakes)
}

func (f *fakeSink) contains(agentID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.wakes {
		if strings.HasPrefix(w, agentID+":") {
			return true
		}
	}
	return false
}

// seedWakeFixture: 3-member convo — agentA (author-adjacent), agentB,
// humanH, third member (agentC). Returns ids.
func seedWakeFixture(t *testing.T, s *Store, ctx context.Context) (companyID, agentA, agentB, agentC, humanH, convoID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	agentA, agentB, agentC = "agent-a-"+ns, "agent-b-"+ns, "agent-c-"+ns
	humanH = "human-" + ns
	convoID = "convo-" + ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','A','A','#f00','avail'),
		  ($3,$2,'agent','B','B','#0f0','avail'),
		  ($4,$2,'agent','C','C','#00f','avail'),
		  ($5,$2,'human','H','H','#f0f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentA, companyID, agentB, agentC, humanH}},
		{`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s","%s","%s"]`, agentA, agentB, agentC, humanH), companyID}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, []any{convoID}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM conversation_mutes WHERE conversation_id=$1`,
			`DELETE FROM agent_runs WHERE company_id=$1`,
			`DELETE FROM llm_calls WHERE company_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = s.Pool.Exec(ctx, q, companyID)
		}
	})
	return companyID, agentA, agentB, agentC, humanH, convoID
}

func publishMessageNew(t *testing.T, r *infra.Redis, ctx context.Context, companyID, convoID, messageID, authorID, body string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"type":           "message.new",
		"conversationId": convoID,
		"companyId":      companyID,
		"message": map[string]any{
			"id": messageID, "conversationId": convoID, "authorId": authorID,
			"kind": "text", "body": body, "sequence": 1,
		},
	})
	if err := r.Publish(ctx, "cgpool:msg.new", string(payload)); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

// TestSchedulerWakeRouting: a human message wakes every agent member
// except the author; the sink receives one wake per recipient.
func TestSchedulerWakeRouting(t *testing.T) {
	s, r, ctx := testStack(t)
	_, agentA, agentB, agentC, humanH, convoID := seedWakeFixture(t, s, ctx)

	sink := &fakeSink{}
	sch := &Scheduler{Redis: r, Store: s, Sink: sink, FanoutConcurrency: 4, Ready: make(chan struct{})}
	go func() {
		_ = sch.Run(ctx)
	}()
	<-sch.Ready // bus is live before publishing (pub/sub has no replay)

	publishMessageNew(t, r, ctx, "", convoID, "msg-"+fmt.Sprint(time.Now().UnixNano()), humanH, "hello team")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && sink.count() < 3 {
		time.Sleep(50 * time.Millisecond)
	}
	if n := sink.count(); n != 3 {
		t.Fatalf("expected 3 wakes, got %d (%v)", n, sink.wakes)
	}
	for _, agent := range []string{agentA, agentB, agentC} {
		if !sink.contains(agent) {
			t.Fatalf("missing wake for %s: %v", agent, sink.wakes)
		}
	}
	if sink.contains(humanH) {
		t.Fatalf("human must not be woken: %v", sink.wakes)
	}
}

// TestSchedulerMutedAndMention: a muted agent is skipped unless the
// message mentions it explicitly.
func TestSchedulerMutedAndMention(t *testing.T) {
	s, r, ctx := testStack(t)
	_, agentA, agentB, agentC, humanH, convoID := seedWakeFixture(t, s, ctx)

	// Mute agentB forever.
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_mutes (user_id, conversation_id, muted_until) VALUES ($1,$2,NULL)`,
		agentB, convoID); err != nil {
		t.Fatal(err)
	}

	sink := &fakeSink{}
	sch := &Scheduler{Redis: r, Store: s, Sink: sink, FanoutConcurrency: 4, Ready: make(chan struct{})}
	go func() { _ = sch.Run(ctx) }()
	<-sch.Ready

	// Plain message: agentB skipped, A + C woken.
	publishMessageNew(t, r, ctx, "", convoID, "msg-"+fmt.Sprint(time.Now().UnixNano()), humanH, "quiet update")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && sink.count() < 2 {
		time.Sleep(50 * time.Millisecond)
	}
	if sink.contains(agentB) {
		t.Fatalf("muted agent woken on plain message: %v", sink.wakes)
	}
	if !sink.contains(agentA) || !sink.contains(agentC) {
		t.Fatalf("unmuted agents should be woken: %v", sink.wakes)
	}

	// @mention: muted agentB wakes.
	pre := sink.count()
	publishMessageNew(t, r, ctx, "", convoID, "msg-"+fmt.Sprint(time.Now().UnixNano()), humanH, "hey @"+agentB+" ping")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && sink.count() <= pre {
		time.Sleep(50 * time.Millisecond)
	}
	if !sink.contains(agentB) {
		t.Fatalf("muted agent must wake on @mention: %v", sink.wakes)
	}
}

// TestSchedulerClaimDedup: two schedulers (or a re-published duplicate)
// deliver only one wake set per message id.
func TestSchedulerClaimDedup(t *testing.T) {
	s, r, ctx := testStack(t)
	_, _, agentB, agentC, humanH, convoID := seedWakeFixture(t, s, ctx)

	sink := &fakeSink{}
	sch := &Scheduler{Redis: r, Store: s, Sink: sink, FanoutConcurrency: 4, Ready: make(chan struct{})}
	go func() { _ = sch.Run(ctx) }()
	<-sch.Ready

	msgID := "msg-dup-" + fmt.Sprint(time.Now().UnixNano())
	publishMessageNew(t, r, ctx, "", convoID, msgID, humanH, "dup test")
	// A second replica-style publish of the SAME message id.
	publishMessageNew(t, r, ctx, "", convoID, msgID, humanH, "dup test")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && sink.count() < 3 {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // allow a spurious second fan-out to land
	if n := sink.count(); n != 3 {
		t.Fatalf("claim dedup broken: %d wakes (%v), want exactly 3 (one wake set for A/B/C)", n, sink.wakes)
	}
	if !sink.contains(agentB) || !sink.contains(agentC) {
		t.Fatalf("missing expected wakes: %v", sink.wakes)
	}
}

// TestWakeBusSinkSyntheticReplay drives replayRepliableWake directly:
// with no subscriber attached it republishes the wake on the interval
// until one lands (scheduler.ts:410-418 parity).
func TestWakeBusSinkSyntheticReplay(t *testing.T) {
	_, r, ctx := testStack(t)
	ns := time.Now().UnixNano()
	agentID := "agent-replay-" + itoa(ns)

	sink := &WakeBusSink{
		Redis:          r,
		ReplayWindow:   3 * time.Second,
		ReplayInterval: 30 * time.Millisecond,
	}
	payload, _ := json.Marshal(map[string]any{"kind": "wake", "reason": "idle"})

	// Give the replay loop a head start (first publish lands at ~30ms,
	// before the subscriber below exists — mirroring a pod still booting).
	go sink.replayRepliableWake(ctx, agentID, payload)
	time.Sleep(60 * time.Millisecond)

	// Simulate the pod attaching its SSE stream mid-window. The first
	// ReceiveTimeout returns the subscribe confirmation; keep polling
	// until an actual message lands.
	deadline := time.Now().Add(3 * time.Second)
	var got map[string]any
	sub := r.Subscribe(ctx, "cgpool:wake:"+agentID)
	defer sub.Close()
	for time.Now().Before(deadline) && got == nil {
		msg, err := sub.ReceiveTimeout(ctx, 200*time.Millisecond)
		if err != nil {
			continue
		}
		if m, ok := msg.(*redis.Message); ok {
			_ = json.Unmarshal([]byte(m.Payload), &got)
		}
	}
	if got == nil {
		t.Fatal("replayed wake never delivered to the simulated pod subscriber")
	}
	if got["kind"] != "wake" || got["reason"] != "idle" {
		t.Fatalf("replayed payload: %v", got)
	}
}

// ensureFunc adapts a function to the PodEnsurer interface.
type ensureFunc func(ctx context.Context, key string, manifest []byte) error

func (f ensureFunc) EnsurePod(ctx context.Context, key string, manifest []byte) error {
	return f(ctx, key, manifest)
}
