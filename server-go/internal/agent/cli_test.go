package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Full three-gate reply tests against real PG + Redis (poc-test-*
// namespaces, cleaned up).

func testStack(t *testing.T) (*Store, RedisAccess, context.Context) {
	t.Helper()
	ctx := context.Background()

	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	t.Cleanup(pool.Close)

	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://:redis6379@192.168.10.241:6379/0"
	}
	if !strings.HasPrefix(redisURL, "redis://") && !strings.HasPrefix(redisURL, "rediss://") {
		t.Fatalf("refusing non-redis URL shape: %q", redisURL)
	}
	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatalf("redis url: %v", err)
	}
	r := infra.New(ropts)
	t.Cleanup(func() { r.Close() })

	return &Store{Pool: pool}, r, ctx
}

// seedReplyFixture: 3-member convo, human posted seq 1 ("hello"), counter
// at 2. Agent id + convo id returned for scoping Redis keys.
func seedReplyFixture(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (agentID, humanID, convoID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID := "c-" + ns
	agentID = "agent-" + ns
	humanID = "human-" + ns
	convoID = "convo-" + ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','A','P','#f00','avail'),($3,$2,'human','H','Q','#00f','avail'),($4,$2,'human','T','R','#0f0','avail')
		  ON CONFLICT DO NOTHING`, []any{agentID, companyID, humanID, "third-" + ns}},
		{`INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s","%s"]`, humanID, agentID, "third-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, []any{convoID}},
		{`INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id) VALUES
		  ($1,$2,$3,'text','hello',1,$4)`, []any{"m-" + ns, convoID, humanID, companyID}},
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
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
	})
	return agentID, humanID, convoID
}

// TestReplyHappyPath: fresh reply posts with the next sequence.
func TestReplyHappyPath(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedReplyFixture(t, s.Pool, ctx)

	res, err := Reply(ctx, s, r, agentID, convoID, "my take on this", ReplyFlags{})
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if res.HeldReason != "" || res.Seq != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Seen cursor advanced to my own post.
	if got := r.GetSeen(ctx, agentID, convoID); got != 2 {
		t.Fatalf("seen = %d, want 2", got)
	}
}

