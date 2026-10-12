package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeTurnModel scripted replies.
type fakeTurnModel struct {
	replies []string
	calls   int
}

func (m *fakeTurnModel) Generate(_ context.Context, _ []string) (string, error) {
	if m.calls >= len(m.replies) {
		return "done", nil
	}
	r := m.replies[m.calls]
	m.calls++
	return r, nil
}

type fakeVerifier struct {
	verdict string
	calls   int
}

func (v *fakeVerifier) GenerateJSON(_ context.Context, _ string) (string, error) {
	v.calls++
	return v.verdict, nil
}

func TestTurnRunnerToolLoopAndLedger(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-" + shortID()
	convoID := "convo-" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, agentID, human), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','please summarize the plan',1,$4)`,
		"m-"+shortID(), convoID, human, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM llm_calls WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM agent_runs WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	// Script: tool call (memory note) → terminal status → done.
	toolArgs, _ := json.Marshal(map[string]any{"body": "summarized the plan"})
	statusArgs, _ := json.Marshal(map[string]any{"status": "done", "reason": "summary saved"})
	model := &fakeTurnModel{replies: []string{
		`{"tool":"memory_note","arguments":` + string(toolArgs) + `}`,
		`{"tool":"set_turn_status","arguments":` + string(statusArgs) + `}`,
	}}
	verifier := &fakeVerifier{verdict: `{"complete":true,"reason":"summary saved","next_step":""}`}
	fp := NewFingerprints()
	steer := NewSteerHub()

	var toolCalls int
	tr := &TurnRunner{
		Store: s, Ledger: &Ledger{Pool: s.Pool}, Redis: r, Model: model, Verifier: verifier,
		Fingerprints: fp, Steer: steer,
		Tools: map[string]ToolFunc{
			"memory_note": func(ctx context.Context, argsJSON string) (string, error) {
				toolCalls++
				var a struct {
					Body string `json:"body"`
				}
				_ = json.Unmarshal([]byte(argsJSON), &a)
				return "saved memory " + a.Body, nil
			},
			"set_turn_status": func(ctx context.Context, argsJSON string) (string, error) {
				toolCalls++
				return argsJSON, nil
			},
		},
	}

	out, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "completed" || out.Declared != "done" {
		t.Fatalf("outcome: %+v", out)
	}
	// Both tools ran (memory_note + set_turn_status).
	if toolCalls != 2 {
		t.Fatalf("tool calls = %d, want 2", toolCalls)
	}
	// Ledger rows: 2 model calls with hop extras.
	var llm int
	_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM llm_calls WHERE run_id=$1`, out.RunID).Scan(&llm)
	if llm != 2 {
		t.Fatalf("ledger rows = %d, want 2", llm)
	}
	// Verifier ran.
	if verifier.calls != 1 {
		t.Fatalf("verifier calls = %d, want 1", verifier.calls)
	}
	// Fingerprint advanced (the inbox message id is the fingerprint).
	rows, err := s.LoadInbox(ctx, convoID, 50)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(rows))
	for _, m := range rows {
		ids = append(ids, m.ID)
	}
	if !fp.IsDuplicate(agentID, FingerprintForInbox(ids)) {
		t.Fatal("fingerprint must advance after a completed turn")
	}
}

func TestTurnRunnerFingerprintSkip(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-" + shortID()
	convoID := "convo-" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, agentID, human), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','hello',1,$4)`,
		"m-"+shortID(), convoID, human, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	fp := NewFingerprints()
	model := &fakeTurnModel{replies: []string{"hello there"}}
	tr := &TurnRunner{Store: s, Redis: r, Model: model, Fingerprints: fp}

	// First run completes.
	out1, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil || out1.Status != "completed" {
		t.Fatalf("first run: %+v %v", out1, err)
	}
	// Identical inbox → second run skips without touching the model.
	out2, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatal(err)
	}
	if out2.Status != "skipped" {
		t.Fatalf("second run must skip: %+v", out2)
	}
	if model.calls != 1 {
		t.Fatalf("model calls = %d, want 1 (skip must not call)", model.calls)
	}
}

