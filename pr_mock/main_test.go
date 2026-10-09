package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	store, err := LoadStore("新译科技")
	if err != nil {
		t.Fatalf("load store: %v", err)
	}
	users, err := store.Users()
	if err != nil {
		t.Fatalf("load users: %v", err)
	}
	ts := httptest.NewServer(newMux(newServer(store, newSessionStore(time.Hour), users)))
	t.Cleanup(ts.Close)
	return ts
}

// do issues a request with an optional bearer token and returns the status plus
// the decoded envelope (or the flat error object).
func do(t *testing.T, ts *httptest.Server, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var parsed map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("decode %s %s: %v (body=%s)", method, path, err, raw)
		}
	}
	return res.StatusCode, parsed
}

func dataOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	d, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("no data object in %v", body)
	}
	return d
}

func login(t *testing.T, ts *httptest.Server, user, pass string) string {
	t.Helper()
	status, body := do(t, ts, http.MethodPost, "/api/login", "",
		`{"username":"`+user+`","password":"`+pass+`"}`)
	if status != http.StatusOK {
		t.Fatalf("login status = %d, want 200 (%v)", status, body)
	}
	tok, _ := dataOf(t, body)["token"].(string)
	if tok == "" {
		t.Fatalf("no token in %v", body)
	}
	return tok
}

