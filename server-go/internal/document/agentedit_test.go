package document

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testDocPool mirrors the integration posture of the agent/api suites:
// real PG, URL overridable via MIGRATE_DATABASE_URL.
func testDocPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("no pg: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// TestApplyAgentEditPersistsAcrossColdLoad: an agent edit (doc create
// body seeding, doc append, reply --attach doc materialization) must
// land in the update log so a cold load — a fresh Manager, i.e. another
// process or a post-restart server — sees the content. Regression: the
// edit used to mutate only the in-memory Y.Doc and vanished on restart,
// leaving documents the frontend opened as empty.
func TestApplyAgentEditPersistsAcrossColdLoad(t *testing.T) {
	pool := testDocPool(t)
	ctx := context.Background()
	if err := NewManager(pool).EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	ns := fmt.Sprintf("doc-persist-%d", time.Now().UnixNano())
	docID, companyID := "doc-"+ns, "c-"+ns
	if _, err := pool.Exec(ctx,
		`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		companyID, "DocPersist", companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO documents (id, company_id, title, created_by) VALUES ($1,$2,$3,$4)`,
		docID, companyID, "Persist", "agent-"+ns); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM documents WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	hot := NewManager(pool)
	if _, err := hot.ApplyAgentEdit(ctx, docID, "agent-"+ns, []AgentEditOp{
		{Kind: "append", Text: "# 背调报告"},
		{Kind: "append", Text: "cold load must see this line"},
	}); err != nil {
		t.Fatalf("apply agent edit: %v", err)
	}

	// Fresh manager = cold load from snapshot + update log (what the
	// documents WS server / a restarted backend would do).
	cold := NewManager(pool)
	got := cold.ReadText(ctx, docID)
	if !strings.Contains(got, "cold load must see this line") {
		t.Fatalf("agent edit not persisted for cold load, got %q", got)
	}
}
