package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Integration test for the phase-1 minimal closed loop, against the
// real project PG + Redis (matching the Node suite's integration
// posture). URL shapes are validated before any write; test data lives
// under a unique poc-test-* company id and is deleted afterwards.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// fixtureModel is a deterministic fake model.
type fixtureModel struct{ reply string }

func (m fixtureModel) Generate(_ context.Context, _ string) (string, error) {
	return m.reply, nil
}
func (m fixtureModel) Name() string { return "poc-fake-model" }

// seedCompany creates an isolated company + 3-member conversation with
// one human message, returning cleanup.
func seedCompany(t *testing.T, pool *pgxpool.Pool) (companyID, convoID, agentID, humanID string) {
	t.Helper()
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	var thirdID string
	companyID = "c-" + ns
	agentID = "agent-" + ns
	humanID = "human-" + ns
	thirdID = "third-" + ns
	convoID = "convo-" + ns

	stmt := []string{
		`INSERT INTO companies (id, name, slug) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		// Participants BEFORE the conversation: the AFTER INSERT trigger on
		// conversations projects `members` into conversation_members, whose
		// participant FK fails if any listed member has no participants row.
		`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status) VALUES
		 ($1,$2,'agent','Poc Agent','P','#f00','avail'),
		 ($3,$2,'human','Poc Human','H','#00f','avail'),
		 ($4,$2,'agent','Poc Third','T','#0f0','resting')
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO conversations (id, kind, title, subtitle, members, company_id) VALUES
		 ($1,'group','poc','', $2::jsonb, $3)`,
		`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`,
		`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id) VALUES
		 ($1, $2, $3, 'text', 'hello everyone', 1, $4)`,
	}
	args := [][]any{
		{companyID, "Poc Company", companyID},
		{agentID, companyID, humanID, thirdID},
		// Three REAL members: the verbatim / anti-monologue gates in
		// SendMessage only engage for 3+ member conversations
		// (turn.go `n > 2`, mirroring cli.ts's members.length > 2), and several
		// tests here exist specifically to exercise them. The third used to be
		// a phantom id that was never inserted — which the members projection
		// trigger now rejects outright, so it has a participants row.
		{convoID, fmt.Sprintf(`["%s","%s","%s"]`, humanID, agentID, thirdID), companyID},
		{convoID},
		{"m-" + ns, convoID, humanID, companyID},
	}
	for i, q := range stmt {
		if _, err := pool.Exec(ctx, q, args[i]...); err != nil {
			cleanupCompany(t, pool, companyID)
			t.Fatalf("seed stmt %d: %v", i, err)
		}
	}
	t.Cleanup(func() { cleanupCompany(t, pool, companyID) })
	return companyID, convoID, agentID, humanID
}

func cleanupCompany(t *testing.T, pool *pgxpool.Pool, companyID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Delete in FK-safe order (conversations cascade messages/counters).
	for _, q := range []string{
		`DELETE FROM agent_runs WHERE company_id = $1`,
		`DELETE FROM llm_calls WHERE company_id = $1`,
		`DELETE FROM conversations WHERE company_id = $1`,
		`DELETE FROM participants WHERE company_id = $1`,
		`DELETE FROM companies WHERE id = $1`,
	} {
		if _, err := pool.Exec(ctx, q, companyID); err != nil {
			t.Logf("cleanup %s: %v", companyID, err)
		}
	}
}

func TestMinimalClosedLoop(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	companyID, convoID, agentID, _ := seedCompany(t, pool)

	store := &Store{Pool: pool}
	ledger := &Ledger{Pool: pool}
	model := fixtureModel{reply: "thanks for the update, team"}

	runID, err := store.CreateRun(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	seq, err := Turn(ctx, store, ledger, model, agentID, convoID, companyID, runID)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	if seq != 2 {
		t.Fatalf("expected sequence 2, got %d", seq)
	}

	// Message landed.
	var body string
	if err := pool.QueryRow(ctx,
		`SELECT body FROM messages WHERE conversation_id=$1 AND sequence=$2`, convoID, seq).Scan(&body); err != nil {
		t.Fatalf("read message: %v", err)
	}
	if body != "thanks for the update, team" {
		t.Fatalf("unexpected reply %q", body)
	}

	// Ledger row landed with usage + status.
	var purpose, status string
	var inTok, outTok int
	if err := pool.QueryRow(ctx,
		`SELECT purpose, status, input_tokens, output_tokens FROM llm_calls
		  WHERE company_id=$1 AND agent_id=$2 AND run_id=$3 ORDER BY created_at DESC LIMIT 1`,
		companyID, agentID, runID).Scan(&purpose, &status, &inTok, &outTok); err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if purpose != "agent-turn" || status != "ok" || inTok <= 0 || outTok <= 0 {
		t.Fatalf("unexpected ledger row: purpose=%s status=%s in=%d out=%d", purpose, status, inTok, outTok)
	}

	// Run row exists.
	var runStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_runs WHERE id=$1`, runID).Scan(&runStatus); err != nil {
		t.Fatalf("read run: %v", err)
	}
	if runStatus != "running" {
		t.Fatalf("run status %q", runStatus)
	}
	t.Log("minimal closed loop OK: wake → turn → reply(seq=2) → llm_calls row")
}

