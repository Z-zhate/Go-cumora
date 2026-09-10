// cumora dm — open (or post into) a private 1-on-1 chat
// (tools.ts tDmWith + private_chat.ts startPrivateChat parity).
// Conversation creation is idempotent: repeated DMs between the same
// pair reuse the existing direct conversation. The partner may be an
// agent OR a human (validated by existence, not agent-ness).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ParticipantBrief is the partner probe (name + kind).
type ParticipantBrief struct {
	Name string
	Kind string
}

// ParticipantBriefByID resolves a participant's display name + kind
// (participantBrief parity; ok=false when absent/departed).
func (s *Store) ParticipantBriefByID(ctx context.Context, id string) (*ParticipantBrief, error) {
	var b ParticipantBrief
	err := s.Pool.QueryRow(ctx,
		`SELECT name, kind FROM participants WHERE id = $1 AND departed_at IS NULL`, id).Scan(&b.Name, &b.Kind)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return &b, nil
}

// FindOrCreateDirect locates (or creates) the 2-member direct
// conversation between a and b — order-independent on members. A fresh
// topic is written onto an existing conversation.
func (s *Store) FindOrCreateDirect(ctx context.Context, aID, bID, companyID, topic string) (string, error) {
	lo, hi := aID, bID
	if hi < lo {
		lo, hi = hi, lo
	}
	// Serialize find-or-create per (company, pair): two concurrent opens
	// raced the check-then-insert and produced duplicate direct
	// conversations (observed: "Atlas ↔ Nova" twice in one millisecond).
	// The advisory xact lock releases on commit/rollback — pool-safe.
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`,
		companyID+":"+lo, hi); err != nil {
		return "", err
	}

	var id string
	query := `
		SELECT id FROM conversations
		 WHERE kind = 'direct'
		   AND members @> $1::jsonb
		   AND members @> $2::jsonb
		   AND jsonb_array_length(members) = 2
		   AND company_id = $3
		 ORDER BY created_at DESC LIMIT 1`
	err = tx.QueryRow(ctx, query,
		jsonArray(aID), jsonArray(bID), companyID).Scan(&id)
	if err == nil {
		if topic != "" {
			_, _ = tx.Exec(ctx,
				`UPDATE conversations SET topic = $2, updated_at = NOW() WHERE id = $1`,
				id, topic)
		}
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		return id, nil
	}
	if err.Error() != "no rows in result set" {
		return "", err
	}

	aBrief, errA := s.ParticipantBriefByID(ctx, aID)
	if errA != nil {
		return "", errA
	}
	bBrief, errB := s.ParticipantBriefByID(ctx, bID)
	if errB != nil {
		return "", errB
	}
	aName, bName := aID, bID
	if aBrief != nil {
		aName = aBrief.Name
	}
	if bBrief != nil {
		bName = bBrief.Name
	}
	id = "direct-" + shortID()
	_, err = tx.Exec(ctx, `
		INSERT INTO conversations (id, kind, title, members, company_id, topic)
		VALUES ($1, 'direct', $2, $3::jsonb, $4, $5)`,
		id, fmt.Sprintf("%s ↔ %s", aName, bName), jsonArray2(aID, bID), companyID, nullIfEmpty(topic))
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

// DMResult is the outcome of a private-chat send.
type DMResult struct {
	ConversationID string
	MessageID      string
}

// DM opens (or reuses) the direct conversation and posts the opening
// message, auto-acking the instigator and publishing CH_MESSAGE_NEW so
// the partner's scheduler wakes.
func DM(ctx context.Context, s *Store, r RedisAccess, instigatorID, partnerID, topic, opening string) (*DMResult, error) {
	if instigatorID == partnerID {
		return nil, fmt.Errorf("cannot open a DM with yourself")
	}
	// Instigator must be a known agent.
	instAgent, err := s.IsAgent(ctx, instigatorID)
	if err != nil {
		return nil, err
	}
	if !instAgent {
		return nil, fmt.Errorf("private-chat instigator is not a known agent")
	}
	// Partner may be an agent OR a human — validate by existence.
	partner, err := s.ParticipantBriefByID(ctx, partnerID)
	if err != nil {
		return nil, err
	}
	if partner == nil {
		return nil, fmt.Errorf("private-chat partner not found: %s", partnerID)
	}

	companyID, err := s.AgentCompany(ctx, instigatorID)
	if err != nil {
		return nil, fmt.Errorf("resolve instigator company: %w", err)
	}
	convoID, err := s.FindOrCreateDirect(ctx, instigatorID, partnerID, companyID, topic)
	if err != nil {
		return nil, err
	}

	seq, err := s.SendMessage(ctx, convoID, instigatorID, opening)
	if err != nil {
		return nil, err
	}
	// Posting auto-acks the instigator on this conversation.
	_, _ = s.Pool.Exec(ctx, `
		INSERT INTO conversation_reads (user_id, conversation_id, last_read_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (user_id, conversation_id) DO UPDATE SET last_read_at = NOW()`,
		instigatorID, convoID)

	// Same channel as every other message — the scheduler wakes the
	// partner and they reply via the normal flow.
	payload, _ := json.Marshal(map[string]any{
		"type":           "message.new",
		"conversationId": convoID,
		"companyId":      companyID,
		"message": map[string]any{
			"id": "m-" + shortID(), "conversationId": convoID, "authorId": instigatorID,
			"kind": "text", "body": opening, "sequence": seq,
			"at": timeNowRFC3339(),
		},
	})
	_ = r.Publish(ctx, chMessageNew, string(payload))
	return &DMResult{ConversationID: convoID, MessageID: ""}, nil
}

func jsonArray(id string) string {
	b, _ := json.Marshal([]string{id})
	return string(b)
}

func jsonArray2(a, b string) string {
	raw, _ := json.Marshal([]string{a, b})
	return string(raw)
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func timeNowRFC3339() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}
