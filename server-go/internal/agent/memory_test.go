package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// seedMemoryFixture: agent + company for memory tests.
func seedMemoryFixture(t *testing.T, s *Store, ctx context.Context) (agentID, companyID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	agentID = "agent-" + ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Agent One','A','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM agent_workspace WHERE agent_id=$1`, agentID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM agent_log WHERE agent_id=$1`, agentID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return agentID, companyID
}

func TestMemoryNoteListPin(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)

	// Note write.
	id1, err := s.MemoryNote(ctx, nil, agentID, companyID, "prefers async updates", "prefers async", "preference", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id1, "mem-") {
		t.Fatalf("id shape: %q", id1)
	}
	// Second note, different kind.
	id2, err := s.MemoryNote(ctx, nil, agentID, companyID, "decided on go for the backend", "", "decision", "")
	if err != nil {
		t.Fatal(err)
	}
	// agent_log rows landed.
	var logs int
	if err := s.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM agent_log WHERE agent_id=$1 AND kind='note'`, agentID).Scan(&logs); err != nil {
		t.Fatal(err)
	}
	if logs != 2 {
		t.Fatalf("agent_log rows = %d, want 2", logs)
	}

	// List all: 2 rows.
	rows, err := s.MemoryList(ctx, agentID, "", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("list = %d rows, want 2", len(rows))
	}

	// Filter by about.
	rows, err = s.MemoryList(ctx, agentID, "prefers async", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Kind != "preference" {
		t.Fatalf("about filter: %+v", rows)
	}

	// Filter by kind.
	rows, err = s.MemoryList(ctx, agentID, "", "decision", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != id2 {
		t.Fatalf("kind filter: %+v", rows)
	}

	// Pin toggles true then false; pinned sorts first.
	pinned, err := s.MemoryPin(ctx, agentID, id2)
	if err != nil || !pinned {
		t.Fatalf("pin: %v %v", pinned, err)
	}
	rows, err = s.MemoryList(ctx, agentID, "", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].ID != id2 || !rows[0].Pinned {
		t.Fatalf("pinned first: %+v", rows)
	}
	pinned, err = s.MemoryPin(ctx, agentID, id2)
	if err != nil || pinned {
		t.Fatalf("unpin: %v %v", pinned, err)
	}

	// Render text + JSON.
	out, err := Memory(ctx, s, agentID, "", "", 20, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "2 memory record(s) for "+agentID) || !strings.Contains(out, "preference") {
		t.Fatalf("text render: %q", out)
	}
	out, err = Memory(ctx, s, agentID, "", "", 20, true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed []MemoryRow
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 2 {
		t.Fatalf("json: %v %v", err, parsed)
	}
}
