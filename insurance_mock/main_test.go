package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := LoadStore()
	if err != nil {
		t.Fatalf("load store: %v", err)
	}
	return s
}

func TestFixturesCount(t *testing.T) {
	s := testStore(t)
	if len(s.Products) != 50 {
		t.Fatalf("products = %d, want 50", len(s.Products))
	}
	byCat := map[string]int{}
	for i := range s.Products {
		byCat[s.Products[i].Category]++
	}
	want := map[string]int{
		"重疾": 8, "百万医疗": 8, "定期寿险": 6, "增额终身寿": 5, "年金": 5, "意外": 3,
		"银行理财": 5, "公募基金": 5, "存款": 3, "国债": 2,
	}
	for cat, n := range want {
		if byCat[cat] != n {
			t.Errorf("category %s = %d, want %d", cat, byCat[cat], n)
		}
	}
	// id 规则：保险 P-<类别缩写>-<序号>，金融 W-<类别缩写>-<序号>
	for i := range s.Products {
		p := &s.Products[i]
		if p.Category == "增额终身寿" && !strings.HasPrefix(p.ID, "P-SL-") {
			t.Errorf("增额终身寿 id %q should use SL abbreviation", p.ID)
		}
		isFin := p.Issuer != ""
		if isFin && !strings.HasPrefix(p.ID, "W-") {
			t.Errorf("financial product %s id %q should start W-", p.Name, p.ID)
		}
		if !isFin && !strings.HasPrefix(p.ID, "P-") {
			t.Errorf("insurance product %s id %q should start P-", p.Name, p.ID)
		}
		if !isFin && !strings.HasPrefix(p.Insurer, "示例-") {
			t.Errorf("insurer %q missing 示例- prefix", p.Insurer)
		}
	}
}

func TestSearchCounts(t *testing.T) {
	s := testStore(t)
	if got := len(s.Filter("重疾", "", "")); got < 8 {
		t.Errorf("query=重疾 hit %d, want >= 8", got)
	}
	if got := len(s.Filter("", "增额终身寿", "")); got != 5 {
		t.Errorf("category=增额终身寿 got %d, want 5", got)
	}
	if got := len(s.Filter("MEDICAL-CASE-INSENSITIVE", "", "")); got != 0 {
		t.Errorf("nonsense query should hit 0, got %d", got)
	}
	// case-insensitive substring across description/tags
	if got := len(s.Filter("qdii", "", "")); got < 1 {
		t.Errorf("lowercase qdii should match QDII description, got %d", got)
	}
	// exact insurer filter
	pingan := len(s.Filter("", "", "示例-平安人寿"))
	if pingan == 0 {
		t.Error("exact insurer filter hit nothing")
	}
	if got := len(s.Filter("", "", "示例-不存在的保险公司")); got != 0 {
		t.Errorf("unknown insurer got %d, want 0", got)
	}
}

func TestPricingDeterminism(t *testing.T) {
	s := testStore(t)
	ci, ok := s.ByID("P-CI-001") // 示例-平安人寿, factor 1.0
	if !ok {
		t.Fatal("P-CI-001 missing")
	}
	if p, _ := AnnualPremium(ci, 30, 500000); p != 1750 { // 3.5×500×1.0
		t.Errorf("CI 30y 50万 = %v, want 1750", p)
	}
	if p, _ := AnnualPremium(ci, 40, 500000); p != 2750 { // 5.5×500×1.0
		t.Errorf("CI 40y 50万 = %v, want 2750", p)
	}
	tl, _ := s.ByID("P-TL-002")                                        // 太保 factor 1.1
	if p, _ := AnnualPremium(tl, 30, 500000); math.Abs(p-550) > 1e-9 { // 1.0×500×1.1
		t.Errorf("TL 太保 30y 50万 = %v, want 550", p)
	}
	me, _ := s.ByID("P-ME-001")
	if p, _ := AnnualPremium(me, 35, 2000000); p != 1200 {
		t.Errorf("medical 35y = %v, want 1200 (fixed fee)", p)
	}
	if p, _ := AnnualPremium(me, 52, 2000000); p != 4800 {
		t.Errorf("medical 52y = %v, want 4800", p)
	}
	// premium_table pre-expansion
	rows := PremiumTable(ci)
	if len(rows) != 2 || rows[0].Age != 30 || rows[1].Age != 40 {
		t.Fatalf("premium_table rows = %+v", rows)
	}
	if rows[0].AnnualPremium != 1750 || rows[1].AnnualPremium != 2750 {
		t.Errorf("premium_table values = %+v", rows)
	}
}

