// Package agent — reply path with the full three-gate dedup contract
// (GO_MIGRATION.md §6.1), ported from cli.ts cmdReply.
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// RedisAccess is the Redis surface the reply path needs (the infra
// package implements the seen/hold/claim semantics).
type RedisAccess = *infra.Redis

// ReplyFlags mirrors the cumora reply flag surface relevant to dedup.
type ReplyFlags struct {
	// SendAnyway acknowledges a prior HELD envelope (needs a live hold
	// token; consumed atomically). Preemptive use is ignored.
	SendAnyway bool
	// Continue (--continue / --also) marks explicit follow-up intent:
	// exempts gates ① and ② (never gate ③).
	Continue bool
}

// ReplyResult is the outcome: either posted (Seq) or HELD.
type ReplyResult struct {
	Seq int64 // posted sequence; 0 when held
	// HeldReason is non-empty when the reply was HELD.
	HeldReason string
	// HeldUpToSeq is the peer seq the HELD envelope showed (arms the
	// hold token for a considered --send-anyway re-run).
	HeldUpToSeq int64
}

// Reply runs the full gate pipeline for one agent reply.
func Reply(ctx context.Context, s *Store, r RedisAccess, me, convoID, body string, flags ReplyFlags) (*ReplyResult, error) {
	// DM + follow-up exemptions (preflightApplies in cli.ts).
	members, err := s.MemberCount(ctx, convoID)
	if err != nil {
		return nil, err
	}
	preflightApplies := !flags.Continue && members > 2

	// Hold token: --send-anyway only armed by a prior HELD.
	_, hadToken := r.ConsumeHold(ctx, me, "reply:"+convoID)
	sendAnywayArmed := flags.SendAnyway && hadToken

	// Gate ① seen-cursor preflight + gate ② verbatim pre-check (same
	// block in cli.ts: only when preflightApplies and no armed token).
	if preflightApplies && !sendAnywayArmed {
		baseline := r.GetSeen(ctx, me, convoID)
		if baseline > 0 {
			newer, err := s.PeerMessagesAfter(ctx, convoID, me, baseline, 8)
			if err != nil {
				return nil, err
			}
			if len(newer) > 0 {
				maxSeq := newer[len(newer)-1].Sequence
				r.RecordSeen(ctx, me, convoID, maxSeq)
				r.RecordHold(ctx, me, "reply:"+convoID, maxSeq)
				return heldResult("you have not been shown newer messages (seq > "+fmt.Sprint(baseline)+")", maxSeq), nil
			}
		}
		// Gate ②: verbatim identical to the immediately-prior peer post.
		if strings.TrimSpace(body) != "" {
			lastPeer, err := s.LastPeerText(ctx, convoID, me)
			if err == nil && lastPeer != nil && strings.TrimSpace(lastPeer.Body) == strings.TrimSpace(body) {
				r.RecordSeen(ctx, me, convoID, lastPeer.Sequence)
				r.RecordHold(ctx, me, "reply:"+convoID, lastPeer.Sequence)
				return heldResult(fmt.Sprintf("verbatim duplicate of the immediately-prior peer post (seq=%d)", lastPeer.Sequence), lastPeer.Sequence), nil
			}
		}
	}

	// Gate ③ (authoritative, atomic): sequence claim + in-tx verbatim
	// re-check. --send-anyway / --continue never bypass it.
	seq, err := s.SendMessage(ctx, convoID, me, body)
	if err != nil {
		var dup ErrVerbatimDuplicate
		if errors.As(err, &dup) {
			r.RecordSeen(ctx, me, convoID, dup.PeerSeq)
			r.RecordHold(ctx, me, "reply:"+convoID, dup.PeerSeq)
			return heldResult(dup.Error(), dup.PeerSeq), nil
		}
		return nil, err
	}

	// Posted: advance my own seen boundary; clear the hold token and
	// compose anchor.
	r.RecordSeen(ctx, me, convoID, seq)
	r.ClearHold(ctx, me, "reply:"+convoID)
	r.ClearComposeAnchor(ctx, me, convoID)
	return &ReplyResult{Seq: seq}, nil
}

func heldResult(reason string, upToSeq int64) *ReplyResult {
	return &ReplyResult{HeldReason: reason, HeldUpToSeq: upToSeq}
}
