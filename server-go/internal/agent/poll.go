// cumora poll — create / show / vote / close (polls.ts + cli.ts
// cmdPoll parity). Poll payload rides on messages.poll JSONB; votes
// live in poll_votes; each change publishes CH_POLLS (the scheduler's
// poll-author wake consumes it).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	maxPollOptions  = 10
	minPollOptions  = 2
	maxQuestionLen  = 280
	maxOptionLen    = 120
)

// PollOption is one choice.
type PollOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// PollPayload is the messages.poll JSONB shape.
type PollPayload struct {
	Question     string       `json:"question"`
	Mode         string       `json:"mode"`
	Options      []PollOption `json:"options"`
	ExpiresAt    *string      `json:"expiresAt,omitempty"`
	ClosedAt     *string      `json:"closedAt,omitempty"`
	ClosedReason *string      `json:"closedReason,omitempty"`
}

// PollCreate validates and posts a poll message (kind='poll'),
// publishing CH_MESSAGE_NEW with the poll + empty tallies.
func (s *Store) PollCreate(ctx context.Context, r RedisAccess, convoID, companyID, authorID, question, mode string, options []string, expiresInMinutes *int) (messageID string, sequence int64, payload *PollPayload, err error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", 0, nil, fmt.Errorf("question is required")
	}
	if len(question) > maxQuestionLen {
		return "", 0, nil, fmt.Errorf("question too long (max %d chars)", maxQuestionLen)
	}
	if mode != "single" && mode != "multi" {
		return "", 0, nil, fmt.Errorf("mode must be \"single\" or \"multi\"")
	}
	cleaned := []PollOption{}
	seen := map[string]bool{}
	for _, raw := range options {
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		if len(text) > maxOptionLen {
			return "", 0, nil, fmt.Errorf("option too long (max %d chars)", maxOptionLen)
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, PollOption{ID: "opt-" + shortID()[:8], Text: text})
		if len(cleaned) >= maxPollOptions {
			break
		}
	}
	if len(cleaned) < minPollOptions {
		return "", 0, nil, fmt.Errorf("need at least %d distinct options", minPollOptions)
	}
	var expiresAt *string
	if expiresInMinutes != nil && *expiresInMinutes > 0 {
		ms := time.Duration(*expiresInMinutes) * time.Minute
		s := time.Now().Add(ms).UTC().Format(time.RFC3339)
		expiresAt = &s
	}
	payload = &PollPayload{Question: question, Mode: mode, Options: cleaned, ExpiresAt: expiresAt}

	// Membership gate at the boundary.
	var members []string
	if err := s.Pool.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id = $1 AND company_id = $2`,
		convoID, companyID).Scan(&members); err != nil {
		return "", 0, nil, fmt.Errorf("conversation not found")
	}
	memberSet := map[string]bool{}
	for _, m := range members {
		memberSet[m] = true
	}
	if !memberSet[authorID] {
		return "", 0, nil, fmt.Errorf("not a member of this conversation")
	}

	// Polls skip the verbatim gate (kind='poll'), but claim the same
	// atomic sequence.
	seq, err := s.ClaimSequence(ctx, convoID)
	if err != nil {
		return "", 0, nil, err
	}
	messageID = "m-" + shortID()
	body := renderPollBody(payload)
	pollJSON, _ := json.Marshal(payload)
	_, err = s.Pool.Exec(ctx, `
		INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id, poll)
		VALUES ($1,$2,$3,'poll',$4,$5,$6,$7::jsonb)`,
		messageID, convoID, authorID, body, seq, companyID, pollJSON)
	if err != nil {
		return "", 0, nil, err
	}
	// CH_MESSAGE_NEW with the poll + empty tallies.
	ev, _ := json.Marshal(map[string]any{
		"type": "message.new", "conversationId": convoID, "companyId": companyID,
		"message": map[string]any{
			"id": messageID, "conversationId": convoID, "authorId": authorID,
			"kind": "poll", "body": body, "sequence": seq,
			"at": time.Now().UTC().Format(time.RFC3339), "poll": payload, "pollTallies": []any{},
		},
	})
	_ = r.Publish(ctx, chMessageNew, string(ev))
	return messageID, seq, payload, nil
}

// ClaimSequence is the atomic counter claim (shared with the reply path
// but without the verbatim gate).
func (s *Store) ClaimSequence(ctx context.Context, convoID string) (int64, error) {
	var seq int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)
		ON CONFLICT (conversation_id)
		DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
		RETURNING next_sequence - 1`, convoID).Scan(&seq)
	return seq, err
}

// PollTally is one option's rollup.
type PollTally struct {
	OptionID string   `json:"optionId"`
	Count    int      `json:"count"`
	VoterIDs []string `json:"voterIds"`
}

