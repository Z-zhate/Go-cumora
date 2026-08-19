package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	s, _, ctx := testStack(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID := "c-" + ns
	agentID := "agent-" + ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES
		  ($1,$2,'agent','Zed Agent','Z','#f00','avail'),
		  ($3,$2,'agent','Alpha Agent','A','#0f0','thinking'),
		  ($4,$2,'human','Human','H','#00f','avail')
		  ON CONFLICT DO NOTHING`, []any{agentID, companyID, "agent-2-" + ns, "human-" + ns}},
	}
	for _, s2 := range seeds {
		if _, err := s.Pool.Exec(ctx, s2.q, s2.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = s.Pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})

	// Text: roster sorted by name, humans excluded.
	out, err := Status(ctx, s, agentID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Alpha Agent") || !strings.Contains(out, "Zed Agent") {
		t.Fatalf("roster missing: %q", out)
	}
	if strings.Contains(out, "Human") {
		t.Fatalf("humans must be excluded: %q", out)
	}
	if strings.Index(out, "Alpha Agent") > strings.Index(out, "Zed Agent") {
		t.Fatalf("not sorted by name: %q", out)
	}

	// JSON.
	out, err = Status(ctx, s, agentID, true)
	if err != nil {
		t.Fatal(err)
	}
	var rows []AgentStatus
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("json: %v %+v", err, rows)
	}
	if rows[0].Name != "Alpha Agent" || rows[0].Status != "thinking" {
		t.Fatalf("json rows: %+v", rows)
	}
}
