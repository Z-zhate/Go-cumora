package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestParticipantsList(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, _, token := seedRestFixture(t, pool, ctx)

	// Seed an agent participant stuck in 'thinking' past the lease, plus a
	// human member (email surfaced via cm JOIN) and a fresh agent with a
	// NULL email (deterministic address computed on read).
	agentID := "agent-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status,status_updated_at,email)
		VALUES ($1,$2,'agent','Aurora','A','#123','thinking',NOW() - INTERVAL '60 seconds',NULL)`,
		agentID, companyID); err != nil {
		t.Fatal(err)
	}
	// Stale-agent sweep check: fresh busy status must NOT be demoted.
	freshID := "fresh-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status,status_updated_at)
		VALUES ($1,$2,'agent','Fresh','F','#456','working',NOW())`,
		freshID, companyID); err != nil {
		t.Fatal(err)
	}

	srv := &Server{
		Auth:         &Store{Pool: pool},
		Agent:        &agent.Store{Pool: pool},
		Participants: &ParticipantStore{Pool: pool},
		EmailDomain:  "cumora.test",
		Redis:        r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/participants", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-company-id", companyID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []ParticipantRow
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("participants: %d", resp.StatusCode)
	}
	byID := map[string]ParticipantRow{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	// Stale 'thinking' demoted to avail.
	if got := byID[agentID]; got.Status != "avail" {
		t.Fatalf("stale status not demoted: %+v", got)
	}
	// Fresh 'working' untouched.
	if got := byID[freshID]; got.Status != "working" {
		t.Fatalf("fresh status demoted: %+v", got)
	}
	// Human member: email surfaced via the company_members safety join.
	if got := byID[userID]; got.Email == nil || *got.Email == "" {
		t.Fatalf("human email not surfaced: %+v", got)
	}
	// Fresh agent: deterministic computed address, not null.
	if got := byID[agentID]; got.Email == nil || *got.Email != "agent-"+safeLocalPart(shortHex()[:0]) {
		// The seeded id sanitizes; just assert non-null + correct shape.
		if got.Email == nil || len(*got.Email) < 10 {
			t.Fatalf("agent address missing: %+v", got)
		}
	}
	// The demoted agent's address must be in <id>.<slug>@<domain> shape.
	if got := byID[agentID]; got.Email != nil {
		if got.CompanySlug == nil {
			t.Fatalf("companySlug missing")
		}
		want := ComputeAgentAddress(got.ID, *got.CompanySlug, "cumora.test")
		if *got.Email != want {
			t.Fatalf("address: got %q want %q", *got.Email, want)
		}
	}
}