// PollShow returns the poll + tallies + the caller's vote.
func (s *Store) PollShow(ctx context.Context, companyID, messageID, me string) (authorID string, poll *PollPayload, tallies []PollTally, myVotes []string, err error) {
	var pollJSON json.RawMessage
	err = s.Pool.QueryRow(ctx, `
		SELECT poll, author_id FROM messages
		 WHERE id = $1 AND company_id = $2 AND kind = 'poll' LIMIT 1`,
		messageID, companyID).Scan(&pollJSON, &authorID)
	if err != nil {
		return "", nil, nil, nil, fmt.Errorf("poll %s not found", messageID)
	}
	if err := json.Unmarshal(pollJSON, &poll); err != nil || poll == nil {
		return "", nil, nil, nil, fmt.Errorf("poll %s not found", messageID)
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT option_id, COUNT(*)::int, array_agg(voter_participant_id ORDER BY voter_participant_id)
		  FROM poll_votes WHERE message_id = $1 GROUP BY option_id`, messageID)
	if err != nil {
		return "", nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t PollTally
		if err := rows.Scan(&t.OptionID, &t.Count, &t.VoterIDs); err != nil {
			return "", nil, nil, nil, err
		}
		tallies = append(tallies, t)
	}
	if err := rows.Err(); err != nil {
		return "", nil, nil, nil, err
	}
	for _, t := range tallies {
		for _, v := range t.VoterIDs {
			if v == me {
				myVotes = append(myVotes, t.OptionID)
			}
		}
	}
	return authorID, poll, tallies, myVotes, nil
}

// PollVote casts (replacing) the caller's votes under a row lock.
func (s *Store) PollVote(ctx context.Context, r RedisAccess, companyID, messageID, voterID, voterKind string, optionIDs []string) error {
	requested := []string{}
	seen := map[string]bool{}
	for _, o := range optionIDs {
		o = strings.TrimSpace(o)
		if o != "" && !seen[o] {
			seen[o] = true
			requested = append(requested, o)
		}
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var pollJSON json.RawMessage
	var convoID, pollCompany string
	err = tx.QueryRow(ctx, `
		SELECT poll, conversation_id, company_id FROM messages
		 WHERE id = $1 AND company_id = $2 AND kind = 'poll' FOR UPDATE`,
		messageID, companyID).Scan(&pollJSON, &convoID, &pollCompany)
	if err != nil {
		return fmt.Errorf("poll not found")
	}
	var poll PollPayload
	if err := json.Unmarshal(pollJSON, &poll); err != nil {
		return fmt.Errorf("poll not found")
	}
	if poll.ClosedAt != nil {
		return fmt.Errorf("poll is closed")
	}
	var members []string
	if err := tx.QueryRow(ctx,
		`SELECT members FROM conversations WHERE id = $1`, convoID).Scan(&members); err != nil {
		return fmt.Errorf("conversation not found")
	}
	memberSet := map[string]bool{}
	for _, m := range members {
		memberSet[m] = true
	}
	if !memberSet[voterID] {
		return fmt.Errorf("not a member of this conversation")
	}
	if poll.Mode == "single" && len(requested) > 1 {
		return fmt.Errorf("single-choice poll accepts at most one option")
	}
	valid := map[string]bool{}
	for _, o := range poll.Options {
		valid[o.ID] = true
	}
	for _, o := range requested {
		if !valid[o] {
			return fmt.Errorf("unknown option: %s", o)
		}
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM poll_votes WHERE message_id = $1 AND voter_participant_id = $2`,
		messageID, voterID); err != nil {
		return err
	}
	for _, o := range requested {
		if _, err := tx.Exec(ctx, `
			INSERT INTO poll_votes (message_id, voter_participant_id, voter_kind, option_id, company_id)
			VALUES ($1,$2,$3,$4,$5)`,
			messageID, voterID, voterKind, o, companyID); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	// Publish CH_POLLS with fresh tallies (the poll-author wake consumes).
	_, _, tallies, _, err := s.PollShow(ctx, companyID, messageID, voterID)
	if err != nil {
		return nil
	}
	ev, _ := json.Marshal(map[string]any{
		"type": "poll.updated", "conversationId": convoID, "messageId": messageID,
		"companyId": pollCompany, "poll": poll, "tallies": tallies, "actorId": voterID,
	})
	_ = r.Publish(ctx, "cumora:polls", string(ev))
	return nil
}

// PollClose closes a poll (author only).
func (s *Store) PollClose(ctx context.Context, r RedisAccess, companyID, messageID, me string) error {
	var authorID, convoID string
	var pollJSON json.RawMessage
	err := s.Pool.QueryRow(ctx, `
		SELECT author_id, conversation_id, poll FROM messages
		 WHERE id = $1 AND company_id = $2 AND kind = 'poll'`,
		messageID, companyID).Scan(&authorID, &convoID, &pollJSON)
	if err != nil {
		return fmt.Errorf("poll %s not found", messageID)
	}
	if authorID != me {
		return fmt.Errorf("only the poll author can close it")
	}
	var poll PollPayload
	_ = json.Unmarshal(pollJSON, &poll)
	now := time.Now().UTC().Format(time.RFC3339)
	poll.ClosedAt = &now
	reason := "manual"
	poll.ClosedReason = &reason
	pollJSON2, _ := json.Marshal(poll)
	if _, err := s.Pool.Exec(ctx,
		`UPDATE messages SET poll = $2::jsonb WHERE id = $1`, messageID, pollJSON2); err != nil {
		return err
	}
	_, _, tallies, _, _ := s.PollShow(ctx, companyID, messageID, me)
	ev, _ := json.Marshal(map[string]any{
		"type": "poll.updated", "conversationId": convoID, "messageId": messageID,
		"companyId": companyID, "poll": poll, "tallies": tallies, "actorId": me,
	})
	_ = r.Publish(ctx, "cumora:polls", string(ev))
	return nil
}

func renderPollBody(p *PollPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[poll] %s\n", p.Question)
	for _, o := range p.Options {
		fmt.Fprintf(&b, "  %s → %s\n", o.ID, o.Text)
	}
	return b.String()
}
