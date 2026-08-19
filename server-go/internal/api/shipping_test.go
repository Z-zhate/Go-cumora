package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestShippingFeatureLifecycle(t *testing.T) {
	pool, _, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)
	builderID := "ship-builder-" + companyID
	if _, err := pool.Exec(ctx, `INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status) VALUES ($1,$2,'agent','Builder','B','#0af','resting')`, builderID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM shipping_features WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE id=$1 AND company_id=$2`, builderID, companyID)
	})
	srv := &Server{Auth: &Store{Pool: pool}, Agent: &agent.Store{Pool: pool}}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	body := `{"title":"Reliable export","problem":"artifact exists","desiredOutcome":"downloadable","contractSummary":"every export has evidence","builderIds":["` + builderID + `"]}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/shipping/features", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var feature map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&feature)
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("create feature: %d %#v", resp.StatusCode, feature)
	}
	featureID, _ := feature["id"].(string)
	if featureID == "" {
		t.Fatalf("missing feature id: %#v", feature)
	}
	if len(feature["verifications"].([]any)) != 3 {
		t.Fatalf("default verification squares: %#v", feature["verifications"])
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
	if status, _ := post("/shipping/features/"+featureID+"/transition", `{"status":"contract"}`); status != 200 {
		t.Fatalf("contract transition: %d", status)
	}
	status, invariant := post("/shipping/features/"+featureID+"/invariants", `{"title":"artifact invariant","kind":"data"}`)
	if status != 201 {
		t.Fatalf("invariant: %d %#v", status, invariant)
	}
	if status, _ := post("/shipping/features/"+featureID+"/transition", `{"status":"building"}`); status != 200 {
		t.Fatalf("building transition: %d", status)
	}
	status, release := post("/shipping/features/"+featureID+"/releases", `{"environment":"development","version":"v1"}`)
	if status != 201 {
		t.Fatalf("release create: %d %#v", status, release)
	}
	releases, _ := release["releases"].([]any)
	if len(releases) != 1 {
		t.Fatalf("release list: %#v", release)
	}
	releaseID, _ := releases[0].(map[string]any)["id"].(string)
	if status, _ := post("/shipping/features/"+featureID+"/releases/"+releaseID+"/action", `{"action":"start"}`); status != 200 {
		t.Fatalf("release start: %d", status)
	}
	if status, _ := post("/shipping/features/"+featureID+"/releases/"+releaseID+"/action", `{"action":"succeed","evidence":[{"note":"smoke"}]}`); status != 200 {
		t.Fatalf("release succeed: %d", status)
	}
	status, regression := post("/shipping/features/"+featureID+"/regressions", `{"title":"Export replay","kind":"manual_replay","expected":"artifact exists"}`)
	if status != 201 {
		t.Fatalf("regression create: %d %#v", status, regression)
	}
	status, friction := post("/shipping/friction", `{"title":"Missing export evidence","featureId":"`+featureID+`","severity":"high"}`)
	if status != 201 {
		t.Fatalf("friction create: %d %#v", status, friction)
	}
	frictionID, _ := friction["id"].(string)
	req, _ = http.NewRequest(http.MethodPatch, ts.URL+"/shipping/friction/"+frictionID, bytes.NewBufferString(`{"incrementOccurrence":true,"status":"triaged"}`))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("friction patch: %d", resp.StatusCode)
	}
	status, overview := func() (int, map[string]any) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/shipping/overview", nil)
		auth(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}()
	if status != 200 || len(overview["features"].([]any)) != 1 {
		t.Fatalf("overview: %d %#v", status, overview)
	}
}
