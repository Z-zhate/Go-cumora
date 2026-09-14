package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// TestInProcRuntimeClientLifecycle exercises every AgentRuntimeClient
// method against the in-process adapter (real PG + Redis).
func TestInProcRuntimeClientLifecycle(t *testing.T) {
	pool, r, ctx := testStack(t)
	defer pool.Close()
	store := newStoreAdapter(t, pool, r)

	agentID, companyID := seedAgentCompany(t, pool, ctx)
	c := NewInProcRuntimeClient(store, r)
	c.Now = func() time.Time { return time.Unix(1_700_000_000, 0) }

	// Persona + identity.
	p, err := c.LoadPersona(ctx, agentID)
	if err != nil || p == nil || p.Name == "" {
		t.Fatalf("LoadPersona: %v %+v", err, p)
	}
	if _, err := c.BuildSystemPrompt(ctx, agentID); err != nil {
		t.Fatalf("BuildSystemPrompt: %v", err)
	}

	// Conversation + company id resolution.
	convoID := seedConvo(t, pool, ctx, agentID, companyID)
	if id, err := c.GetConversationCompanyID(ctx, convoID); err != nil || id != companyID {
		t.Fatalf("GetConversationCompanyID: %v %q", err, id)
	}

	// Status / typing / thinking / worklog / busy heartbeat.
	if err := c.SetStatus(ctx, agentID, StatusWorking); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	if err := c.HeartbeatStatus(ctx, agentID, StatusThinking); err != nil {
		t.Fatalf("HeartbeatStatus: %v", err)
	}
	if err := c.PublishTyping(ctx, convoID, agentID, false, companyID); err != nil {
		t.Fatalf("PublishTyping: %v", err)
	}
	if err := c.MarkThinking(ctx, agentID, []string{convoID}, 30); err != nil {
		t.Fatalf("MarkThinking: %v", err)
	}
	claims, err := c.PeekThinking(ctx, convoID)
	if err != nil || len(claims) != 1 || claims[0].AgentID != agentID {
		t.Fatalf("PeekThinking: %v %+v", err, claims)
	}
	if err := c.UnmarkThinking(ctx, agentID, []string{convoID}); err != nil {
		t.Fatalf("UnmarkThinking: %v", err)
	}

	// ClaimWork: first wins, second loses with existing holder.
	res, err := c.ClaimWork(ctx, ClaimWorkArgs{
		ScopeKey: "tenant:" + companyID, AgentID: agentID,
		TaskType: WorkWebSearch, Subject: "weather", TTLSec: 60,
	})
	if err != nil || !res.Accepted {
		t.Fatalf("ClaimWork first: %v %+v", err, res)
	}
	other := agentID + "-other"
	res2, err := c.ClaimWork(ctx, ClaimWorkArgs{
		ScopeKey: "tenant:" + companyID, AgentID: other,
		TaskType: WorkWebSearch, Subject: "weather", TTLSec: 60,
	})
	if err != nil || res2.Accepted || res2.Existing == nil || res2.Existing.AgentID != agentID {
		t.Fatalf("ClaimWork second: %v %+v", err, res2)
	}
	if err := c.ReleaseWork(ctx, ReleaseWorkArgs{
		ScopeKey: "tenant:" + companyID, AgentID: agentID,
		TaskType: WorkWebSearch, Subject: "weather",
	}); err != nil {
		t.Fatalf("ReleaseWork: %v", err)
	}
	entries, err := c.PeekWorklog(ctx, "tenant:"+companyID)
	if err != nil {
		t.Fatalf("PeekWorklog: %v", err)
	}
	for _, e := range entries {
		if e.AgentID == agentID {
			t.Fatalf("worklog still holds: %+v", e)
		}
	}

	if err := c.RecordBusyHeartbeat(ctx, agentID, 5); err != nil {
		t.Fatalf("RecordBusyHeartbeat: %v", err)
	}
	if v, _ := r.Get(ctx, "cgpool:busy:"+agentID); v == "" {
		t.Fatal("busy key not written")
	}

	// Observability: run + event + finish + notice.
	runID, err := c.CreateRun(ctx, CreateRunArgs{AgentID: agentID, CompanyID: companyID, InboxCount: 1})
	if err != nil || runID == "" {
		t.Fatalf("CreateRun: %v %q", err, runID)
	}
	if err := c.RecordEvent(ctx, RecordEventArgs{
		RunID: runID, AgentID: agentID, CompanyID: companyID,
		Kind: "wake", Level: "info", Title: "hello",
	}); err != nil {
		t.Fatalf("RecordEvent: %v", err)
	}
	if err := c.FinishRun(ctx, FinishRunArgs{
		RunID: runID, Status: "completed", Summary: "all good",
		ToolCallCount: 0, TokenCount: 0, Model: "mock-gpt",
	}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	posted, err := c.PostSystemNotice(ctx, PostSystemNoticeArgs{
		ConversationID: convoID, CompanyID: companyID, AgentID: agentID,
		NoticeKind: "test", Text: "notice body",
		DedupeKey: "rtclient-" + uniqueSuffix(), DedupeTTLSec: 60,
	})
	if err != nil || !posted {
		t.Fatalf("PostSystemNotice: %v %v", err, posted)
	}

	// HumanRecentlyActive returns the in-proc conservative answer.
	if ok, err := c.HumanRecentlyActive(ctx, companyID, 10); err != nil || !ok {
		t.Fatalf("HumanRecentlyActive: %v %v", err, ok)
	}

	// Memory / context / climate / skills / faces: return slices (may
	// be empty for the seeded fixture; we just need the calls to wire
	// through without error).
	if _, err := c.LoadInbox(ctx, agentID); err != nil {
		t.Fatalf("LoadInbox: %v", err)
	}
	if _, err := c.LoadMemory(ctx, agentID, "", MemoryLimits{}); err != nil {
		t.Fatalf("LoadMemory: %v", err)
	}
	if _, err := c.LoadContext(ctx, agentID, []string{convoID}); err != nil {
		t.Fatalf("LoadContext: %v", err)
	}
	if _, err := c.LoadClimate(ctx, agentID); err != nil {
		t.Fatalf("LoadClimate: %v", err)
	}
	if _, err := c.LoadSkillsIndex(ctx, agentID); err != nil {
		t.Fatalf("LoadSkillsIndex: %v", err)
	}
	if _, err := c.LoadFaces(ctx, []string{agentID}); err != nil {
		t.Fatalf("LoadFaces: %v", err)
	}
}

// tests (the same posture as fullsurface_test.go / server_test.go).
func testStack(t *testing.T) (*pgxpool.Pool, *infra.Redis, context.Context) {
	t.Helper()
	return testPool(t), testRedis(t), context.Background()
}

// --- helpers ---------------------------------------------------------------

func newStoreAdapter(t *testing.T, pool *pgxpool.Pool, r *infra.Redis) Store {
	t.Helper()
	a := &agent.Store{Pool: pool}
	return NewStoreAdapter(a, r, nil)
}

func seedAgentCompany(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (string, string) {
	t.Helper()
	companyID := "c-rtclient-" + uniqueSuffix()
	agentID := "agent-rtclient-" + uniqueSuffix()
	if _, err := pool.Exec(ctx,
		`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		companyID, "RTC", companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','Agent','A','#f00','avail') ON CONFLICT DO NOTHING`,
		agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM llm_calls WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM agent_runs WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return agentID, companyID
}

func seedConvo(t *testing.T, pool *pgxpool.Pool, ctx context.Context, agentID, companyID string) string {
	t.Helper()
	convoID := "conv-rtclient-" + uniqueSuffix()
	if _, err := pool.Exec(ctx, `
		INSERT INTO conversations (id, company_id, kind, title, members)
		VALUES ($1, $2, 'direct', 'rt', $3::jsonb)`,
		convoID, companyID, []string{agentID}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO conversation_counters (conversation_id, next_sequence)
		VALUES ($1, 2)`, convoID); err != nil {
		t.Fatal(err)
	}
	return convoID
}

func uniqueSuffix() string {
	return strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
}
