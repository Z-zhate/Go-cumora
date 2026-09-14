// Stall nudge (agenda.ts parity): a stalled conversation is nudged at
// most once per cooldown by exactly one agent. The claim is a per-
// conversation SET NX with a cooldown TTL; the deterministic fallback
// path additionally counts claims so a stall the team has given up on
// stops auto-firing after 3 unanswered nudges (new activity resets the
// counter).
package agent

import (
	"context"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

const (
	// NudgeCooldown: classified-path (LLM-gated) nudges use the long
	// cooldown — a cerebellum "yes, nudge" decision is authoritative.
	NudgeCooldown = 45 * time.Minute
	// NudgeCooldownFallback: the deterministic fallback (cerebellum
	// unavailable) is conservative; a short TTL lets other members get
	// a turn at the same stall with a different big-brain judgment.
	NudgeCooldownFallback = 5 * time.Minute
	// MaxFallbackDeclines: after 3 fallback claims without the stall
	// advancing, stop auto-firing until a new message resets state.
	MaxFallbackDeclines = 3
)

// NudgeSource mirrors the Node source discriminator.
type NudgeSource string

const (
	NudgeSourceClassified NudgeSource = "classified"
	NudgeSourceFallback   NudgeSource = "fallback"
)

// ClaimStallNudge returns true for the FIRST caller across all member
// agents; everyone else (and the same agent on a later heartbeat) gets
// false until the cooldown lapses. Mirrors claimStallNudge.
func ClaimStallNudge(ctx context.Context, r *infra.Redis, conversationID string, source NudgeSource) (bool, error) {
	if source == NudgeSourceFallback {
		declines, err := r.Get(ctx, "cgpool:nudge-declines:"+conversationID)
		if err == nil && declines != "" {
			var n int64
			for _, c := range declines {
				if c < '0' || c > '9' {
					break
				}
				n = n*10 + int64(c-'0')
			}
			if n >= MaxFallbackDeclines {
				return false, nil
			}
		}
	}
	cooldown := NudgeCooldown
	if source == NudgeSourceFallback {
		cooldown = NudgeCooldownFallback
	}
	key := "cgpool:nudge:" + conversationID
	ok := r.Claim(ctx, key, cooldown)
	if ok && source == NudgeSourceFallback {
		declineKey := "cgpool:nudge-declines:" + conversationID
		_, _ = r.Incr(ctx, declineKey)
		_ = r.Expire(ctx, declineKey, NudgeCooldown)
	}
	return ok, nil
}

// ResetStallNudgeDeclines clears the decline counter when a new message
// lands in the conversation (new activity = new state = new budget).
// Fire-and-forget.
func ResetStallNudgeDeclines(ctx context.Context, r *infra.Redis, conversationID string) {
	if conversationID == "" {
		return
	}
	_ = r.Del(ctx, "cgpool:nudge-declines:"+conversationID)
}
