// Poll-author wake (scheduler.ts handlePollUpdated parity): when a poll
// moves (vote cast/changed, poll closed), wake the agent who authored it
// so it can watch the tally, nudge laggards, or summarize on close.
// Debounced per message (8s votes / 600s close) and cross-replica safe.
package agent

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// PollUpdatedEvent is the CH_POLLS payload.
type PollUpdatedEvent struct {
	Type           string `json:"type"`
	ConversationID string `json:"conversationId"`
	MessageID      string `json:"messageId"`
	CompanyID      string `json:"companyId,omitempty"`
	Poll           struct {
		Question     string `json:"question"`
		Mode         string `json:"mode"`
		Options      []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"options"`
		ExpiresAt    string `json:"expiresAt,omitempty"`
		ClosedAt     string `json:"closedAt,omitempty"`
		ClosedReason string `json:"closedReason,omitempty"`
	} `json:"poll"`
	Tallies []struct {
		OptionID string   `json:"optionId"`
		Count    int      `json:"count"`
		VoterIDs []string `json:"voterIds"`
	} `json:"tallies"`
	ActorID string `json:"actorId,omitempty"`
}

const (
	pollVoteClaimTTL  = 8 * time.Second
	pollCloseClaimTTL = 600 * time.Second
)

// PollAuthor resolves the poll message's author + conversation members.
func (s *Store) PollAuthor(ctx context.Context, messageID, companyID string) (authorID string, members []string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT m.author_id, c.members
		  FROM messages m
		  JOIN conversations c ON c.id = m.conversation_id
		 WHERE m.id = $1 AND m.company_id = $2`,
		messageID, companyID).Scan(&authorID, &members)
	if err != nil {
		return "", nil, err
	}
	return authorID, members, nil
}

// HandlePollUpdated routes one poll event to the author's wake. Returns
// false when the event was skipped (non-agent author, self-wake, or the
// debounce claim lost).
func HandlePollUpdated(ctx context.Context, s *Store, r *infra.Redis, sink WakeSink, ev PollUpdatedEvent) (bool, error) {
	if ev.CompanyID == "" {
		return false, nil
	}
	authorID, members, err := s.PollAuthor(ctx, ev.MessageID, ev.CompanyID)
	if err != nil {
		return false, err
	}
	// Author must be an agent (humans see the UI update).
	authorIsAgent, err := s.IsAgent(ctx, authorID)
	if err != nil {
		return false, err
	}
	if !authorIsAgent {
		return false, nil
	}
	// No self-wake (the author just voted on / closed their own poll).
	if ev.ActorID != "" && ev.ActorID == authorID {
		return false, nil
	}

	isClose := ev.Poll.ClosedAt != ""
	claimKey := "cumora:poll-vote-wake-claim:" + ev.MessageID
	claimTTL := pollVoteClaimTTL
	if isClose {
		claimKey = "cumora:poll-close-wake-claim:" + ev.MessageID
		claimTTL = pollCloseClaimTTL
	}
	if !r.Claim(ctx, claimKey, claimTTL) {
		return false, nil // another replica or the debounce window
	}

	// Resolve display names for voters + pending members.
	voterSet := map[string]bool{}
	for _, t := range ev.Tallies {
		for _, v := range t.VoterIDs {
			voterSet[v] = true
		}
	}
	ids := make([]string, 0, len(voterSet)+len(members))
	for id := range voterSet {
		ids = append(ids, id)
	}
	pending := []string{}
	for _, m := range members {
		if m != authorID && !voterSet[m] {
			pending = append(pending, m)
		}
	}
	ids = append(ids, pending...)
	if ev.ActorID != "" {
		ids = append(ids, ev.ActorID)
	}
	names, err := s.ParticipantNames(ctx, ids)
	if err != nil {
		names = map[string]string{}
	}

	totalVotes := 0
	for _, t := range ev.Tallies {
		totalVotes += t.Count
	}
	brief := map[string]any{
		"messageId":     ev.MessageID,
		"conversationId": ev.ConversationID,
		"question":      ev.Poll.Question,
		"mode":          ev.Poll.Mode,
		"status":        map[bool]string{true: "closed", false: "open"}[isClose],
		"closedReason":  ev.Poll.ClosedReason,
		"expiresAt":     ev.Poll.ExpiresAt,
		"totalVotes":    totalVotes,
		"tallies":       ev.Tallies,
		"pending":       pending,
		"actorId":       ev.ActorID,
		"phase":         map[bool]string{true: "close", false: "vote"}[isClose],
	}
	_ = names
	if err := sink.Wake(ctx, authorID, "poll.updated", ev.ConversationID, nil, briefJSON(brief)); err != nil {
		return false, err
	}
	return true, nil
}

// ParticipantNames batch-resolves display names (fallback: the id).
func (s *Store) ParticipantNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT id, name FROM participants WHERE id = ANY($1::text[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		found[id] = true
		if name != "" {
			out[id] = name
		} else {
			out[id] = id
		}
	}
	for _, id := range ids {
		if !found[id] {
			out[id] = id
		}
	}
	return out, rows.Err()
}

func briefJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