// TestRunTurnDrainsSteerIntoHistory verifies mid-turn steering: a steer
// pushed into the hub folds into the NEXT hop's model input so the
// agent answers the direct ping within the same turn (steer.ts parity).
func TestRunTurnDrainsSteerIntoHistory(t *testing.T) {
	pool, _, ctx := testPoolT(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		// The human is a member and the message author, so it needs a row before
		// the conversation insert (the members projection trigger FKs
		// participants(id, company_id)).
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Poc Human','H','#00f','avail') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','please work',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agent_runs WHERE company_id=$1`,
			`DELETE FROM llm_calls WHERE company_id=$1`,
			`DELETE FROM messages WHERE conversation_id=$1`,
			`DELETE FROM conversation_counters WHERE conversation_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
	})

	// Echo model: hop 1 returns a JSON tool call (no-op) so the loop
	// continues; hop 2 the drained steer is visible in history.
	echo := &echoModel{}
	hub := NewSteerHub()
	// Simulate a steer arriving mid-turn: queued with a past ArrivedAt
	// (debounce elapsed) BEFORE the turn runs.
	hub.Push(agentID, SteerItem{MessageID: "steer-1", Body: "please focus on X", ArrivedAt: time.Now().Add(-2 * time.Second)})
	echo.fn = func(history []string) string {
		joined := strings.Join(history, "\n")
		// New steer shape: [Mid-turn update — N new messages...] with the
		// body tagged "@author (in conversation <id>)".
		if strings.Contains(joined, "Mid-turn update") && strings.Contains(joined, "please focus on X") {
			return "working on it"
		}
		return `{"tool":"noop"}`
	}
	tr := &TurnRunner{
		Store:  &Store{Pool: pool},
		Ledger: &Ledger{Pool: pool},
		Model:  echo,
		Steer:  hub,
	}
	out, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "completed" {
		t.Fatalf("outcome: %+v", out)
	}
	// The steer must have been drained into the model input at hop 2.
	if !echo.sawSteer {
		t.Fatal("steer text never reached the model input")
	}
	t.Logf("steer drain OK: hops=%d sawSteer=%v", out.Hops, echo.sawSteer)
}

type echoModel struct {
	fn       func(history []string) string
	sawSteer bool
}

func (e *echoModel) Generate(_ context.Context, history []string) (string, error) {
	joined := strings.Join(history, "\n")
	// New steer shape: [Mid-turn update ...] header with tagged bodies.
	if strings.Contains(joined, "Mid-turn update") {
		e.sawSteer = true
	}
	return e.fn(history), nil
}

// fakeStreamModel streams its reply in chunks through Stream().
type fakeStreamModel struct {
	chunks  []string
	calls   int
	failAt  int // -1 = never; abort with err at this chunk index
	failErr error
}

func (m *fakeStreamModel) Generate(ctx context.Context, history []string) (string, error) {
	return strings.Join(m.chunks, ""), nil
}

func (m *fakeStreamModel) Stream(_ context.Context, _ []string) (<-chan StreamChunk, error) {
	m.calls++
	ch := make(chan StreamChunk, len(m.chunks)+2)
	go func() {
		defer close(ch)
		for i, c := range m.chunks {
			if m.failAt >= 0 && i == m.failAt {
				ch <- StreamChunk{Err: m.failErr}
				return
			}
			ch <- StreamChunk{Text: c}
		}
		ch <- StreamChunk{Done: true}
	}()
	return ch, nil
}

func TestTurnRunnerStreamsDeltasAndPosts(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-" + shortID()
	convoID := "convo-" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, agentID, human), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','say hi',1,$4)`,
		"m-"+shortID(), convoID, human, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM llm_calls WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM agent_runs WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	model := &fakeStreamModel{chunks: []string{"he", "llo", " world"}, failAt: -1}
	verifier := &fakeVerifier{verdict: `{"complete":true,"reason":"ok","next_step":""}`}
	var deltas []string
	tr := &TurnRunner{
		Store: s, Ledger: &Ledger{Pool: s.Pool}, Redis: r,
		Model: model, Verifier: verifier,
		Fingerprints: NewFingerprints(), Steer: NewSteerHub(),
		OnStreamDelta: func(d string) { deltas = append(deltas, d) },
	}

	out, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "completed" {
		t.Fatalf("outcome: %+v", out)
	}
	// Deltas forwarded in order; full reply aggregated.
	if strings.Join(deltas, "") != "hello world" || len(deltas) != 3 {
		t.Fatalf("deltas: %v", deltas)
	}
	// The aggregated reply is recorded on the hop ledger row (the
	// message post itself lives with the caller, not the runner).
	var latency int
	if err := s.Pool.QueryRow(ctx,
		`SELECT latency_ms FROM llm_calls WHERE run_id=$1 ORDER BY created_at DESC LIMIT 1`,
		out.RunID).Scan(&latency); err != nil {
		t.Fatalf("hop ledger row missing: %v", err)
	}
	if model.calls != 1 {
		t.Fatalf("stream calls = %d, want 1", model.calls)
	}
}

func TestTurnRunnerStreamErrorFailsHop(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)
	human := "human-" + shortID()
	convoID := "convo-" + shortID()
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','avail') ON CONFLICT DO NOTHING`, human, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, agentID, human), companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx,
		`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, convoID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','hi',1,$4)`,
		"m-"+shortID(), convoID, human, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM llm_calls WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM agent_runs WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	model := &fakeStreamModel{
		chunks:  []string{"par", "tial"},
		failAt:  1,
		failErr: fmt.Errorf("upstream overloaded"),
	}
	tr := &TurnRunner{
		Store: s, Ledger: &Ledger{Pool: s.Pool}, Redis: r,
		Model: model, Verifier: &fakeVerifier{},
		Fingerprints: NewFingerprints(), Steer: NewSteerHub(),
	}

	out, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "failed" || !strings.Contains(out.Summary, "overloaded") {
		t.Fatalf("outcome: %+v", out)
	}
}