func TestLoginOK(t *testing.T) {
	ts := testServer(t)
	status, body := do(t, ts, http.MethodPost, "/api/login", "",
		`{"username":"zy","password":"prdemo123"}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%v)", status, body)
	}
	data := dataOf(t, body)
	tok, _ := data["token"].(string)
	if !strings.HasPrefix(tok, "sess-") {
		t.Errorf("token = %q, want sess- prefix", tok)
	}
	exp, _ := data["expires_at"].(string)
	if _, err := time.Parse(time.RFC3339, exp); err != nil {
		t.Errorf("expires_at %q not RFC3339: %v", exp, err)
	}
	user, _ := data["user"].(map[string]any)
	if user["username"] != "zy" {
		t.Errorf("user.username = %v, want zy", user["username"])
	}
	if user["role"] != "admin" {
		t.Errorf("user.role = %v, want admin", user["role"])
	}
	if body["mock"] != true || body["disclaimer"] == nil {
		t.Errorf("envelope missing mock/disclaimer: %v", body)
	}
}

func TestLoginBadPassword(t *testing.T) {
	ts := testServer(t)
	for _, tc := range []struct{ user, pass string }{
		{"zy", "wrong"},
		{"zy", ""},
		{"nobody", "prdemo123"},
	} {
		status, body := do(t, ts, http.MethodPost, "/api/login", "",
			`{"username":"`+tc.user+`","password":"`+tc.pass+`"}`)
		if status != http.StatusUnauthorized {
			t.Errorf("login(%q,%q) status = %d, want 401", tc.user, tc.pass, status)
		}
		if body["error"] != "invalid credentials" {
			t.Errorf("login(%q,%q) error = %v", tc.user, tc.pass, body["error"])
		}
	}
}

func TestProtectedRequiresToken(t *testing.T) {
	ts := testServer(t)
	for _, tok := range []string{"", "sess-deadbeef", "prdemo123"} {
		status, body := do(t, ts, http.MethodGet, "/api/opinions", tok, "")
		if status != http.StatusUnauthorized {
			t.Errorf("token %q status = %d, want 401", tok, status)
		}
		if body["error"] != "unauthorized" {
			t.Errorf("token %q error = %v", tok, body["error"])
		}
	}
}

func TestHealthNoAuth(t *testing.T) {
	ts := testServer(t)
	status, body := do(t, ts, http.MethodGet, "/healthz", "", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	data := dataOf(t, body)
	if data["ok"] != true {
		t.Errorf("ok = %v", data["ok"])
	}
	if data["opinions"] != float64(30) {
		t.Errorf("opinions = %v, want 30", data["opinions"])
	}
	if data["keywords"] != float64(6) {
		t.Errorf("keywords = %v, want 6", data["keywords"])
	}
	if data["company"] != "新译科技" {
		t.Errorf("company = %v", data["company"])
	}
}

func TestLogoutInvalidates(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	if status, _ := do(t, ts, http.MethodGet, "/api/opinions", tok, ""); status != http.StatusOK {
		t.Fatalf("pre-logout status = %d, want 200", status)
	}
	if status, body := do(t, ts, http.MethodPost, "/api/logout", tok, ""); status != http.StatusOK {
		t.Fatalf("logout status = %d (%v)", status, body)
	}
	status, body := do(t, ts, http.MethodGet, "/api/opinions", tok, "")
	if status != http.StatusUnauthorized {
		t.Errorf("post-logout status = %d, want 401", status)
	}
	if body["error"] != "unauthorized" {
		t.Errorf("post-logout error = %v", body["error"])
	}
	// logout is idempotent even for an unknown token
	if status, _ := do(t, ts, http.MethodPost, "/api/logout", "sess-nope", ""); status != http.StatusOK {
		t.Errorf("repeat logout status = %d, want 200", status)
	}
}

func TestMeReportsSession(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")
	status, body := do(t, ts, http.MethodGet, "/api/me", tok, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	data := dataOf(t, body)
	if data["username"] != "zy" {
		t.Errorf("username = %v", data["username"])
	}
	if _, err := time.Parse(time.RFC3339, data["expires_at"].(string)); err != nil {
		t.Errorf("expires_at not RFC3339: %v", err)
	}
}

func TestSessionTTLExpires(t *testing.T) {
	store, err := LoadStore("新译科技")
	if err != nil {
		t.Fatalf("load store: %v", err)
	}
	users, _ := store.Users()
	sessions := newSessionStore(-time.Second) // already expired on issue
	ts := httptest.NewServer(newMux(newServer(store, sessions, users)))
	defer ts.Close()

	status, _ := do(t, ts, http.MethodPost, "/api/login", "",
		`{"username":"zy","password":"prdemo123"}`)
	if status != http.StatusOK {
		t.Fatalf("login status = %d", status)
	}
	sessions.mu.Lock()
	var tok string
	for k := range sessions.byTok {
		tok = k
	}
	sessions.mu.Unlock()
	if status, _ := do(t, ts, http.MethodGet, "/api/me", tok, ""); status != http.StatusUnauthorized {
		t.Errorf("expired session status = %d, want 401", status)
	}
	sessions.mu.Lock()
	left := len(sessions.byTok)
	sessions.mu.Unlock()
	if left != 0 {
		t.Errorf("expired session not evicted: %d left", left)
	}
}

func TestOpinionsFilters(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	total := func(path string) int {
		t.Helper()
		status, body := do(t, ts, http.MethodGet, path, tok, "")
		if status != http.StatusOK {
			t.Fatalf("%s status = %d (%v)", path, status, body)
		}
		return int(dataOf(t, body)["total"].(float64))
	}

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/opinions", 30},
		{"/api/opinions?company_related=true&page_size=50", 15},
		{"/api/opinions?company_related=false&page_size=50", 15},
		{"/api/opinions?risk_level=high&company_related=true&page_size=50", 5},
		{"/api/opinions?risk_level=low", 15},
		{"/api/opinions?sentiment=negative", 15},
		{"/api/opinions?sentiment=positive", 6},
		{"/api/opinions?platform=news", 6},
		{"/api/opinions?platform=wechat", 2},
		{"/api/opinions?keywords=" + url.QueryEscape("数据出境"), 6},
		{"/api/opinions?keywords=" + url.QueryEscape("新译科技"), 15},
		{"/api/opinions?keywords=" + url.QueryEscape("客服"), 4},
		{"/api/opinions?keywords=" + url.QueryEscape("合规"), 3},
		{"/api/opinions?keywords=" + url.QueryEscape("翻译质量"), 2},
		// disabled keyword must not match anything
		{"/api/opinions?keywords=" + url.QueryEscape("竞品"), 0},
		// combined: keyword + enum together (数据出境 negative = 5 of 6; 1008-004 is neutral)
		{"/api/opinions?keywords=" + url.QueryEscape("数据出境") + "&sentiment=negative", 5},
		{"/api/opinions?since=2026-10-08", 12},
		{"/api/opinions?until=2026-09-22", 3},
	} {
		if got := total(tc.path); got != tc.want {
			t.Errorf("%s total = %d, want %d", tc.path, got, tc.want)
		}
	}

	// default page_size is 10
	_, body := do(t, ts, http.MethodGet, "/api/opinions", tok, "")
	data := dataOf(t, body)
	if n := len(data["items"].([]any)); n != 10 {
		t.Errorf("default page items = %d, want 10", n)
	}
	if data["total"] != float64(30) {
		t.Errorf("total = %v, want 30 (must not shrink with paging)", data["total"])
	}

	// sort=time → non-increasing published_at, and the whole corpus reachable
	_, body = do(t, ts, http.MethodGet, "/api/opinions?sort=time&page_size=50", tok, "")
	items := dataOf(t, body)["items"].([]any)
	if len(items) != 30 {
		t.Fatalf("sort=time page_size=50 items = %d, want 30", len(items))
	}
	prev, _ := time.Parse(time.RFC3339, items[0].(map[string]any)["published_at"].(string))
	for _, raw := range items[1:] {
		cur, err := time.Parse(time.RFC3339, raw.(map[string]any)["published_at"].(string))
		if err != nil {
			t.Fatalf("published_at not RFC3339: %v", err)
		}
		if cur.After(prev) {
			t.Fatalf("sort=time out of order: %s before %s", cur, prev)
		}
		prev = cur
	}

	// sort=heat is the default: descending heat
	_, body = do(t, ts, http.MethodGet, "/api/opinions?page_size=50", tok, "")
	items = dataOf(t, body)["items"].([]any)
	prevHeat := 1 << 30
	for _, raw := range items {
		h := int(raw.(map[string]any)["heat"].(float64))
		if h > prevHeat {
			t.Fatalf("default sort heat descending violated: %d after %d", h, prevHeat)
		}
		prevHeat = h
	}

	// invalid enum values are 400
	for _, path := range []string{
		"/api/opinions?sentiment=angry",
		"/api/opinions?platform=twitter",
		"/api/opinions?risk_level=critical",
		"/api/opinions?company_related=yes",
		"/api/opinions?sort=random",
		"/api/opinions?since=not-a-date",
	} {
		if status, _ := do(t, ts, http.MethodGet, path, tok, ""); status != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", path, status)
		}
	}
}

func TestOpinionsPagination(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	_, body := do(t, ts, http.MethodGet, "/api/opinions?page_size=50", tok, "")
	data := dataOf(t, body)
	if data["total"] != float64(30) {
		t.Errorf("total = %v, want 30", data["total"])
	}
	if n := len(data["items"].([]any)); n > 50 || n == 0 {
		t.Errorf("items = %d, want 1..50", n)
	}

	// page 2 continues where page 1 stopped, no overlap
	_, b1 := do(t, ts, http.MethodGet, "/api/opinions?page=1&page_size=7", tok, "")
	_, b2 := do(t, ts, http.MethodGet, "/api/opinions?page=2&page_size=7", tok, "")
	seen := map[string]bool{}
	for _, raw := range dataOf(t, b1)["items"].([]any) {
		seen[raw.(map[string]any)["id"].(string)] = true
	}
	for _, raw := range dataOf(t, b2)["items"].([]any) {
		id := raw.(map[string]any)["id"].(string)
		if seen[id] {
			t.Errorf("page 2 repeats %s from page 1", id)
		}
	}

	// past the end → empty items, total unchanged
	_, body = do(t, ts, http.MethodGet, "/api/opinions?page=99&page_size=10", tok, "")
	data = dataOf(t, body)
	if n := len(data["items"].([]any)); n != 0 {
		t.Errorf("page 99 items = %d, want 0", n)
	}
	if data["total"] != float64(30) {
		t.Errorf("page 99 total = %v, want 30", data["total"])
	}

	for _, path := range []string{"/api/opinions?page=0", "/api/opinions?page=-1", "/api/opinions?page=x", "/api/opinions?page_size=0"} {
		status, body := do(t, ts, http.MethodGet, path, tok, "")
		if status != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", path, status)
		}
		if body["error"] == nil {
			t.Errorf("%s missing error body", path)
		}
	}
}

func TestOpinionDetailAndRelated(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	status, body := do(t, ts, http.MethodGet, "/api/opinions/op-20261008-002", tok, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d (%v)", status, body)
	}
	data := dataOf(t, body)
	if data["id"] != "op-20261008-002" {
		t.Fatalf("id = %v", data["id"])
	}
	if data["company_related"] != true {
		t.Errorf("company_related = %v, want true", data["company_related"])
	}
	if got := data["matched_keywords"].([]any); len(got) == 0 {
		t.Errorf("matched_keywords empty, want derived matches")
	}
	if data["content"] == "" || data["summary"] == "" {
		t.Errorf("detail missing content/summary")
	}
	if data["source"].(map[string]any)["platform"] != "weibo" {
		t.Errorf("source.platform = %v", data["source"])
	}
	if data["author"].(map[string]any)["type"] != "koc" {
		t.Errorf("author.type = %v", data["author"])
	}

	base := map[string]bool{}
	for _, tp := range data["topics"].([]any) {
		base[tp.(string)] = true
	}
	related := data["related"].([]any)
	if len(related) == 0 || len(related) > 3 {
		t.Fatalf("related len = %d, want 1..3", len(related))
	}
	for _, raw := range related {
		r := raw.(map[string]any)
		if r["id"] == "op-20261008-002" {
			t.Errorf("related contains self")
		}
		overlap := false
		for _, tp := range r["topics"].([]any) {
			if base[tp.(string)] {
				overlap = true
			}
		}
		if !overlap {
			t.Errorf("related %v shares no topic with the base record", r["id"])
		}
	}

	// unknown id → 404
	if status, _ := do(t, ts, http.MethodGet, "/api/opinions/op-nope", tok, ""); status != http.StatusNotFound {
		t.Errorf("unknown id status = %d, want 404", status)
	}
}

func TestKeywordsCRUD(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	status, body := do(t, ts, http.MethodGet, "/api/keywords", tok, "")
	if status != http.StatusOK {
		t.Fatalf("list status = %d", status)
	}
	if n := int(dataOf(t, body)["total"].(float64)); n != 6 {
		t.Fatalf("initial keywords = %d, want 6", n)
	}

	// create → 201
	status, body = do(t, ts, http.MethodPost, "/api/keywords", tok,
		`{"word":"陆知远测试","level":"medium","platforms":["weibo"],"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (%v)", status, body)
	}
	if dataOf(t, body)["word"] != "陆知远测试" {
		t.Errorf("created word = %v", dataOf(t, body)["word"])
	}

	// overwrite → 200 and the list does not grow
	status, body = do(t, ts, http.MethodPost, "/api/keywords", tok,
		`{"word":"陆知远测试","level":"critical","platforms":["news"],"enabled":true}`)
	if status != http.StatusOK {
		t.Fatalf("overwrite status = %d, want 200 (%v)", status, body)
	}
	if dataOf(t, body)["level"] != "critical" {
		t.Errorf("overwrite level = %v, want critical", dataOf(t, body)["level"])
	}
	_, body = do(t, ts, http.MethodGet, "/api/keywords", tok, "")
	if n := int(dataOf(t, body)["total"].(float64)); n != 7 {
		t.Errorf("after overwrite keywords = %d, want 7 (no duplicate)", n)
	}

	// a newly enabled keyword immediately participates in derivation
	_, body = do(t, ts, http.MethodPost, "/api/keywords", tok,
		`{"word":"隐私","level":"high","platforms":["weibo"],"enabled":true}`)
	if status, _ := do(t, ts, http.MethodGet, "/api/opinions?keywords="+url.QueryEscape("隐私"), tok, ""); status != http.StatusOK {
		t.Fatalf("filter by new keyword failed")
	}
	_, body = do(t, ts, http.MethodGet, "/api/opinions?keywords="+url.QueryEscape("隐私"), tok, "")
	if total := int(dataOf(t, body)["total"].(float64)); total != 3 {
		t.Errorf("keywords=隐私 total = %d, want 3", total)
	}

	// delete → 200, then 404
	if status, _ := do(t, ts, http.MethodDelete, "/api/keywords/"+url.PathEscape("陆知远测试"), tok, ""); status != http.StatusOK {
		t.Errorf("delete status = %d, want 200", status)
	}
	if status, _ := do(t, ts, http.MethodDelete, "/api/keywords/"+url.PathEscape("陆知远测试"), tok, ""); status != http.StatusNotFound {
		t.Errorf("repeat delete status = %d, want 404", status)
	}

	// invalid level / empty word
	for _, tc := range []string{
		`{"word":"x","level":"low"}`,
		`{"word":"","level":"high"}`,
		`{"word":"   ","level":"high"}`,
		`{"word":"x","level":"high","platforms":["twitter"]}`,
	} {
		status, body := do(t, ts, http.MethodPost, "/api/keywords", tok, tc)
		if status != http.StatusBadRequest {
			t.Errorf("POST %s status = %d, want 400 (%v)", tc, status, body)
		}
	}
}

