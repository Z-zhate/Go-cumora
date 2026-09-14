// Package agent — reply path with the full three-gate dedup contract
// (GO_MIGRATION.md §6.1), ported from cli.ts cmdReply.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// RedisAccess is the Redis surface the reply path needs (the infra
// package implements the seen/hold/claim semantics).
type RedisAccess = *infra.Redis

// ReplyFlags mirrors the cgpool reply flag surface relevant to dedup.
type ReplyFlags struct {
	// SendAnyway acknowledges a prior HELD envelope (needs a live hold
	// token; consumed atomically). Preemptive use is ignored.
	SendAnyway bool
	// Continue (--continue / --also) marks explicit follow-up intent:
	// exempts gates ① and ② (never gate ③).
	Continue bool
	// QuoteMessageID makes this reply a quote of <msg_id>; the
	// referenced message must live in the same conversation, otherwise
	// the call fails (cross-conversation quotes would leak content).
	QuoteMessageID string
}

// ReplyResult is the outcome: either posted (Seq) or held/blocked.
type ReplyResult struct {
	Seq         int64
	MessageID   string
	ExitCode    int
	HeldReason  string
	HeldUpToSeq int64
}

// MonologueWindow is the anti-monologue quiet gap (10 minutes).
const MonologueWindow = 10 * time.Minute

// Reply runs the full gate pipeline for one agent reply. Email
// conversations auto-promote to a real outbound email (cli.ts:1536
// email branch) instead of a plain chat message.
func Reply(ctx context.Context, s *Store, r RedisAccess, me, convoID, body string, flags ReplyFlags) (*ReplyResult, error) {
	return ReplyWithAttachment(ctx, s, r, me, convoID, body, flags, nil)
}

