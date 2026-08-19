package agent

import (
	"fmt"
	"testing"
	"time"
)

func nsKey(prefix string) string {
	return prefix + fmt.Sprintf("-poc-test-%d", time.Now().UnixNano())
}

// TestStallNudgeClaimOnce: first claim wins, second within cooldown loses.
func TestStallNudgeClaimOnce(t *testing.T) {
	_, r, ctx := testStack(t)
	convo := nsKey("convo")
	t.Cleanup(func() {
		_ = r.Del(ctx, "cumora:nudge:"+convo, "cumora:nudge-declines:"+convo)
	})

	ok, err := ClaimStallNudge(ctx, r, convo, NudgeSourceClassified)
	if err != nil || !ok {
		t.Fatalf("first claim: ok=%v err=%v", ok, err)
	}
	ok, err = ClaimStallNudge(ctx, r, convo, NudgeSourceClassified)
	if err != nil || ok {
		t.Fatalf("second claim within cooldown must lose: ok=%v err=%v", ok, err)
	}
}

// TestStallNudgeFallbackDeclineCap: fallback path stops after 3 claims;
// ResetStallNudgeDeclines restores the budget.
func TestStallNudgeFallbackDeclineCap(t *testing.T) {
	_, r, ctx := testStack(t)
	convo := nsKey("convo")
	t.Cleanup(func() {
		_ = r.Del(ctx, "cumora:nudge:"+convo, "cumora:nudge-declines:"+convo)
	})

	for i := range 3 {
		// Simulate cooldown lapse by deleting the claim key each round.
		_ = r.Del(ctx, "cumora:nudge:"+convo)
		ok, err := ClaimStallNudge(ctx, r, convo, NudgeSourceFallback)
		if err != nil || !ok {
			t.Fatalf("fallback claim %d: ok=%v err=%v", i, ok, err)
		}
	}
	// 4th claim is blocked by the decline cap.
	_ = r.Del(ctx, "cumora:nudge:"+convo)
	ok, err := ClaimStallNudge(ctx, r, convo, NudgeSourceFallback)
	if err != nil || ok {
		t.Fatalf("4th fallback claim must be declined: ok=%v err=%v", ok, err)
	}

	// A new message resets the budget.
	ResetStallNudgeDeclines(ctx, r, convo)
	_ = r.Del(ctx, "cumora:nudge:"+convo)
	ok, err = ClaimStallNudge(ctx, r, convo, NudgeSourceFallback)
	if err != nil || !ok {
		t.Fatalf("post-reset claim: ok=%v err=%v", ok, err)
	}
}

// TestStallNudgeClassifiedUnaffectedByDeclines: the classified path has
// no decline cap (45min cooldown already bounds it).
func TestStallNudgeClassifiedUnaffectedByDeclines(t *testing.T) {
	_, r, ctx := testStack(t)
	convo := nsKey("convo")
	t.Cleanup(func() {
		_ = r.Del(ctx, "cumora:nudge:"+convo, "cumora:nudge-declines:"+convo)
	})

	// Build 5 declines via the fallback path.
	for range 5 {
		_ = r.Del(ctx, "cumora:nudge:"+convo)
		ok, err := ClaimStallNudge(ctx, r, convo, NudgeSourceFallback)
		if err != nil || !ok {
			break
		}
	}
	// Classified path still claims (cooldown key is the same, so delete it).
	_ = r.Del(ctx, "cumora:nudge:"+convo)
	ok, err := ClaimStallNudge(ctx, r, convo, NudgeSourceClassified)
	if err != nil || !ok {
		t.Fatalf("classified claim after declines: ok=%v err=%v", ok, err)
	}
}
