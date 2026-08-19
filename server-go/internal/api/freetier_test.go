package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// TestFreeTierCompanyLimitBlocksFourth: a free user with 3 companies
// cannot create a 4th (403); a pro user can.
func TestFreeTierCompanyLimitBlocksFourth(t *testing.T) {
	pool, _, ctx := testStack(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	userID := "u-free-" + ns
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,display_name,tier) VALUES ($1,$2,$3,'free') ON CONFLICT DO NOTHING`, userID, userID+"@p.test", "free"); err != nil {
		t.Fatal(err)
	}
	// 3 companies.
	for i := 0; i < 3; i++ {
		cid := fmt.Sprintf("c-free-%d-%s", i, ns)
		if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug,owner_user_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, cid, cid, cid, userID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO company_members (company_id,user_id,role) VALUES ($1,$2,'owner')`, cid, userID); err != nil {
			t.Fatal(err)
		}
	}
	tok := "tok-free-" + ns
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash,user_id,expires_at,last_used_at) VALUES ($1,$2,NOW()+INTERVAL '7 days',NOW())`, HashToken(tok), userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE owner_user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/companies", bytes.NewBufferString(`{"name":"fourth"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("x-company-id", "c-free-0-"+ns)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("free 4th company: %d, want 403", resp.StatusCode)
	}
	t.Log("free-tier company limit OK (403 on 4th)")
}

// TestFreeTierAgentAndHumanLimits: a free workspace cannot exceed 10
// active agents or 5 human members.
func TestFreeTierAgentAndHumanLimits(t *testing.T) {
	pool, _, ctx := testStack(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	ownerID := "u-own-" + ns
	companyID := "c-lim-" + ns
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,display_name,tier) VALUES ($1,$2,$3,'free') ON CONFLICT DO NOTHING`, ownerID, ownerID+"@p.test", "free"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug,owner_user_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, companyID, companyID, companyID, ownerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO company_members (company_id,user_id,role) VALUES ($1,$2,'owner')`, companyID, ownerID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'human','Owner','O','#f00','resting')`, ownerID, companyID); err != nil {
		t.Fatal(err)
	}
	// 10 agents + 4 more humans (5 total incl owner).
	for i := 0; i < 10; i++ {
		if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','A','A','#0af','resting')`, fmt.Sprintf("ag-%d-%s", i, ns), companyID); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		hid := fmt.Sprintf("hum-%d-%s", i, ns)
		if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,display_name) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, hid, hid+"@p.test", "h"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'human','H','H','#0ff','resting')`, hid, companyID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO company_members (company_id,user_id,role) VALUES ($1,$2,'member')`, companyID, hid); err != nil {
			t.Fatal(err)
		}
	}
	tok := "tok-lim-" + ns
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash,user_id,expires_at,last_used_at) VALUES ($1,$2,NOW()+INTERVAL '7 days',NOW())`, HashToken(tok), ownerID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, ownerID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, ownerID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id LIKE 'hum-%`+ns+`'`)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	// 11th agent → 403.
	req, _ := http.NewRequest("POST", ts.URL+"/agents", bytes.NewBufferString(`{"name":"Eleventh"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("x-company-id", companyID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("11th agent: %d, want 403", resp.StatusCode)
	}
	// Human gate is checked on invite accept (not exposed via REST here),
	// so assert the gate helper directly.
	blocked, msg := freeHumanGate(ctx, pool, companyID)
	if !blocked || !strings.Contains(msg, "5") {
		t.Fatalf("human gate: blocked=%v msg=%q", blocked, msg)
	}
	t.Log("free-tier agent/human limits OK")
}

var _ = json.Marshal