func TestIllustrationIRR(t *testing.T) {
	s := testStore(t)
	sl, ok := s.ByID("P-SL-001") // g = 0.025
	if !ok {
		t.Fatal("P-SL-001 missing")
	}
	ill, err := ComputeIllustration(sl, 35, 50000, 10)
	if err != nil {
		t.Fatalf("illustration: %v", err)
	}
	if len(ill.CashValues) != 30 {
		t.Errorf("years = %d, want 30 (min(30, 80-35))", len(ill.CashValues))
	}
	// cv[10] = 50000×((1.025^10−1)/0.025) ≈ 560171.69
	wantCV10 := 50000 * (math.Pow(1.025, 10) - 1) / 0.025
	if diff := ill.CashValues[9] - wantCV10; diff > 0.01 || diff < -0.01 {
		t.Errorf("cash_values[9] = %v, want ≈ %v", ill.CashValues[9], wantCV10)
	}
	if ill.CashValues[9] <= 500000 {
		t.Errorf("cash_values[9] = %v, want > 500000", ill.CashValues[9])
	}
	// IRR must land in [g−0.005, g]
	if ill.IRR < 0.020 || ill.IRR > 0.025 {
		t.Errorf("irr = %v, want within [0.020, 0.025]", ill.IRR)
	}
	if ill.TotalPaid != 500000 {
		t.Errorf("total_paid = %v, want 500000", ill.TotalPaid)
	}
	// cv monotonic after payments stop and keeps compounding
	last := ill.CashValues[len(ill.CashValues)-1]
	if last <= ill.CashValues[len(ill.CashValues)-2] {
		t.Error("cash value should keep growing after payment period")
	}
	// 年金 g=0.028
	an, _ := s.ByID("P-AN-001")
	ill2, err := ComputeIllustration(an, 30, 60000, 10)
	if err != nil {
		t.Fatalf("annuity illustration: %v", err)
	}
	if ill2.IRR < 0.023 || ill2.IRR > 0.028 {
		t.Errorf("annuity irr = %v, want within [0.023, 0.028]", ill2.IRR)
	}
	// non-savings → error
	ns, _ := s.ByID("P-CI-001")
	if _, err := ComputeIllustration(ns, 30, 50000, 10); err == nil {
		t.Error("non-savings illustration should be rejected")
	}
	if _, err := ComputeIllustration(sl, 35, 0, 10); err == nil {
		t.Error("zero premium should be rejected")
	}
	if _, err := ComputeIllustration(sl, 35, 50000, 0); err == nil {
		t.Error("payment_years=0 should be rejected")
	}
}