func TestRenderSteerBatchVerbatimUnderThreshold(t *testing.T) {
	tr := &TurnRunner{}
	batch := []SteerItem{
		{MessageID: "m1", Body: "first", AuthorName: "alice", ConversationID: "c-1"},
		{MessageID: "m2", Body: "second", AuthorName: "bob", ConversationID: "c-2"},
	}
	lines := tr.renderSteerBatch(batch)
	out := strings.Join(lines, "\n")
	for _, want := range []string{
		"2 new messages received while you were working",
		"@alice (in conversation c-1)",
		"@bob (in conversation c-2)",
		"cgpool reply <that exact id>",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("verbatim batch missing %q:\n%s", want, out)
		}
	}
}

func TestRenderSteerBatchSummarizesOverThreshold(t *testing.T) {
	calls := 0
	tr := &TurnRunner{Summarizer: func(_ context.Context, dropped []string) (string, error) {
		calls++
		return fmt.Sprintf("digest of %d", len(dropped)), nil
	}}
	var batch []SteerItem
	for i := range 5 {
		batch = append(batch, SteerItem{MessageID: fmt.Sprintf("m%d", i), Body: "b", AuthorName: "u", ConversationID: "c"})
	}
	lines := tr.renderSteerBatch(batch)
	out := strings.Join(lines, "\n")
	if calls != 1 {
		t.Fatalf("summarizer calls = %d, want 1", calls)
	}
	if !strings.Contains(out, "summarized") || !strings.Contains(out, "digest of 5") {
		t.Fatalf("summary splice missing:\n%s", out)
	}
}

func TestRenderSteerBatchSummarizerErrorFallsBack(t *testing.T) {
	tr := &TurnRunner{Summarizer: func(_ context.Context, _ []string) (string, error) {
		return "", fmt.Errorf("llm down")
	}}
	batch := []SteerItem{{MessageID: "m1", Body: "hello", AuthorName: "a", ConversationID: "c"}}
	lines := tr.renderSteerBatch(batch)
	out := strings.Join(lines, "\n")
	if !strings.Contains(out, "@a (in conversation c)") || !strings.Contains(out, "hello") {
		t.Fatalf("fallback lost verbatim content:\n%s", out)
	}
}
