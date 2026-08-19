package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func seedPollConvo(t *testing.T, s *Store, ctx context.Context) (agentA, agentB, companyID, convoID string) {
	t.Helper()
	var agentID2 string
	agentA, agentID2 = seedMemoryFixture(t, s, ctx)
	companyID = agentID2
	agentB = "agent-b-" + shortID()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	convoID = "convo-" + ns
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'agent','Peer','P','#0f0','avail') ON CONFLICT DO NOTHING`, agentB, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, agentA, agentB), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,1)`, convoID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM poll_votes WHERE message_id IN (SELECT id FROM messages WHERE conversation_id=$1)`,
			`DELETE FROM messages WHERE conversation_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = s.Pool.Exec(ctx, q, convoID)
		}
	})
	return agentA, agentB, companyID, convoID
}

func TestPollCreateShowVoteClose(t *testing.T) {
	s, r, ctx := testStack(t)
	agentA, agentB, companyID, convoID := seedPollConvo(t, s, ctx)

	// Create.
	msgID, seq, poll, err := s.PollCreate(ctx, r, convoID, companyID, agentA,
		"lunch?", "single", []string{"pizza", "ramen", "Pizza", ""}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1 || len(poll.Options) != 2 { // dedup + empty skipped
		t.Fatalf("create: seq=%d options=%d", seq, len(poll.Options))
	}
	// Validation: too few options.
	if _, _, _, err := s.PollCreate(ctx, r, convoID, companyID, agentA, "q?", "single", []string{"only"}, nil); err == nil {
		t.Fatal("min options validation missing")
	}
	// Non-member create rejected.
	if _, _, _, err := s.PollCreate(ctx, r, convoID, companyID, "ghost", "q?", "single", []string{"a", "b"}, nil); err == nil {
		t.Fatal("membership gate missing")
	}

	// Vote.
	optID := poll.Options[0].ID
	if err := s.PollVote(ctx, r, companyID, msgID, agentB, "agent", []string{optID}); err != nil {
		t.Fatal(err)
	}
	// Single-mode: two options rejected.
	if err := s.PollVote(ctx, r, companyID, msgID, agentB, "agent", []string{optID, poll.Options[1].ID}); err == nil {
		t.Fatal("single-mode cap missing")
	}
	// Unknown option rejected.
	if err := s.PollVote(ctx, r, companyID, msgID, agentB, "agent", []string{"opt-nope"}); err == nil {
		t.Fatal("unknown option must fail")
	}

	// Show: tally + my vote.
	authorID, shown, tallies, myVotes, err := s.PollShow(ctx, companyID, msgID, agentB)
	if err != nil {
		t.Fatal(err)
	}
	if authorID != agentA || shown.Question != "lunch?" {
		t.Fatalf("show: %s %q", authorID, shown.Question)
	}
	if len(tallies) != 1 || tallies[0].Count != 1 || len(myVotes) != 1 {
		t.Fatalf("tallies: %+v myVotes=%v", tallies, myVotes)
	}

	// Close: non-author rejected, author closes.
	if err := s.PollClose(ctx, r, companyID, msgID, agentB); err == nil {
		t.Fatal("non-author close must fail")
	}
	if err := s.PollClose(ctx, r, companyID, msgID, agentA); err != nil {
		t.Fatal(err)
	}
	// Voting after close rejected.
	if err := s.PollVote(ctx, r, companyID, msgID, agentB, "agent", []string{optID}); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("closed poll vote: %v", err)
	}
}
