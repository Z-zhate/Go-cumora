package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type pollSink struct {
	mu    sync.Mutex
	wakes []string // agentID:reason:convoID
	last  string
}

func (f *pollSink) Wake(_ context.Context, agentID, reason, convoID string, _ *SteerWakePayload, triageNote string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wakes = append(f.wakes, agentID+":"+reason+":"+convoID)
	f.last = triageNote
	return nil
}
func (f *pollSink) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.wakes)
}

func seedPollFixture(t *testing.T, s *Store, ctx context.Context) (authorID, voterID, convoID, companyID, messageID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	authorID, voterID = "agent-a-"+ns, "agent-b-"+ns
	convoID, messageID = "convo-"+ns, "poll-msg-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Author','A','#f00','avail'),
		  ($3,$2,'agent','Voter','V','#0f0','avail')
		  ON CONFLICT DO NOTHING`, []any{authorID, companyID, voterID}},
		{`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, authorID, voterID), companyID}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, []any{convoID}},
		{`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id) VALUES
		  ($1,$2,$3,'poll','{"question":"lunch?"}',1,$4)`,
			[]any{messageID, convoID, authorID, companyID}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return authorID, voterID, convoID, companyID, messageID
}

func pollEvent(companyID, convoID, messageID, actorID string, closed bool) PollUpdatedEvent {
	ev := PollUpdatedEvent{
		Type: "poll.updated", ConversationID: convoID, MessageID: messageID, CompanyID: companyID,
		Poll: struct {
			Question     string `json:"question"`
			Mode         string `json:"mode"`
			Options      []struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			} `json:"options"`
			ExpiresAt    string `json:"expiresAt,omitempty"`
			ClosedAt     string `json:"closedAt,omitempty"`
			ClosedReason string `json:"closedReason,omitempty"`
		}{Question: "lunch?", Mode: "single",
			Options: []struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			}{{ID: "o1", Text: "pizza"}, {ID: "o2", Text: "ramen"}}},
		Tallies: []struct {
			OptionID string   `json:"optionId"`
			Count    int      `json:"count"`
			VoterIDs []string `json:"voterIds"`
		}{{OptionID: "o1", Count: 1, VoterIDs: []string{"someone"}}},
		ActorID: actorID,
	}
	if closed {
		ev.Poll.ClosedAt = "2026-08-19T00:00:00Z"
	}
	return ev
}

func TestPollWakeAuthor(t *testing.T) {
	s, r, ctx := testStack(t)
	authorID, _, convoID, companyID, messageID := seedPollFixture(t, s, ctx)

	sink := &pollSink{}
	handled, err := HandlePollUpdated(ctx, s, r, sink, pollEvent(companyID, convoID, messageID, "voter-xyz", false))
	if err != nil {
		t.Fatal(err)
	}
	if !handled {
		t.Fatal("poll event should be handled")
	}
	if sink.count() != 1 || !strings.HasPrefix(sink.wakes[0], authorID+":poll.updated:") {
		t.Fatalf("author wake: %v", sink.wakes)
	}
	if !strings.Contains(sink.last, "lunch?") {
		t.Fatalf("brief should carry the question: %q", sink.last)
	}

	// Debounce: a second vote within the window is skipped.
	handled, err = HandlePollUpdated(ctx, s, r, sink, pollEvent(companyID, convoID, messageID, "other-voter", false))
	if err != nil {
		t.Fatal(err)
	}
	if handled {
		t.Fatal("duplicate within debounce window must be skipped")
	}
	if sink.count() != 1 {
		t.Fatalf("debounce broken: %d wakes", sink.count())
	}
}

func TestPollWakeSkips(t *testing.T) {
	s, r, ctx := testStack(t)
	authorID, _, convoID, companyID, messageID := seedPollFixture(t, s, ctx)
	sink := &pollSink{}

	// Self-wake skipped: actor == author.
	handled, err := HandlePollUpdated(ctx, s, r, sink, pollEvent(companyID, convoID, messageID, authorID, false))
	if err != nil {
		t.Fatal(err)
	}
	if handled || sink.count() != 0 {
		t.Fatalf("self-wake must be skipped: handled=%v wakes=%v", handled, sink.wakes)
	}

	// Human author skipped: re-point the poll message at a human.
	human := "human-" + strings.TrimPrefix(convoID, "convo-")
	_, _ = s.Pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID)
	_, _ = s.Pool.Exec(ctx, `UPDATE messages SET author_id=$1 WHERE id=$2`, human, messageID)
	// fresh message id to dodge the claim debounce
	msg2 := fmt.Sprintf("poll-msg-2-%d", time.Now().UnixNano())
	_, _ = s.Pool.Exec(ctx, `INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id) VALUES ($1,$2,$3,'poll','{}',2,$4)`,
		msg2, convoID, human, companyID)
	handled, err = HandlePollUpdated(ctx, s, r, sink, pollEvent(companyID, convoID, msg2, "", false))
	if err != nil {
		t.Fatal(err)
	}
	if handled {
		t.Fatal("human-authored poll must not wake")
	}

	// Close events use the separate long claim (and still wake).
	msg3 := fmt.Sprintf("poll-msg-3-%d", time.Now().UnixNano())
	_, _ = s.Pool.Exec(ctx, `INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id) VALUES ($1,$2,$3,'poll','{}',3,$4)`,
		msg3, convoID, authorID, companyID)
	handled, err = HandlePollUpdated(ctx, s, r, sink, pollEvent(companyID, convoID, msg3, "voter-z", true))
	if err != nil {
		t.Fatal(err)
	}
	if !handled {
		t.Fatal("close event should wake the author")
	}
}

