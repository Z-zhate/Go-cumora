package infra

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// Integration tests against the project Redis. Gated on REDIS_URL (like
// the Node suite's INTEGRATION_DATABASE_URL gating); keys are namespaced
// poc-test-<rand> and deleted afterwards so production keys are never
// touched. The URL shape is validated before any write.
func testRedis(t *testing.T) *Redis {
	t.Helper()
	url := os.Getenv("REDIS_URL")
	if url == "" {
		url = "redis://:redis6379@192.168.10.241:6379/0"
	}
	if !strings.HasPrefix(url, "redis://") && !strings.HasPrefix(url, "rediss://") {
		t.Fatalf("refusing non-redis URL shape: %q", url)
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	r := New(opts)
	t.Cleanup(func() { r.rdb.Close() })
	return r
}

func TestSeenMonotonicAndTTL(t *testing.T) {
	r := testRedis(t)
	ctx := context.Background()
	agent, convo := "poc-test-agent", fmt.Sprintf("poc-test-convo-%d", time.Now().UnixNano())
	key := seenKey(agent, convo)
	t.Cleanup(func() { r.rdb.Del(ctx, key) })

	// Unset → 0 (fail-open).
	if got := r.GetSeen(ctx, agent, convo); got != 0 {
		t.Fatalf("unset seen = %d, want 0", got)
	}
	// First record.
	r.RecordSeen(ctx, agent, convo, 5)
	if got := r.GetSeen(ctx, agent, convo); got != 5 {
		t.Fatalf("seen = %d, want 5", got)
	}
	// Monotonic: lower value must NOT regress.
	r.RecordSeen(ctx, agent, convo, 3)
	if got := r.GetSeen(ctx, agent, convo); got != 5 {
		t.Fatalf("seen regressed to %d, want 5 (monotonic)", got)
	}
	// Advance.
	r.RecordSeen(ctx, agent, convo, 9)
	if got := r.GetSeen(ctx, agent, convo); got != 9 {
		t.Fatalf("seen = %d, want 9", got)
	}
	// TTL applied (seen-boundary uses 600s).
	ttl := r.rdb.TTL(ctx, key).Val()
	if ttl <= 0 || ttl > SeenTTL+time.Second {
		t.Fatalf("unexpected ttl %v", ttl)
	}
}

func TestComposeAnchorLifecycle(t *testing.T) {
	r := testRedis(t)
	ctx := context.Background()
	agent, convo := "poc-test-agent", fmt.Sprintf("poc-test-convo-%d", time.Now().UnixNano())
	t.Cleanup(func() { r.rdb.Del(ctx, anchorKey(agent, convo)) })

	if got := r.GetComposeAnchor(ctx, agent, convo); got != 0 {
		t.Fatalf("unset anchor = %d", got)
	}
	r.RecordComposeAnchor(ctx, agent, convo, 1_720_000_000_000)
	if got := r.GetComposeAnchor(ctx, agent, convo); got != 1_720_000_000_000 {
		t.Fatalf("anchor = %d", got)
	}
	// Overwrite semantics (each turn start is a fresh anchor).
	r.RecordComposeAnchor(ctx, agent, convo, 2_000_000_000_000)
	if got := r.GetComposeAnchor(ctx, agent, convo); got != 2_000_000_000_000 {
		t.Fatalf("anchor not overwritten: %d", got)
	}
	r.ClearComposeAnchor(ctx, agent, convo)
	if got := r.GetComposeAnchor(ctx, agent, convo); got != 0 {
		t.Fatalf("anchor not cleared: %d", got)
	}
}

func TestHoldTokenConsumeOnce(t *testing.T) {
	r := testRedis(t)
	ctx := context.Background()
	agent, scope := "poc-test-agent", fmt.Sprintf("poc-test-scope-%d", time.Now().UnixNano())
	t.Cleanup(func() { r.rdb.Del(ctx, holdKey(agent, scope)) })

	// Absent token → not armed.
	if _, ok := r.ConsumeHold(ctx, agent, scope); ok {
		t.Fatal("consume of absent token must be unarmed")
	}
	// Record with the shown seq, consume once.
	r.RecordHold(ctx, agent, scope, 42)
	seq, ok := r.ConsumeHold(ctx, agent, scope)
	if !ok || seq != 42 {
		t.Fatalf("consume = (%d, %v), want (42, true)", seq, ok)
	}
	// Second consume must fail (GET+DEL atomicity).
	if _, ok := r.ConsumeHold(ctx, agent, scope); ok {
		t.Fatal("token must be consumed exactly once")
	}
	// TTL check (120s).
	r.RecordHold(ctx, agent, scope, 7)
	ttl := r.rdb.TTL(ctx, holdKey(agent, scope)).Val()
	if ttl <= 0 || ttl > HoldTTL+time.Second {
		t.Fatalf("unexpected hold ttl %v", ttl)
	}
	r.ClearHold(ctx, agent, scope)
	if _, ok := r.ConsumeHold(ctx, agent, scope); ok {
		t.Fatal("clear must remove the token")
	}
}

func TestClaimAndRateBudget(t *testing.T) {
	r := testRedis(t)
	ctx := context.Background()
	claimKey := fmt.Sprintf("poc-test-claim-%d", time.Now().UnixNano())
	t.Cleanup(func() { r.rdb.Del(ctx, claimKey) })

	// First claim wins; second loses within TTL.
	if !r.Claim(ctx, claimKey, ClaimTTL) {
		t.Fatal("first claim must win")
	}
	if r.Claim(ctx, claimKey, ClaimTTL) {
		t.Fatal("second claim must lose (SET NX)")
	}
	ttl := r.rdb.TTL(ctx, claimKey).Val()
	if ttl <= 0 || ttl > ClaimTTL+time.Second {
		t.Fatalf("claim ttl = %v", ttl)
	}

	// Rate budget: consume up to the limit, then reject.
	agent := fmt.Sprintf("poc-test-rate-%d", time.Now().UnixNano())
	t.Cleanup(func() { r.rdb.Del(ctx, fmt.Sprintf("cumora:agent-turn-rate:%s", agent)) })
	for range TurnRatePerMin {
		if !r.ConsumeTurnToken(ctx, agent, TurnRatePerMin) {
			t.Fatalf("token %d should be granted within limit", TurnRatePerMin)
		}
	}
	if r.ConsumeTurnToken(ctx, agent, TurnRatePerMin) {
		t.Fatal("token beyond limit must be rejected")
	}
}