// TestReplyGate1SeenCursor: peer posted after my baseline → HELD; a
// considered re-run with --send-anyway (armed by the hold token) passes.
func TestReplyGate1SeenCursor(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, humanID, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Baseline: agent has seen seq 1.
	r.RecordSeen(ctx, agentID, convoID, 1)
	// Peer posts seq 2 while agent composes.
	if _, err := s.SendMessage(ctx, convoID, humanID, "wait, I have more"); err != nil {
		t.Fatalf("peer send: %v", err)
	}

	// Preemptive --send-anyway on a FIRST attempt (no token) is ignored.
	res, err := Reply(ctx, s, r, agentID, convoID, "my reply", ReplyFlags{SendAnyway: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.HeldReason == "" {
		t.Fatal("preemptive --send-anyway must not bypass gate 1 (no token)")
	}
	if res.HeldUpToSeq != 2 {
		t.Fatalf("HELD envelope should show seq 2: %+v", res)
	}

	// The HELD envelope itself advanced the seen cursor (shown ⇒ seen):
	// a plain re-run passes without any flag once the room hasn't moved.
	res, err = Reply(ctx, s, r, agentID, convoID, "my reply", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq == 0 {
		t.Fatalf("plain re-run after HELD should post (seen advanced): %+v", res)
	}
	if res.Seq != 3 {
		t.Fatalf("seq = %d, want 3 (peer 2 + this 3)", res.Seq)
	}
}

// TestReplyGate2Verbatim: exact duplicate of the immediately-prior peer
// post is HELD (--send-anyway/--continue do NOT bypass gates ②③).
func TestReplyGate2Verbatim(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, humanID, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Peer posts "42" (seq 2).
	if _, err := s.SendMessage(ctx, convoID, humanID, "42"); err != nil {
		t.Fatal(err)
	}
	// Agent tries the same verbatim → gate ② HELD (peer seq 2).
	res, err := Reply(ctx, s, r, agentID, convoID, "42", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.HeldReason == "" || !strings.Contains(res.HeldReason, "verbatim") {
		t.Fatalf("gate 2 should HELD verbatim: %+v", res)
	}
	// --continue does NOT bypass gate ② (preflight exemption, but the
	// verbatim check in cli.ts runs in the same preflight block — parity:
	// --continue exempts the freshness preflight but not the verbatim
	// gate; the authoritative in-tx gate ③ catches it regardless).
	res, err = Reply(ctx, s, r, agentID, convoID, "42", ReplyFlags{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq != 0 {
		t.Fatalf("--continue must not bypass verbatim dedup: %+v", res)
	}
	// And no message was inserted: counter untouched.
	var next int64
	_ = s.Pool.QueryRow(ctx,
		`SELECT next_sequence FROM conversation_counters WHERE conversation_id=$1`, convoID).Scan(&next)
	if next != 3 {
		t.Fatalf("counter = %d, want 3 (rollbacks must not burn seqs)", next)
	}
}

// TestReplyDMExemption: 2-member conversations skip gates ① ② (parallel
// typing is normal) — verbatim repeats are legal in DMs.
func TestReplyDMExemption(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Convert the fixture to a 2-member DM: drop the third member.
	members := fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+strings.TrimPrefix(convoID, "convo-"))
	_, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET members = $2::jsonb WHERE id = $1`,
		convoID, members)
	if err != nil {
		t.Fatal(err)
	}

	// Gate ② skipped in DMs: verbatim dup of the peer's post is allowed.
	res, err := Reply(ctx, s, r, agentID, convoID, "hello", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq != 2 {
		t.Fatalf("DM verbatim reply should post (seq 2): %+v", res)
	}
}

// TestReplyMonologueGate: in 3+ member conversations an agent cannot
// post twice in a row within 10 minutes; --continue is exempt; the
// 10-minute escape valve lets a stale own-post be followed up.
func TestReplyMonologueGate(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedReplyFixture(t, s.Pool, ctx)

	// First post is fine.
	res, err := Reply(ctx, s, r, agentID, convoID, "first message", ReplyFlags{})
	if err != nil || res.Seq != 2 {
		t.Fatalf("first post: %+v err=%v", res, err)
	}

	// Immediate second post → blocked with exit code 1.
	res, err = Reply(ctx, s, r, agentID, convoID, "second message", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 1 || !strings.Contains(res.HeldReason, "already posted") {
		t.Fatalf("monologue gate should block with exit 1: %+v", res)
	}

	// --continue bypasses.
	res, err = Reply(ctx, s, r, agentID, convoID, "urgent follow-up", ReplyFlags{Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq == 0 {
		t.Fatalf("--continue should bypass monologue: %+v", res)
	}

	// 10-minute escape valve: backdate the last message and retry.
	_, err = s.Pool.Exec(ctx,
		`UPDATE messages SET created_at = NOW() - INTERVAL '11 minutes'
		  WHERE conversation_id = $1 AND sequence = (SELECT MAX(sequence) FROM messages WHERE conversation_id = $1)`,
		convoID)
	if err != nil {
		t.Fatal(err)
	}
	res, err = Reply(ctx, s, r, agentID, convoID, "nudge after quiet", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq == 0 {
		t.Fatalf("10-minute escape valve should allow follow-up: %+v", res)
	}
}

// TestReplyMonologueDMExempt: 2-member conversations allow follow-ups.
func TestReplyMonologueDMExempt(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Convert to a 2-member DM.
	members := fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+strings.TrimPrefix(convoID, "convo-"))
	if _, err := s.Pool.Exec(ctx,
		`UPDATE conversations SET members = $2::jsonb WHERE id = $1`, convoID, members); err != nil {
		t.Fatal(err)
	}

	res, err := Reply(ctx, s, r, agentID, convoID, "first", ReplyFlags{})
	if err != nil || res.Seq != 2 {
		t.Fatalf("first DM post: %+v err=%v", res, err)
	}
	// Immediate follow-up is fine in a DM.
	res, err = Reply(ctx, s, r, agentID, convoID, "oh also one more thing", ReplyFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq == 0 {
		t.Fatalf("DM follow-up should be allowed: %+v", res)
	}
}

func TestReplyQuoteSameConvo(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Get the seeded message id (seq 1 from the human).
	var humanMsg string
	if err := s.Pool.QueryRow(ctx,
		`SELECT id FROM messages WHERE conversation_id=$1 ORDER BY sequence ASC LIMIT 1`, convoID).Scan(&humanMsg); err != nil {
		t.Fatal(err)
	}

	res, err := Reply(ctx, s, r, agentID, convoID, "repping the hello", ReplyFlags{QuoteMessageID: humanMsg})
	if err != nil {
		t.Fatalf("quote reply: %v", err)
	}
	if res.Seq != 2 {
		t.Fatalf("seq: %d", res.Seq)
	}

	// Confirm the quote target was persisted.
	var quoted string
	if err := s.Pool.QueryRow(ctx,
		`SELECT quoted_message_id FROM messages WHERE conversation_id=$1 AND sequence=2`, convoID).Scan(&quoted); err != nil {
		t.Fatal(err)
	}
	if quoted != humanMsg {
		t.Fatalf("quoted_message_id: got %q want %q", quoted, humanMsg)
	}
}

func TestReplyQuoteCrossConvoRejected(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, _, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Seed a second conversation + message in it; try to quote that from
	// the first convo. Server must reject (cross-conversation quote
	// would leak content).
	otherConvo := "convo-other-" + convoID[6:]
	// The other conversation lives in a different company. Its member needs a
	// participants row THERE first (the members projection trigger FKs
	// participants(id, company_id)) — and it must be a DISTINCT id: the
	// participants_agent_id_unique index is global on id for kind='agent', so
	// reusing this test's agentID would collide with the row in the main
	// company and be skipped.
	otherCompany := "c-poc-test-other-" + convoID[6:]
	otherMember := "agent-other-" + convoID[6:]
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO companies (id,name,slug) VALUES ($1,'Other',$1) ON CONFLICT DO NOTHING`, otherCompany); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','Other','O','#0af','resting')`, otherMember, otherCompany); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, otherCompany)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, otherCompany)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, otherCompany)
	})
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'direct','other',$2::jsonb,$3)`,
		otherConvo, []string{otherMember}, otherCompany); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO conversation_counters (conversation_id,next_sequence) VALUES ($1,2)`, otherConvo); err != nil {
		t.Fatal(err)
	}
	otherMsg := "m-other-" + convoID[6:]
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		VALUES ($1,$2,$3,'text','private',1,$4)`,
		otherMsg, otherConvo, otherMember, otherCompany); err != nil {
		t.Fatal(err)
	}

	res, err := Reply(ctx, s, r, agentID, convoID, "leaky quote", ReplyFlags{QuoteMessageID: otherMsg})
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if res.ExitCode == 0 {
		t.Fatalf("cross-conversation quote must fail: %+v", res)
	}
	if !strings.Contains(res.HeldReason, "quote") && !strings.Contains(res.HeldReason, "conversation") {
		t.Fatalf("unexpected hold reason: %q", res.HeldReason)
	}
}

// TestReplySendAnywayVoidAfterNewerPeer: a HELD token armed for
// heldUpToSeq is VOID once the room moves past it — --send-anyway must
// NOT skip the gates (cli.ts:1666 counting-game guard).
func TestReplySendAnywayVoidAfterNewerPeer(t *testing.T) {
	s, r, ctx := testStack(t)
	agentID, humanID, convoID := seedReplyFixture(t, s.Pool, ctx)

	// Arm a hold at peer seq 1 (the seeded hello) plus a matching seen
	// cursor so gate ① has a baseline to compare against.
	r.RecordHold(ctx, agentID, "reply:"+convoID, 1)
	r.RecordSeen(ctx, agentID, convoID, 1)

	// Room moves past it: human posts seq 2.
	if _, err := s.SendMessage(ctx, convoID, humanID, "newer peer message"); err != nil {
		t.Fatal(err)
	}

	// Preemptive --send-anyway: the stale token must be void → gates
	// still apply. Gate ① fires (agent has not been shown seq 2), so
	// the reply is HELD, not posted.
	res, err := Reply(ctx, s, r, agentID, convoID, "stale reply", ReplyFlags{SendAnyway: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 2 || res.Seq != 0 {
		t.Fatalf("void token must still HOLD: %+v", res)
	}
	if !strings.Contains(res.HeldReason, "not been shown") {
		t.Fatalf("expected gate-① hold reason, got %q", res.HeldReason)
	}
	// The voided run re-arms a fresh hold at the newer max seq.
	if seq := r.GetSeen(ctx, agentID, convoID); seq != 2 {
		t.Fatalf("seen cursor after hold = %d, want 2", seq)
	}
}
