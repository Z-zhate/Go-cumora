package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
	iruntime "github.com/cuczhangyi/go-cumora/server-go/internal/runtime"
)

func TestComputersLifecycleAndRuntimeToken(t *testing.T) {
	pool, r, ctx := testStack(t)
	userID, companyID, _, token := seedRestFixture(t, pool, ctx)
	agentID := "agent-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status)
		VALUES ($1, $2, 'agent', 'Atlas', 'helper', 'A', '#0af', 'resting')`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id = $1 AND company_id = $2`, agentID, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM computers WHERE company_id = $1`, companyID)
	})

	srv := &Server{
		Auth:             &Store{Pool: pool},
		Agent:            &agent.Store{Pool: pool},
		Computers:        &computer.Registry{Store: &agent.Store{Pool: pool}, Redis: r},
		Redis:            r,
		RuntimeJWTSecret: "poc-test-secret",
	}
	if err := srv.Computers.EnsureCloudComputer(ctx, companyID); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	deviceAuth := func(req *http.Request, deviceToken string) {
		req.Header.Set("Authorization", "Bearer "+deviceToken)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/computers", nil)
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var listed []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&listed)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(listed) != 1 || listed[0]["id"] != computer.CloudComputerID(companyID) {
		t.Fatalf("initial computers: %d %#v", resp.StatusCode, listed)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/computers", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var issued struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&issued)
	resp.Body.Close()
	if resp.StatusCode != 201 || issued.Code == "" {
		t.Fatalf("issue pair code: %d %#v", resp.StatusCode, issued)
	}

	pairBody := fmt.Sprintf(`{"code":%q,"hostName":"My Mac","engines":["claude","codex"],"version":"1.2.3","supervised":true}`, issued.Code)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/computers/pair", bytes.NewBufferString(pairBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var paired struct {
		ComputerID  string `json:"computerId"`
		CompanyID   string `json:"companyId"`
		DeviceToken string `json:"deviceToken"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&paired)
	resp.Body.Close()
	if resp.StatusCode != 200 || paired.ComputerID == "" || paired.CompanyID != companyID || paired.DeviceToken == "" {
		t.Fatalf("pair: %d %#v", resp.StatusCode, paired)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/agents/"+agentID+"/computer", bytes.NewBufferString(fmt.Sprintf(`{"computerId":%q,"engine":"codex"}`, paired.ComputerID)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var assigned map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&assigned)
	resp.Body.Close()
	if resp.StatusCode != 200 || assigned["engine"] != "codex" {
		t.Fatalf("assign: %d %#v", resp.StatusCode, assigned)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/computers/me/agents", nil)
	deviceAuth(req, paired.DeviceToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var agents []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&agents)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(agents) != 1 || agents[0]["id"] != agentID {
		t.Fatalf("me/agents: %d %#v", resp.StatusCode, agents)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/agents/"+agentID+"/runtime-token", bytes.NewBufferString(`{}`))
	deviceAuth(req, paired.DeviceToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var minted struct {
		Token            string `json:"token"`
		ExpiresInSeconds int    `json:"expiresInSeconds"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&minted)
	resp.Body.Close()
	if resp.StatusCode != 200 || minted.Token == "" || minted.ExpiresInSeconds != 7200 {
		t.Fatalf("runtime token: %d %#v", resp.StatusCode, minted)
	}
	claims, err := iruntime.VerifyAgentToken("poc-test-secret", minted.Token)
	if err != nil || claims.Sub != agentID || claims.CompanyID != companyID {
		t.Fatalf("verify runtime token: claims=%+v err=%v", claims, err)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/computers/heartbeat", bytes.NewBufferString(`{"version":"1.2.4"}`))
	req.Header.Set("Content-Type", "application/json")
	deviceAuth(req, paired.DeviceToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("heartbeat: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/computers/"+paired.ComputerID+"/repair", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var repair struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&repair)
	resp.Body.Close()
	if resp.StatusCode != 200 || repair.Code == "" {
		t.Fatalf("repair code: %d %#v", resp.StatusCode, repair)
	}

	req, _ = http.NewRequest(http.MethodDelete, ts.URL+"/computers/"+paired.ComputerID, nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/computers/me/agents", nil)
	deviceAuth(req, paired.DeviceToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("revoked device must 401, got %d", resp.StatusCode)
	}

	_ = userID
}

func TestAgentAutonomyRoutes(t *testing.T) {
	pool, _, ctx := testStack(t)
	userID, companyID, _, token := seedRestFixture(t, pool, ctx)
	agentID := "agent-autonomy-" + companyID
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status)
		VALUES ($1, $2, 'agent', 'Scout', 'helper', 'S', '#fa0', 'resting')`, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agent_autonomy WHERE user_id = $1 AND agent_id = $2`, userID, agentID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id = $1 AND company_id = $2`, agentID, companyID)
	})

	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/agents/"+agentID+"/autonomy", nil)
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var initial map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&initial)
	resp.Body.Close()
	if resp.StatusCode != 200 || initial["threshold"].(float64) != 0.6 {
		t.Fatalf("initial autonomy: %d %#v", resp.StatusCode, initial)
	}

	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/agents/"+agentID+"/autonomy", bytes.NewBufferString(`{"threshold":0.85}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var updated map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&updated)
	resp.Body.Close()
	if resp.StatusCode != 200 || updated["threshold"].(float64) != 0.85 {
		t.Fatalf("update autonomy: %d %#v", resp.StatusCode, updated)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/agents/autonomy", nil)
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&rows)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(rows) != 1 || rows[0]["agentId"] != agentID {
		t.Fatalf("list autonomy: %d %#v", resp.StatusCode, rows)
	}
}