func serve(t *testing.T) *httptest.Server {
	t.Helper()
	store = testStore(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /products", handleProducts)
	mux.HandleFunc("GET /search", handleSearch)
	mux.HandleFunc("GET /products/compare", handleCompare)
	mux.HandleFunc("GET /products/{id}", handleProduct)
	mux.HandleFunc("GET /products/{id}/illustration", handleIllustration)
	return httptest.NewServer(mux)
}

func getJSON(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.StatusCode, body
}

func TestHTTP(t *testing.T) {
	ts := serve(t)
	defer ts.Close()

	code, body := getJSON(t, ts.URL+"/healthz")
	if code != 200 || body["disclaimer"] == "" {
		t.Errorf("healthz = %d %v (disclaimer required)", code, body)
	}

	// query=重疾
	code, body = getJSON(t, ts.URL+"/products?query="+encode("重疾"))
	d := body["data"].(map[string]any)
	if code != 200 || d["total"].(float64) < 8 {
		t.Errorf("query=重疾 total = %v", d["total"])
	}
	if d["page"].(float64) != 1 || d["page_size"].(float64) != 10 {
		t.Errorf("default pagination = %v/%v", d["page"], d["page_size"])
	}
	if items := d["items"].([]any); len(items) != 10 {
		t.Errorf("page_size 10 → items %d", len(items))
	}

	// category=增额终身寿 page_size=50
	code, body = getJSON(t, ts.URL+"/products?category="+encode("增额终身寿")+"&page_size=50")
	d = body["data"].(map[string]any)
	if code != 200 || d["total"].(float64) != 5 {
		t.Errorf("增额终身寿 total = %v, want 5", d["total"])
	}

	// detail with premium_table
	code, body = getJSON(t, ts.URL+"/products/P-CI-001")
	d = body["data"].(map[string]any)
	if code != 200 {
		t.Fatalf("P-CI-001 detail = %d", code)
	}
	tbl := d["premium_table"].([]any)
	if len(tbl) != 2 || tbl[0].(map[string]any)["annual_premium"].(float64) != 1750 {
		t.Errorf("premium_table = %v", tbl)
	}

	// compare keeps request order
	code, body = getJSON(t, ts.URL+"/products/compare?ids=P-CI-002,P-CI-001")
	arr := body["data"].([]any)
	if code != 200 || len(arr) != 2 {
		t.Fatalf("compare = %d %v", code, body)
	}
	if arr[0].(map[string]any)["id"] != "P-CI-002" || arr[1].(map[string]any)["id"] != "P-CI-001" {
		t.Errorf("compare order broken: %v %v", arr[0], arr[1])
	}
	// compare items carry premium_table for budget citation
	tbl0 := arr[0].(map[string]any)["premium_table"].([]any)
	if len(tbl0) != 2 || tbl0[0].(map[string]any)["age"].(float64) != 30 {
		t.Errorf("compare premium_table = %v", tbl0)
	}
	if code, _ = getJSON(t, ts.URL+"/products/compare?ids=P-CI-001,P-CI-002,P-CI-003,P-CI-004,P-CI-005,P-CI-006"); code != 400 {
		t.Error(">5 compare should 400")
	}
	if code, _ = getJSON(t, ts.URL+"/products/compare?ids=P-NOPE"); code != 404 {
		t.Error("compare miss should 404")
	}

	// illustration endpoint
	code, body = getJSON(t, ts.URL+"/products/P-SL-001/illustration?age=35&annual_premium=50000&payment_years=10")
	d = body["data"].(map[string]any)
	if code != 200 {
		t.Fatalf("illustration = %d %v", code, body)
	}
	irr := d["irr"].(float64)
	if irr < 0.020 || irr > 0.025 {
		t.Errorf("irr = %v", irr)
	}
	cvs := d["cash_values"].([]any)
	if cvs[9].(float64) <= 500000 {
		t.Errorf("cash_values[9] = %v", cvs[9])
	}
	if code, _ = getJSON(t, ts.URL+"/products/P-CI-001/illustration?age=35&annual_premium=50000&payment_years=10"); code != 400 {
		t.Error("non-savings illustration should 400")
	}

	// /search equivalence
	code, body = getJSON(t, ts.URL+"/search?q="+encode("重疾"))
	d = body["data"].(map[string]any)
	if code != 200 || d["total"].(float64) < 8 {
		t.Errorf("search q=重疾 total = %v", d["total"])
	}

	// misses
	if code, _ = getJSON(t, ts.URL+"/products/P-XXX"); code != 404 {
		t.Error("product miss should 404")
	}
}

func encode(s string) string {
	var b strings.Builder
	for _, r := range []byte(s) {
		if r > 32 && r < 128 && r != '&' && r != '=' && r != '%' {
			b.WriteByte(r)
		} else {
			b.WriteString("%")
			const hex = "0123456789ABCDEF"
			b.WriteByte(hex[r>>4])
			b.WriteByte(hex[r&15])
		}
	}
	return b.String()
}

func TestKnowledgeBase(t *testing.T) {
	if err := LoadKB(); err != nil {
		t.Fatalf("load kb: %v", err)
	}
	if len(kbEntries) < 12 {
		t.Fatalf("kb entries = %d, want >= 12", len(kbEntries))
	}
	// product_id 精确 + GENERAL 通用条目附带
	got := FilterKB("P-ME-002", "", "", true)
	ids := map[string]bool{}
	for _, e := range got {
		ids[e.ID] = true
	}
	if !ids["KB-003"] || !ids["KB-004"] || !ids["KB-011"] {
		t.Errorf("P-ME-002 kb = %v, want KB-003/004/011(general)", ids)
	}
	// 关掉通用条目
	got = FilterKB("P-ME-002", "", "", false)
	if len(got) != 2 {
		t.Errorf("no-general kb = %d, want 2", len(got))
	}
	// q 命中（甲状腺）
	got = FilterKB("", "", "甲状腺", false)
	if len(got) < 2 {
		t.Errorf("q=甲状腺 = %d, want >= 2", len(got))
	}
	// type 过滤
	got = FilterKB("", "理赔要点", "", true)
	for _, e := range got {
		if e.Type != "理赔要点" {
			t.Errorf("type filter leaked: %+v", e)
		}
	}
}

func TestProductEnrichment(t *testing.T) {
	s := testStore(t)
	for i := range s.Products {
		p := &s.Products[i]
		if p.Issuer != "" { // financial
			continue
		}
		if len(p.UnderwritingRules) == 0 {
			t.Errorf("%s (%s) missing underwriting_rules", p.ID, p.Category)
		}
		for _, r := range p.UnderwritingRules {
			if r.Match == "" || r.Conclusion == "" || r.Note == "" {
				t.Errorf("%s has incomplete underwriting rule %+v", p.ID, r)
			}
		}
		if p.RecommendsFor == nil || p.RecommendsFor.GapType == "" {
			t.Errorf("%s missing recommends_for.gap_type", p.ID)
		}
	}
	// gap_type 映射
	ci, _ := s.ByID("P-CI-001")
	if ci.RecommendsFor.GapType != "ci" {
		t.Errorf("P-CI-001 gap_type = %s", ci.RecommendsFor.GapType)
	}
	me, _ := s.ByID("P-ME-002")
	if me.RecommendsFor.GapType != "medical" {
		t.Errorf("P-ME-002 gap_type = %s", me.RecommendsFor.GapType)
	}
	edu, _ := s.ByID("P-AN-005")
	if edu.RecommendsFor.GapType != "savings-education" {
		t.Errorf("P-AN-005 gap_type = %s", edu.RecommendsFor.GapType)
	}
	// 金融产品 suitable_goals
	w, _ := s.ByID("W-FD-002")
	if len(w.SuitableGoals) == 0 {
		t.Errorf("W-FD-002 suitable_goals empty")
	}
	// 核保规则可命中客户 flag（甲状腺结节）
	rules := me.UnderwritingRules
	hit := false
	for _, r := range rules {
		if r.Match == "甲状腺结节" {
			hit = true
		}
	}
	if !hit {
		t.Error("medical product lacks 甲状腺结节 rule")
	}
}