// TestVerbatimGate verifies gate ③: an agent replying verbatim to the
// immediately-prior peer post in a 3+ member conversation is HELD.
func TestVerbatimGate(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	_, convoID, agentID, _ := seedCompany(t, pool)

	store := &Store{Pool: pool}

	// Agent posts something distinct first (sequence 2).
	if _, err := store.SendMessage(ctx, convoID, agentID, "my first take"); err != nil {
		t.Fatalf("send: %v", err)
	}
	// Human repeats it verbatim.
	human := "human-" + strings.TrimPrefix(convoID, "convo-")
	seq, err := store.SendMessage(ctx, convoID, human, "my first take")
	if err == nil {
		t.Fatalf("expected verbatim HELD, got seq %d", seq)
	}
	var dup ErrVerbatimDuplicate
	if !errors.As(err, &dup) {
		t.Fatalf("expected ErrVerbatimDuplicate, got %v", err)
	}
	if dup.PeerSeq != 2 {
		t.Fatalf("peer seq %d, want 2", dup.PeerSeq)
	}
	t.Log("verbatim gate OK: duplicate HELD with peer seq")

	// Sequence counter must not have advanced on the rollback: next
	// legit send claims 3, not 4.
	seq, err = store.SendMessage(ctx, convoID, agentID, "different content")
	if err != nil {
		t.Fatalf("send after hold: %v", err)
	}
	if seq != 3 {
		t.Fatalf("post-HOLD sequence = %d, want 3 (rollback must not burn a seq)", seq)
	}
}

func TestCompressPromptStages(t *testing.T) {
	// Build a prompt that's ~12 lines.
	lines := []string{"You are a helpful teammate"}

	for i := range 11 {
		lines = append(lines, fmt.Sprintf("seq=%d speaker: hello", i))
	}
	prompt := strings.Join(lines, "\n")

	// Under cap = no trim.
	out, stage := compressPrompt(prompt, 10000)
	if stage != "none" || out != prompt {
		t.Fatalf("under-cap: stage=%q", stage)
	}

	// Mid stage: prompt is between cap and 1.5*cap.
	out, stage = compressPrompt(prompt, 200)
	if stage != "75%" {
		t.Fatalf("mid stage: got %q", stage)
	}
	if strings.Count(out, "\n") >= strings.Count(prompt, "\n") {
		t.Fatalf("75%% did not shrink: out=%q prompt=%q", out, prompt)
	}
	// Far stage: prompt >= 1.5*cap.
	out, stage = compressPrompt(prompt, 30)
}

func TestClassifyError(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{errors.New("upstream overloaded"), "retry"},
		{errors.New("rate_limit exceeded"), "retry"},
		{errors.New("HTTP 429"), "retry"},
		{errors.New("HTTP 503"), "retry"},
		{errors.New("context deadline exceeded"), "retry"},
		{errors.New("auth failed: 401"), "failover"},
		{errors.New("HTTP 403 forbidden"), "failover"},
		{errors.New("quota exceeded"), "failover"},
		{errors.New("HTTP 402 payment required"), "failover"},
		{errors.New("network connection reset"), "fatal"},
		{errors.New("invalid argument"), "fatal"},
	}
	for _, c := range cases {
		if got := ClassifyError(c.err); got != c.want {
			t.Errorf("ClassifyError(%q) = %q, want %q", c.err, got, c.want)
		}
	}
}

// flakyModel fails N times then succeeds (for retry coverage).
type flakyModel struct {
	failures int
	err      error
	reply    string
	calls    int
}

func (m *flakyModel) Generate(_ context.Context, _ string) (string, error) {
	m.calls++
	if m.calls <= m.failures {
		return "", m.err
	}
	return m.reply, nil
}

func TestTurnRetryThenSucceed(t *testing.T) {
	pool := testPool(t)
	companyID, convoID, agentID, _ := seedCompany(t, pool)
	defer cleanupCompany(t, pool, companyID)

	s := &Store{Pool: pool}
	m := &flakyModel{failures: 2, err: errors.New("upstream overloaded"), reply: "ok"}
	seq, err := TurnWithOptions(context.Background(), s, &Ledger{Pool: pool}, m,
		agentID, convoID, companyID, "run-1", TurnOptions{MaxRetries: 3})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if seq == 0 {
		t.Fatal("seq=0 after successful retry")
	}
	if m.calls != 3 {
		t.Fatalf("expected 3 calls, got %d", m.calls)
	}
}

