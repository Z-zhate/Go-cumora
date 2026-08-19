package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// TestShippingProductionReadback walks the full production-release lifecycle:
// contract → building → staging release (succeed) → production release
// (approve→start→succeed sets readback_due_at) → readback_fail promotes a
// critical friction + flips the feature back to building; readback_pass on a
// fresh release records evidence without side effects. Also verifies the
// 409 gates: readback on non-production and on non-succeeded releases.
func TestShippingProductionReadback(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_friction_reports WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_releases WHERE feature_id IN (SELECT id FROM shipping_features WHERE company_id=$1)`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_features WHERE company_id=$1`, companyID)
	})
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	post := func(path, payload string) (int, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		auth(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Seed a builder participant so the building transition's gate passes.
	builderID := "rb-builder-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','Builder','B','#0af','resting')`, builderID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, builderID, companyID)
	})

	// Create a feature with contract fields + a builder so it can transition.
	status, feature := post("/shipping/features", `{"title":"Checkout reliability","problem":"p","desiredOutcome":"d","contractSummary":"c","builderIds":["`+builderID+`"]}`)
	if status != 201 {
		t.Fatalf("create feature: %d %#v", status, feature)
	}
	featureID, _ := feature["id"].(string)
	if status, _ := post("/shipping/features/"+featureID+"/transition", `{"status":"contract"}`); status != 200 {
		t.Fatalf("contract: %d", status)
	}
	if status, _ := post("/shipping/features/"+featureID+"/transition", `{"status":"building"}`); status != 200 {
		t.Fatalf("building: %d", status)
	}

	releaseIDOf := func(body map[string]any, env string) string {
		t.Helper()
		rels, _ := body["releases"].([]any)
		for _, r := range rels {
			m := r.(map[string]any)
			if m["environment"] == env {
				id, _ := m["id"].(string)
				return id
			}
		}
		t.Fatalf("no %s release in %#v", env, body)
		return ""
	}

	// Staging release succeeds first (production approval prerequisite in Node;
	// the Go gate mirrors the release-level rule only, so this also exercises
	// the multi-release detail envelope).
	if status, rel := post("/shipping/features/"+featureID+"/releases", `{"environment":"staging","version":"v1-rc1"}`); status != 201 {
		t.Fatalf("staging create: %d %#v", status, rel)
	} else {
		sid := releaseIDOf(rel, "staging")
		if status, _ := post("/shipping/features/"+featureID+"/releases/"+sid+"/action", `{"action":"start"}`); status != 200 {
			t.Fatalf("staging start: %d", status)
		}
		if status, _ := post("/shipping/features/"+featureID+"/releases/"+sid+"/action", `{"action":"succeed","evidence":[{"note":"staging ok"}]}`); status != 200 {
			t.Fatalf("staging succeed: %d", status)
		}
	}

	// Production release: planned → approved → running → succeeded.
	status, prodBody := post("/shipping/features/"+featureID+"/releases", `{"environment":"production","version":"v1"}`)
	if status != 201 {
		t.Fatalf("production create: %d %#v", status, prodBody)
	}
	prodID := releaseIDOf(prodBody, "production")

	// Readback on a non-succeeded (planned) production release → 409.
	if status, out := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"readback_pass","evidence":[{"note":"x"}]}`); status != 409 {
		t.Fatalf("readback before succeed: %d %#v", status, out)
	}

	if status, _ := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"approve"}`); status != 200 {
		t.Fatalf("approve: %d", status)
	}
	if status, _ := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"start"}`); status != 200 {
		t.Fatalf("start: %d", status)
	}
	if status, _ := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"succeed","evidence":[{"note":"prod smoke"}]}`); status != 200 {
		t.Fatalf("succeed: %d", status)
	}

	// succeed on production set readback_due_at (24h) and feature → watching.
	var dueCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM shipping_releases WHERE id=$1 AND readback_due_at IS NOT NULL AND readback_status='pending'`, prodID).Scan(&dueCount); err != nil || dueCount != 1 {
		t.Fatalf("readback_due_at: %d %v", dueCount, err)
	}
	var featStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM shipping_features WHERE id=$1`, featureID).Scan(&featStatus); err != nil || featStatus != "watching" {
		t.Fatalf("feature after prod succeed: %s %v", featStatus, err)
	}

	// Readback without evidence → 409.
	if status, out := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"readback_pass","evidence":[]}`); status != 409 {
		t.Fatalf("readback no evidence: %d %#v", status, out)
	}

	// readback_fail: friction promoted, feature → building.
	if status, out := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"readback_fail","evidence":[{"note":"error rate 5%"}]}`); status != 200 {
		t.Fatalf("readback_fail: %d %#v", status, out)
	}
	var rbStatus string
	if err := pool.QueryRow(ctx, `SELECT readback_status FROM shipping_releases WHERE id=$1`, prodID).Scan(&rbStatus); err != nil || rbStatus != "failed" {
		t.Fatalf("readback status: %s %v", rbStatus, err)
	}
	var frCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM shipping_friction_reports WHERE company_id=$1 AND source_key=$2 AND severity='critical'`, companyID, "readback:"+prodID).Scan(&frCount); err != nil || frCount != 1 {
		t.Fatalf("friction promoted: %d %v", frCount, err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM shipping_features WHERE id=$1`, featureID).Scan(&featStatus); err != nil || featStatus != "building" {
		t.Fatalf("feature after readback_fail: %s %v", featStatus, err)
	}

	// Second readback_fail on the same release bumps occurrence_count (upsert, no duplicate).
	if status, _ := post("/shipping/features/"+featureID+"/releases/"+prodID+"/action", `{"action":"readback_fail","evidence":[{"note":"still bad"}]}`); status != 200 {
		t.Fatalf("readback_fail 2: %d", status)
	}
	var occ int
	if err := pool.QueryRow(ctx, `SELECT occurrence_count FROM shipping_friction_reports WHERE company_id=$1 AND source_key=$2`, companyID, "readback:"+prodID).Scan(&occ); err != nil || occ != 2 {
		t.Fatalf("occurrence upsert: %d %v", occ, err)
	}

	// Fresh production release for readback_pass (the failed one is terminal in
	// Node semantics — our gate requires status='succeeded', so create+ship a
	// new one and pass its readback).
	if status, rel2 := post("/shipping/features/"+featureID+"/releases", `{"environment":"production","version":"v2"}`); status != 201 {
		t.Fatalf("prod v2 create: %d %#v", status, rel2)
	} else {
		pid := releaseIDOf(rel2, "production")
		if status, _ := post("/shipping/features/"+featureID+"/releases/"+pid+"/action", `{"action":"start"}`); status != 200 {
			// v2 starts from planned (approve skipped) — Go allows planned→start.
			t.Fatalf("v2 start: %d", status)
		}
		if status, _ := post("/shipping/features/"+featureID+"/releases/"+pid+"/action", `{"action":"succeed","evidence":[{"note":"v2 smoke"}]}`); status != 200 {
			t.Fatalf("v2 succeed: %d", status)
		}
		if status, out := post("/shipping/features/"+featureID+"/releases/"+pid+"/action", `{"action":"readback_pass","evidence":[{"note":"metrics healthy"}]}`); status != 200 {
			t.Fatalf("readback_pass: %d %#v", status, out)
		}
		var rb2 string
		if err := pool.QueryRow(ctx, `SELECT readback_status FROM shipping_releases WHERE id=$1`, pid).Scan(&rb2); err != nil || rb2 != "passed" {
			t.Fatalf("v2 readback: %s %v", rb2, err)
		}
	}

	// Readback on a development release → 409 (env gate).
	if status, rel3 := post("/shipping/features/"+featureID+"/releases", `{"environment":"development","version":"v3"}`); status != 201 {
		t.Fatalf("dev create: %d %#v", status, rel3)
	} else {
		did := releaseIDOf(rel3, "development")
		if status, out := post("/shipping/features/"+featureID+"/releases/"+did+"/action", `{"action":"readback_pass","evidence":[{"note":"x"}]}`); status != 409 {
			t.Fatalf("readback on dev: %d %#v", status, out)
		}
	}
}