func TestAlerts(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	status, body := do(t, ts, http.MethodGet, "/api/alerts", tok, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	data := dataOf(t, body)
	if total := int(data["total"].(float64)); total != 12 {
		t.Fatalf("alerts total = %d, want 12", total)
	}
	items := data["items"].([]any)
	if len(items) != 12 {
		t.Fatalf("alerts items = %d, want 12", len(items))
	}
	first := items[0].(map[string]any)
	if first["spread"].(map[string]any)["trend"] != "rising" {
		t.Errorf("first alert trend = %v, want rising", first["spread"])
	}
	// every alert is company-related and high/medium
	for _, raw := range items {
		o := raw.(map[string]any)
		if o["company_related"] != true {
			t.Errorf("alert %v not company_related", o["id"])
		}
		if rl := o["risk_level"].(string); rl != "high" && rl != "medium" {
			t.Errorf("alert %v risk_level = %s", o["id"], rl)
		}
	}
	// all rising items come before any non-rising one
	seenNonRising := false
	for _, raw := range items {
		rising := raw.(map[string]any)["spread"].(map[string]any)["trend"] == "rising"
		if !rising {
			seenNonRising = true
		} else if seenNonRising {
			t.Errorf("rising alert after a non-rising one: ordering broken")
			break
		}
	}
}

func TestStats(t *testing.T) {
	ts := testServer(t)
	tok := login(t, ts, "zy", "prdemo123")

	status, body := do(t, ts, http.MethodGet, "/api/stats", tok, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	data := dataOf(t, body)
	if data["total"] != float64(30) {
		t.Errorf("total = %v, want 30", data["total"])
	}
	if data["company_related"] != float64(15) {
		t.Errorf("company_related = %v, want 15", data["company_related"])
	}

	byRisk := data["by_risk"].(map[string]any)
	if byRisk["high"] != float64(5) || byRisk["medium"] != float64(10) || byRisk["low"] != float64(15) {
		t.Errorf("by_risk = %v", byRisk)
	}
	bySent := data["by_sentiment"].(map[string]any)
	if bySent["negative"] != float64(15) || bySent["neutral"] != float64(9) || bySent["positive"] != float64(6) {
		t.Errorf("by_sentiment = %v", bySent)
	}
	byPlat := data["by_platform"].(map[string]any)
	if len(byPlat) != len(allPlatforms) {
		t.Errorf("by_platform has %d keys, want all %d", len(byPlat), len(allPlatforms))
	}
	for _, p := range allPlatforms {
		if _, ok := byPlat[p]; !ok {
			t.Errorf("by_platform missing %s", p)
		}
	}
	if byPlat["weibo"] != float64(7) || byPlat["news"] != float64(6) || byPlat["wechat"] != float64(2) {
		t.Errorf("by_platform counts = %v", byPlat)
	}

	// by_day: shape only (counts follow the fixture dates)
	byDay := data["by_day"].([]any)
	if len(byDay) == 0 {
		t.Fatalf("by_day empty")
	}
	for _, raw := range byDay {
		d := raw.(map[string]any)
		if _, ok := d["date"]; !ok {
			t.Errorf("by_day entry missing date: %v", d)
		}
		if _, ok := d["count"]; !ok {
			t.Errorf("by_day entry missing count: %v", d)
		}
		if _, ok := d["negative"]; !ok {
			t.Errorf("by_day entry missing negative: %v", d)
		}
	}

	// top_keywords: shape + the plan's contract ordering (freq desc, max 5)
	top := data["top_keywords"].([]any)
	if len(top) != 5 {
		t.Fatalf("top_keywords len = %d, want 5", len(top))
	}
	prev := 1 << 30
	for _, raw := range top {
		w := raw.(map[string]any)
		c := int(w["count"].(float64))
		if c > prev {
			t.Errorf("top_keywords not sorted desc: %v", top)
		}
		prev = c
	}

	win := data["window"].(map[string]any)
	if _, err := time.Parse(time.RFC3339, win["since"].(string)); err != nil {
		t.Errorf("window.since not RFC3339: %v", win["since"])
	}
	if _, err := time.Parse(time.RFC3339, win["until"].(string)); err != nil {
		t.Errorf("window.until not RFC3339: %v", win["until"])
	}
}

// TestFixtureIntegrity locks the derivation contract: matched_keywords must be
// (topics ∪ company_tags) ∩ enabled keywords, and the plan's per-word counts are
// the fixture contract, not an implementation detail.
func TestFixtureIntegrity(t *testing.T) {
	store, err := LoadStore("新译科技")
	if err != nil {
		t.Fatalf("load store: %v", err)
	}

	want := map[string]int{
		"新译科技": 15, "数据出境": 6, "客服": 4, "合规": 3, "翻译质量": 2,
		"竞品": 0, // disabled → never derived
	}
	got := map[string]int{}
	companyRelated, companyNegative := 0, 0
	platforms := map[string]int{}
	for _, o := range store.opinions {
		if o.CompanyRelated {
			companyRelated++
			if o.Sentiment == "negative" {
				companyNegative++
			}
		}
		platforms[o.Source.Platform]++
		for _, w := range o.MatchedKeywords {
			got[w]++
		}
		// derivation must equal the manual pool intersection
		pool := map[string]bool{}
		for _, tp := range o.Topics {
			pool[tp] = true
		}
		for _, tp := range o.CompanyTags {
			pool[tp] = true
		}
		if pool["新译科技"] != o.CompanyRelated {
			t.Errorf("%s: company_related=%t but company_tags=%v", o.ID, o.CompanyRelated, o.CompanyTags)
		}
		if len(o.Topics) < 2 {
			t.Errorf("%s: topics = %v, want >= 2", o.ID, o.Topics)
		}
		if o.RiskLevel == "high" && o.Heat < 3000 {
			t.Errorf("%s: high risk with heat %d (< 3000)", o.ID, o.Heat)
		}
	}
	for w, n := range want {
		if got[w] != n {
			t.Errorf("matched keyword %q count = %d, want %d", w, got[w], n)
		}
	}
	if companyRelated != 15 {
		t.Errorf("company_related rows = %d, want 15", companyRelated)
	}
	if companyNegative != 11 {
		t.Errorf("company-related negative rows = %d, want 11", companyNegative)
	}
	for p, n := range map[string]int{
		"weibo": 7, "wechat": 2, "zhihu": 3, "douyin": 3,
		"tieba": 3, "xiaohongshu": 3, "heimao": 3, "news": 6,
	} {
		if platforms[p] != n {
			t.Errorf("platform %s count = %d, want %d", p, platforms[p], n)
		}
	}
}