func TestTurnFailoverSentinel(t *testing.T) {
	pool := testPool(t)
	companyID, convoID, agentID, _ := seedCompany(t, pool)
	defer cleanupCompany(t, pool, companyID)

	s := &Store{Pool: pool}
	m := &flakyModel{failures: 1, err: errors.New("auth 401 invalid key"), reply: "never"}
	_, err := TurnWithOptions(context.Background(), s, &Ledger{Pool: pool}, m,
		agentID, convoID, companyID, "run-1", TurnOptions{MaxRetries: 3})
	if err == nil || !strings.Contains(err.Error(), "failover") {
		t.Fatalf("failover sentinel missing: %v", err)
	}
	if m.calls != 1 {
		t.Fatalf("expected 1 call (no retry on failover), got %d", m.calls)
	}
}

// TestMonologueAuthoritativeRecheck: the anti-monologue gate has an
// authoritative in-transaction re-check (gate ③b). Regression: two
// parallel replies — e.g. an agent issuing the same reply tool call
// twice — both passed the pre-insert check-then-act gate and posted the
// identical body twice (observed in production as duplicate chat rows).
func TestMonologueAuthoritativeRecheck(t *testing.T) {
	pool, _, ctx := testPoolT(t)
	s := &Store{Pool: pool}
	_, convoID, agentID, _ := seedCompany(t, pool)

	// Sequential: second consecutive self-post inside the window → rejected.
	if _, err := s.SendMessageWithQuote(ctx, convoID, agentID, "first take", "", nil, true, false); err != nil {
		t.Fatalf("first send: %v", err)
	}
	_, err := s.SendMessageWithQuote(ctx, convoID, agentID, "second take", "", nil, true, false)
	var mono ErrMonologueDuplicate
	if !errors.As(err, &mono) {
		t.Fatalf("expected ErrMonologueDuplicate, got %v", err)
	}

	// Bypass (the --continue / non-agent paths) still posts.
	if _, err := s.SendMessageWithQuote(ctx, convoID, agentID, "override", "", nil, false, false); err != nil {
		t.Fatalf("bypassed send: %v", err)
	}
}

// TestMonologueParallelRace: N concurrent self-replies collapse to one
// posted message — the counter row lock serializes the in-tx re-check.
func TestMonologueParallelRace(t *testing.T) {
	pool, _, ctx := testPoolT(t)
	s := &Store{Pool: pool}
	_, convoID, agentID, _ := seedCompany(t, pool)

	const n = 6
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := s.SendMessageWithQuote(ctx, convoID, agentID, "racing reply", "", nil, true, false)
			errs <- err
		}()
	}
	ok, dup := 0, 0
	for range n {
		if err := <-errs; err == nil {
			ok++
		} else {
			var mono ErrMonologueDuplicate
			if errors.As(err, &mono) {
				dup++
			} else {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	}
	if ok != 1 || dup != n-1 {
		t.Fatalf("parallel race: %d posted, %d rejected, want 1/%d", ok, dup, n-1)
	}
}

// TestSelfVerbatimDuplicateRejected: gate ③c — identical consecutive
// self-text is rejected even on the --continue path (duplicated agent
// tool calls carry --continue and sailed past the monologue gate;
// observed as the same message posted 5x in one group).
func TestSelfVerbatimDuplicateRejected(t *testing.T) {
	pool, _, ctx := testPoolT(t)
	s := &Store{Pool: pool}
	_, convoID, agentID, _ := seedCompany(t, pool)

	// First post lands (last message is the human seed).
	if _, err := s.SendMessageWithQuote(ctx, convoID, agentID, "same text", "", nil, false, true); err != nil {
		t.Fatalf("first send: %v", err)
	}
	// --continue path (monologue bypassed) still rejects the identical repost.
	_, err := s.SendMessageWithQuote(ctx, convoID, agentID, "same text", "", nil, false, true)
	var self ErrSelfDuplicate
	if !errors.As(err, &self) {
		t.Fatalf("expected ErrSelfDuplicate, got %v", err)
	}
	// Different text on the continue path posts fine.
	if _, err := s.SendMessageWithQuote(ctx, convoID, agentID, "different text", "", nil, false, true); err != nil {
		t.Fatalf("different-text continue send: %v", err)
	}
}

// TestSelfVerbatimParallelRace: racing identical reposts on the
// --continue path collapse to exactly one message.
func TestSelfVerbatimParallelRace(t *testing.T) {
	pool, _, ctx := testPoolT(t)
	s := &Store{Pool: pool}
	_, convoID, agentID, _ := seedCompany(t, pool)

	const n = 6
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := s.SendMessageWithQuote(ctx, convoID, agentID, "racing dup", "", nil, false, true)
			errs <- err
		}()
	}
	ok, dup := 0, 0
	for range n {
		if err := <-errs; err == nil {
			ok++
		} else {
			var self ErrSelfDuplicate
			if errors.As(err, &self) {
				dup++
			} else {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	}
	if ok != 1 || dup != n-1 {
		t.Fatalf("self-verbatim race: %d posted, %d rejected, want 1/%d", ok, dup, n-1)
	}
}