// ReplyWithAttachment is Reply plus an optional attachment payload
// (cli.ts reply --attach* parity).
func ReplyWithAttachment(ctx context.Context, s *Store, r RedisAccess, me, convoID, body string, flags ReplyFlags, attachment map[string]any) (*ReplyResult, error) {
	// Email promotion: reply in a kind='email' conversation goes out as
	// an actual email (the external recipient never sees a chat bubble).
	if kind, err := s.ConversationKind(ctx, convoID); err == nil && kind == "email" {
		if strings.TrimSpace(body) == "" {
			return &ReplyResult{ExitCode: 1, HeldReason: "email replies require a non-empty body"}, nil
		}
		companyID, cerr := s.AgentCompany(ctx, me)
		if cerr != nil {
			return &ReplyResult{ExitCode: 1, HeldReason: "cannot resolve company for " + me}, nil
		}
		messageID, seq, status, _, err := s.EmailReply(ctx, r, nil, convoID, companyID, me, body, true)
		if err != nil {
			return &ReplyResult{ExitCode: 1, HeldReason: err.Error()}, nil
		}
		if status != "sent" {
			return &ReplyResult{ExitCode: 1, HeldReason: "email reply persisted as failed"}, nil
		}
		_ = messageID
		return &ReplyResult{Seq: seq}, nil
	}

	// DM + follow-up exemptions (preflightApplies in cli.ts).
	members, err := s.MemberCount(ctx, convoID)
	if err != nil {
		return nil, err
	}
	preflightApplies := !flags.Continue && members > 2

	// Anti-monologue gate (cli.ts:1536): in 3+ member conversations an
	// agent can't post a second message in a row before anyone else has
	// spoken — unless 10 minutes have passed or --continue/--also.
	if !flags.Continue && members > 2 {
		last, err := s.LastMessage(ctx, convoID)
		if err != nil {
			return nil, err
		}
		if last != nil && last.AuthorID == me {
			age := time.Since(last.CreatedAt)
			if age < MonologueWindow {
				ageSec := int64(age.Seconds())
				if ageSec < 1 {
					ageSec = 1
				}
				return &ReplyResult{
					ExitCode:   1,
					HeldReason: fmt.Sprintf("you already posted in %s %ds ago and nobody has replied yet — you can't post again until someone else speaks. Override only if truly urgent: rerun with --continue.", convoID, ageSec),
				}, nil
			}
		}
	}

	// Hold token: --send-anyway only armed by a prior HELD. The token
	// acknowledges the room AS SHOWN in that HELD envelope — up to peer
	// seq heldUpToSeq. If the room has moved past it, the acknowledgement
	// is VOID: the flag must never skip the gates for messages the agent
	// has NOT been shown (cli.ts:1666 counting-game guard — a preemptive
	// --send-anyway must not ship a stale reply past newer peers).
	heldUpToSeq, hadToken := r.ConsumeHold(ctx, me, "reply:"+convoID)
	sendAnywayArmed := false
	if flags.SendAnyway && hadToken && heldUpToSeq > 0 {
		newer, err := s.PeerMessagesAfter(ctx, convoID, me, heldUpToSeq, 1)
		if err == nil && len(newer) == 0 {
			sendAnywayArmed = true
		} else if err != nil {
			return nil, err
		}
	}

	// Quote target must be in the same conversation (cli.ts:1522 cross-convo
	// guard — a quote is a leak into another convo's content otherwise).
	if flags.QuoteMessageID != "" {
		var ok bool
		if err := s.Pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM messages WHERE id = $1 AND conversation_id = $2)`,
			flags.QuoteMessageID, convoID).Scan(&ok); err != nil || !ok {
			return &ReplyResult{ExitCode: 1, HeldReason: fmt.Sprintf("quote target %q not in conversation %s", flags.QuoteMessageID, convoID)}, nil
		}
	}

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
	var seq int64
	seq, err = s.SendMessageWithQuote(ctx, convoID, me, body, flags.QuoteMessageID, attachment, !flags.Continue, true)
	if err != nil {
		var dup ErrVerbatimDuplicate
		if errors.As(err, &dup) {
			r.RecordSeen(ctx, me, convoID, dup.PeerSeq)
			r.RecordHold(ctx, me, "reply:"+convoID, dup.PeerSeq)
			return heldResult(dup.Error(), dup.PeerSeq), nil
		}
		var mono ErrMonologueDuplicate
		if errors.As(err, &mono) {
			return &ReplyResult{ExitCode: 1, HeldReason: fmt.Sprintf("you already posted in %s %ds ago and nobody has replied yet — you can't post again until someone else speaks. Override only if truly urgent: rerun with --continue.", convoID, mono.AgeSec)}, nil
		}
		var self ErrSelfDuplicate
		if errors.As(err, &self) {
			return &ReplyResult{ExitCode: 1, HeldReason: self.Error()}, nil
		}
		return nil, err
	}
	// Posted: advance my own seen boundary; clear the hold token and
	// compose anchor.
	r.RecordSeen(ctx, me, convoID, seq)
	r.ClearHold(ctx, me, "reply:"+convoID)
	r.ClearComposeAnchor(ctx, me, convoID)
	var messageID string
	_ = s.Pool.QueryRow(ctx, `SELECT id FROM messages WHERE conversation_id=$1 AND author_id=$2 AND sequence=$3 LIMIT 1`, convoID, me, seq).Scan(&messageID)
	if r != nil && messageID != "" {
		var companyID string
		if err := s.Pool.QueryRow(ctx, `SELECT company_id FROM conversations WHERE id=$1`, convoID).Scan(&companyID); err == nil && companyID != "" {
			// Attach the same quoted snapshot the human POST /messages
			// publish carries — without it the renderer's QuoteCard
			// loses its summary on the WS echo and shows
			// "[message deleted]" until reload.
			var quotedAny any
			if flags.QuoteMessageID != "" {
				if q, err := s.QuotedSummary(ctx, convoID, flags.QuoteMessageID); err == nil && len(q) > 0 {
					quotedAny = json.RawMessage(q)
				}
			}
			ev, _ := json.Marshal(map[string]any{
				"type": "message.new", "conversationId": convoID, "companyId": companyID,
				"message": map[string]any{
					"id": messageID, "conversationId": convoID, "authorId": me,
					"kind": "text", "body": body, "sequence": seq, "at": time.Now().UTC().Format(time.RFC3339),
					"attachment": attachment, "quotedMessageId": flags.QuoteMessageID,
					"quoted": quotedAny,
				},
			})
			_ = r.Publish(ctx, "cgpool:msg.new", string(ev))
		}
	}
	return &ReplyResult{Seq: seq, MessageID: messageID}, nil
}
func heldResult(reason string, upToSeq int64) *ReplyResult {
	return &ReplyResult{ExitCode: 2, HeldReason: reason, HeldUpToSeq: upToSeq}
}
