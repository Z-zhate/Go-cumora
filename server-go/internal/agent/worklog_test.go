package agent

import (
	"testing"
	"time"
)

func TestNormalizeWorkSubject(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Warm Pastels  ", "warm pastels"},
		{"warm pastels", "warm pastels"},
		{"  Q3   Plan   v1  ", "q3 plan v1"},
		{"  ", ""},
	}
	for _, c := range cases {
		if got := NormalizeWorkSubject(c.in); got != c.want {
			t.Fatalf("normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if len(NormalizeWorkSubject(string(make([]byte, 200)))) != 80 {
		t.Fatal("subject must be capped at 80 chars")
	}
}

func TestClaimWorkOnceAndHolder(t *testing.T) {
	_, r, ctx := testStack(t)
	scope := nsKey("tenant")
	fieldScope := "tenant:" + scope
	t.Cleanup(func() { _ = r.Del(ctx, WorklogKey(fieldScope)) })

	res, err := ClaimWork(ctx, r, fieldScope, "agent-a", "doc-create", "Quarterly Plan", time.Minute)
	if err != nil || !res.Accepted {
		t.Fatalf("first claim: %+v err=%v", res, err)
	}
	// Second agent loses and learns the holder.
	res, err = ClaimWork(ctx, r, fieldScope, "agent-b", "doc-create", "Quarterly Plan", time.Minute)
	if err != nil || res.Accepted {
		t.Fatalf("second claim must lose: %+v err=%v", res, err)
	}
	if res.Existing == nil || res.Existing.AgentID != "agent-a" {
		t.Fatalf("holder info wrong: %+v", res.Existing)
	}

	// Release by the holder clears it; the next claim wins.
	ReleaseWork(ctx, r, fieldScope, "agent-a", "doc-create", "Quarterly Plan")
	res, err = ClaimWork(ctx, r, fieldScope, "agent-b", "doc-create", "Quarterly Plan", time.Minute)
	if err != nil || !res.Accepted {
		t.Fatalf("post-release claim: %+v err=%v", res, err)
	}
}

func TestClaimWorkHolderOnlyRelease(t *testing.T) {
	_, r, ctx := testStack(t)
	scope := "tenant:" + nsKey("tenant")
	t.Cleanup(func() { _ = r.Del(ctx, WorklogKey(scope)) })

	if _, err := ClaimWork(ctx, r, scope, "agent-a", "doc-create", "Subject X", time.Minute); err != nil {
		t.Fatal(err)
	}
	// Non-holder release must NOT clear agent-a's claim.
	ReleaseWork(ctx, r, scope, "agent-b", "doc-create", "Subject X")
	res, err := ClaimWork(ctx, r, scope, "agent-b", "doc-create", "Subject X", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted {
		t.Fatal("non-holder release wiped the claim")
	}
	if res.Existing == nil || res.Existing.AgentID != "agent-a" {
		t.Fatalf("holder should still be agent-a: %+v", res.Existing)
	}
}

func TestClaimWorkStaleEviction(t *testing.T) {
	_, r, ctx := testStack(t)
	scope := "tenant:" + nsKey("tenant")
	subject := "Stale Subject"
	t.Cleanup(func() { _ = r.Del(ctx, WorklogKey(scope)) })

	if _, err := ClaimWork(ctx, r, scope, "agent-a", "doc-create", subject, time.Minute); err != nil {
		t.Fatal(err)
	}
	// Backdate the entry beyond the TTL.
	field := WorklogField("doc-create", subject)
	raw, err := r.HGet(ctx, WorklogKey(scope), field)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := parseEntry(raw)
	if !ok {
		t.Fatal("bad entry")
	}
	e.StartedAt = time.Now().Add(-2 * time.Minute).UnixMilli()
	if err := r.HSet(ctx, WorklogKey(scope), field, mustJSON(e)); err != nil {
		t.Fatal(err)
	}
	// A stale claim is evicted and re-taken.
	res, err := ClaimWork(ctx, r, scope, "agent-b", "doc-create", subject, time.Minute)
	if err != nil || !res.Accepted {
		t.Fatalf("stale eviction: %+v err=%v", res, err)
	}
}
