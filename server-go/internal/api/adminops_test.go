// Admin waitlist tests use the docker PostgreSQL fixture. They exercise
// the observable contract of approve/reject: transaction-created user,
// identity, company, participant, status transition, and idempotent
// second decision rejection.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/jackc/pgx/v5/pgxpool"
)

func adminOpsPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://postgres:postgres@127.0.0.1:5432/cumora?sslmode=disable")
	if err != nil {
		t.Skipf("docker postgres unavailable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestAdminWaitlistApproveAndReject(t *testing.T) {
	pool := adminOpsPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("aw%d", time.Now().UnixNano())
	adminID := "u-" + ns + "-admin"
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id,email,display_name,is_admin,email_verified_at)
		VALUES ($1,$2,'Admin',true,NOW())`, adminID, adminID+"@x.test"); err != nil {
		t.Fatalf("admin seed: %v", err)
	}
	waitID := "wl-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO waitlist (id,provider,provider_id,email,display_name,avatar_url)
		VALUES ($1,'github',$2,$3,'Wait User',NULL)`, waitID, ns, ns+"@x.test"); err != nil {
		t.Fatalf("waitlist seed: %v", err)
	}
	rejectID := waitID + "-reject"
	if _, err := pool.Exec(ctx, `
		INSERT INTO waitlist (id,provider,provider_id,email,display_name,avatar_url)
		VALUES ($1,'google',$2,$3,'Reject User',NULL)`, rejectID, ns+"-r", ns+"-r@x.test"); err != nil {
		t.Fatalf("reject seed: %v", err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, adminID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE email IN ($1,$2)`, ns+"@x.test", ns+"-r@x.test")
		_, _ = pool.Exec(ctx, `DELETE FROM waitlist WHERE id IN ($1,$2)`, waitID, rejectID)
	}()

	s := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	approveReq := httptest.NewRequest(http.MethodPost, "/admin/waitlist/"+waitID+"/approve", nil)
	approveReq = approveReq.WithContext(context.WithValue(approveReq.Context(), userKey, adminID))
	rec := httptest.NewRecorder()
	s.approveAdminWaitlist(rec, approveReq, waitID)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", rec.Code, rec.Body.String())
	}
	var approved struct{ UserID, CompanyID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &approved); err != nil || approved.UserID == "" || approved.CompanyID == "" {
		t.Fatalf("approve response=%s err=%v", rec.Body.String(), err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM waitlist WHERE id=$1`, waitID).Scan(&status); err != nil || status != "approved" {
		t.Fatalf("waitlist status=%q err=%v", status, err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM user_identities WHERE user_id=$1`, approved.UserID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("identity rows=%d err=%v", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM company_members WHERE company_id=$1`, approved.CompanyID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("company members=%d err=%v", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM participants WHERE company_id=$1 AND kind='agent'`, approved.CompanyID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("free-tier starter agents=%d err=%v", n, err)
	}
	// Approved rows cannot be approved twice.
	rec2 := httptest.NewRecorder()
	s.approveAdminWaitlist(rec2, approveReq, waitID)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("second approve status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	rejectBody := bytes.NewBufferString(`{"note":"not yet"}`)
	rejectReq := httptest.NewRequest(http.MethodPost, "/admin/waitlist/"+rejectID+"/reject", rejectBody)
	rejectReq = rejectReq.WithContext(context.WithValue(rejectReq.Context(), userKey, adminID))
	rec3 := httptest.NewRecorder()
	s.rejectAdminWaitlist(rec3, rejectReq, rejectID)
	if rec3.Code != http.StatusOK {
		t.Fatalf("reject status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	if err := pool.QueryRow(ctx, `SELECT status,note FROM waitlist WHERE id=$1`, rejectID).Scan(&status, new(*string)); err != nil || status != "rejected" {
		t.Fatalf("reject row status=%q err=%v", status, err)
	}
}

func TestAdminLlmObservabilityShape(t *testing.T) {
	pool := adminOpsPool(t)
	s := &Server{Auth: &Store{Pool: pool}}
	req := httptest.NewRequest(http.MethodGet, "/admin/observability/llm?sinceDays=1", nil)
	rec := httptest.NewRecorder()
	s.handleAdminLlmObservability(rec, req, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("observability status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"summary", "rollup", "trend", "topAgents", "tenants", "daemonVersions"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("missing %q in %s", key, rec.Body.String())
		}
	}
	summary, ok := body["summary"].(map[string]any)
	if !ok {
		t.Fatalf("summary shape: %s", rec.Body.String())
	}
	for _, key := range []string{"sinceDays", "totalCalls", "totalCostUsd", "failureRate", "cacheHitRate"} {
		if _, ok := summary[key]; !ok {
			t.Fatalf("missing summary.%q in %s", key, rec.Body.String())
		}
	}
}

func TestAdminUserListAndDetailShape(t *testing.T) {
	pool := adminOpsPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("au%d", time.Now().UnixNano())
	userID := "u-" + ns
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,display_name,tier,is_admin) VALUES ($1,$2,'Admin Shape','pro',false)`, userID, ns+"@x.test"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	s := &Server{Auth: &Store{Pool: pool}}
	req := httptest.NewRequest(http.MethodGet, "/admin/users", nil)
	rec := httptest.NewRecorder()
	s.handleAdminUsers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total < 1 {
		t.Fatalf("total=%d", list.Total)
	}
	found := false
	for _, item := range list.Items {
		if item["id"] == userID {
			found = true
			if _, ok := item["suspended"]; !ok {
				t.Fatal("list row missing suspended")
			}
			if _, ok := item["avatarUrl"]; !ok {
				t.Fatal("list row missing avatarUrl")
			}
		}
	}
	if !found {
		t.Fatal("inserted user missing from list")
	}
	req = httptest.NewRequest(http.MethodGet, "/admin/users/"+userID, nil)
	rec = httptest.NewRecorder()
	s.handleAdminUser(rec, req, userID)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if _, ok := detail["companies"]; !ok {
		t.Fatal("detail missing companies")
	}
}
