package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := LoadStore("./fixtures")
	if err != nil {
		t.Fatalf("load store: %v", err)
	}
	return s
}

// H-001 pinned numbers from the plan: liquid=130万, life_gap=322万,
// underwriting_flags 恰含李娜.
func TestGapH001(t *testing.T) {
	s := testStore(t)
	h, ok := s.ByID("H-001")
	if !ok {
		t.Fatal("H-001 missing")
	}
	gap := ComputeGap(h, time.Now())

	if liquid := h.LiquidAssets(); liquid != 1_300_000 {
		t.Errorf("liquid assets = %v, want 1300000", liquid)
	}
	if gap.LifeGap != 3_220_000 {
		t.Errorf("life_gap = %v, want 3220000", gap.LifeGap)
	}
	// CI: 3×(45万+18万) − 30万重疾
	if gap.CriticalIllnessGap != 1_590_000 {
		t.Errorf("critical_illness_gap = %v, want 1590000", gap.CriticalIllnessGap)
	}
	// Accident: 5×(2.6万×12) − 0
	if gap.AccidentGap != 1_560_000 {
		t.Errorf("accident_gap = %v, want 1560000", gap.AccidentGap)
	}
	if len(gap.UnderwritingFlags) != 1 || gap.UnderwritingFlags[0].Member != "李娜" {
		t.Errorf("underwriting_flags = %+v, want exactly 李娜", gap.UnderwritingFlags)
	}
	if gap.UnderwritingFlags[0].HealthFlags[0] != "甲状腺结节3级" {
		t.Errorf("health flag = %v, want 甲状腺结节3级", gap.UnderwritingFlags[0].HealthFlags)
	}
	if len(gap.MedicalStatus) != 2 {
		t.Fatalf("medical_status has %d adults, want 2", len(gap.MedicalStatus))
	}
	for _, ms := range gap.MedicalStatus {
		if !ms.HasMajorMedical {
			t.Errorf("adult %s should have major medical", ms.Member)
		}
	}
	if gap.Assumptions == nil || gap.Inputs == nil {
		t.Error("gap response must carry assumptions and inputs")
	}
	if in := gap.Inputs["annual_expenses"].(float64); in != 312_000 {
		t.Errorf("inputs.annual_expenses = %v, want 312000", in)
	}
}

func TestIDCardDoubleIndex(t *testing.T) {
	s := testStore(t)
	h, m, ok := s.LookupIDCard("110101198801011234")
	if !ok {
		t.Fatal("张伟 id_card not indexed")
	}
	if h.HouseholdID != "H-001" || m.Name != "张伟" {
		t.Errorf("lookup = %s/%s, want H-001/张伟", h.HouseholdID, m.Name)
	}
	// Every member is reachable by id_card.
	for _, hh := range s.Households {
		for _, mm := range hh.Members {
			hh2, mm2, ok := s.LookupIDCard(mm.IDCard)
			if !ok || hh2.HouseholdID != hh.HouseholdID || mm2.Name != mm.Name {
				t.Errorf("member %s/%s not indexed", hh.HouseholdID, mm.Name)
			}
		}
	}
	if _, _, ok := s.LookupIDCard("999999199999999999"); ok {
		t.Error("unknown id_card should not resolve")
	}
}

func TestLookupName(t *testing.T) {
	s := testStore(t)
	h, m, ok := s.LookupName("赵和平")
	if !ok {
		t.Fatal("赵和平 name not found")
	}
	if h.HouseholdID != "H-009" || m.IDCard != "370203198503104231" {
		t.Errorf("lookup = %s/%s, want H-009/370203198503104231", h.HouseholdID, m.IDCard)
	}
	// Every member is reachable by exact name; names are unique.
	seen := map[string]string{}
	for _, hh := range s.Households {
		for _, mm := range hh.Members {
			hh2, mm2, ok := s.LookupName(mm.Name)
			if !ok || hh2.HouseholdID != hh.HouseholdID || mm2.IDCard != mm.IDCard {
				t.Errorf("member %s/%s not reachable by name", hh.HouseholdID, mm.Name)
			}
			if prev, dup := seen[mm.Name]; dup {
				t.Errorf("duplicate name %q in %s and %s", mm.Name, prev, hh.HouseholdID)
			}
			seen[mm.Name] = hh.HouseholdID
		}
	}
	if _, _, ok := s.LookupName("不存在的名字"); ok {
		t.Error("unknown name should not resolve")
	}
	if _, _, ok := s.LookupName("  "); ok {
		t.Error("blank name should not resolve")
	}
}

func TestProjectionsFormula(t *testing.T) {
	s := testStore(t)
	h, _ := s.ByID("H-001")
	res := ComputeProjections(h, 2.5, time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC))

	var edu *Projection
	for i := range res.Goals {
		if res.Goals[i].Type == "education" {
			edu = &res.Goals[i]
		}
	}
	if edu == nil {
		t.Fatal("education goal missing")
	}
	if edu.Years != 10 { // 2036 − 2026
		t.Errorf("education years = %d, want 10", edu.Years)
	}
	// H-001's liquid assets (130万) already outgrow every goal at r=2.5%
	// under the plan formula (asset_fv measured per goal vs total liquid),
	// so required_monthly must be 0 — fully funded.
	if edu.RequiredMonthly != 0 {
		t.Errorf("required_monthly = %v, want 0 (assets cover the goal)", edu.RequiredMonthly)
	}
	if edu.FundingGapFV != 0 {
		t.Errorf("funding_gap_fv = %v, want 0", edu.FundingGapFV)
	}
	// Synthetic underfunded case pins the annuity formula:
	// pv=120000, n=1, r=12% → target_fv=134400, liquid=0 →
	// required = 134400×0.01/(1.01^12−1) = 1344/0.12682503 = 10597.28
	syn := &Household{
		HouseholdID: "T-1",
		Goals: []Goal{{Type: "education", TargetValuePV: 120000,
			TargetYear: time.Now().Year() + 1}},
	}
	synres := ComputeProjections(syn, 12, time.Now())
	got := synres.Goals[0].RequiredMonthly
	if diff := got - 10597.28; diff > 0.05 || diff < -0.05 {
		t.Errorf("required_monthly = %v, want ≈ 10597.28", got)
	}
}

func pow(b float64, e int) float64 {
	r := 1.0
	for i := 0; i < e; i++ {
		r *= b
	}
	return r
}

// --- HTTP layer ---

func serve(t *testing.T) *httptest.Server {
	s := testStore(t)
	store = s
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /households", handleHouseholds)
	mux.HandleFunc("GET /households/{id}", handleHousehold)
	mux.HandleFunc("GET /households/{id}/gap", handleGap)
	mux.HandleFunc("GET /households/{id}/projections", handleProjections)
	mux.HandleFunc("GET /lookup", handleLookup)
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

func TestHTTPEndpoints(t *testing.T) {
	ts := serve(t)
	defer ts.Close()

	code, body := getJSON(t, ts.URL+"/healthz")
	if code != 200 || body["data"].(map[string]any)["ok"] != true {
		t.Errorf("healthz = %d %v", code, body)
	}

	code, body = getJSON(t, ts.URL+"/households")
	items := body["data"].([]any)
	if code != 200 || len(items) != 9 {
		t.Errorf("/households = %d items %d, want 200/9", code, len(items))
	}

	// lookup miss → 404, param missing → 400
	if code, _ = getJSON(t, ts.URL+"/lookup?id_card=nope"); code != 404 {
		t.Errorf("lookup miss = %d, want 404", code)
	}
	if code, _ = getJSON(t, ts.URL+"/lookup"); code != 400 {
		t.Errorf("lookup no param = %d, want 400", code)
	}
	// lookup by name (URL-encoded UTF-8)
	code, body = getJSON(t, ts.URL+"/lookup?name=%E8%B5%B5%E5%92%8C%E5%B9%B3")
	d := body["data"].(map[string]any)
	if code != 200 || d["household_id"] != "H-009" || d["member_name"] != "赵和平" || d["id_card"] != "370203198503104231" {
		t.Errorf("lookup name = %d %v", code, d)
	}
	if code, _ = getJSON(t, ts.URL+"/lookup?name=%E4%B8%8D%E5%AD%98%E5%9C%A8"); code != 404 {
		t.Errorf("lookup unknown name = %d, want 404", code)
	}
	// id_card wins when both given
	code, body = getJSON(t, ts.URL+"/lookup?id_card=110101198801011234&name=%E8%B5%B5%E5%92%8C%E5%B9%B3")
	d = body["data"].(map[string]any)
	if code != 200 || d["household_id"] != "H-001" {
		t.Errorf("lookup both params = %d %v, want H-001", code, d)
	}

	// household detail has full schema + source-bearing fields
	code, body = getJSON(t, ts.URL+"/households/H-001")
	hh := body["data"].(map[string]any)
	if code != 200 || hh["family_name"] != "张伟家" {
		t.Errorf("H-001 = %d %v", code, hh["family_name"])
	}
	if _, ok := hh["monthly_expenses"]; !ok {
		t.Error("H-001 detail missing monthly_expenses")
	}
	if code, _ = getJSON(t, ts.URL+"/households/H-999"); code != 404 {
		t.Errorf("H-999 = %d, want 404", code)
	}

	// gap over HTTP
	code, body = getJSON(t, ts.URL+"/households/H-001/gap")
	g := body["data"].(map[string]any)
	if code != 200 || g["life_gap"] != 3_220_000.0 {
		t.Errorf("gap = %d life_gap=%v", code, g["life_gap"])
	}
	if g["assumptions"] == nil || g["inputs"] == nil {
		t.Error("gap HTTP response missing assumptions/inputs")
	}

	// projections over HTTP: rate=2.5 percent
	code, body = getJSON(t, ts.URL+"/households/H-001/projections?rate=2.5")
	p := body["data"].(map[string]any)
	if code != 200 || p["rate"] != 2.5 {
		t.Errorf("projections = %d %v", code, p)
	}
	if code, _ = getJSON(t, ts.URL+"/households/H-001/projections?rate=abc"); code != 400 {
		t.Error("bad rate should 400")
	}
}

func TestEnvelopeShape(t *testing.T) {
	ts := serve(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"data", "mock", "generated_at"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("envelope missing %q", key)
		}
	}
}

// Assessment: mechanical risk items + data gaps for H-001.
func TestAssessmentH001(t *testing.T) {
	s := testStore(t)
	h, _ := s.ByID("H-001")
	a := ComputeAssessment(h, time.Now())

	byID := map[string]RiskItem{}
	for _, it := range a.RiskItems {
		byID[it.ID] = it
	}
	// 李娜健康核保必须命中且为 high
	hi, ok := byID["R-HEALTH-李娜"]
	if !ok || hi.Severity != "high" {
		t.Fatalf("R-HEALTH-李娜 missing/low: %+v", hi)
	}
	// 三类缺口必须出现
	for _, id := range []string{"R-LIFE-GAP", "R-CI-GAP", "R-ACCIDENT-GAP"} {
		if _, ok := byID[id]; !ok {
			t.Errorf("%s missing", id)
		}
	}
	// 两名成人都有百万医疗 → 不应有 R-MEDICAL-*
	for id := range byID {
		if len(id) > 9 && id[:9] == "R-MEDICAL" {
			t.Errorf("unexpected %s: both adults have medical", id)
		}
	}
	// H-001 双职工 → 无收入集中项
	if _, ok := byID["R-SINGLE-INCOME"]; ok {
		t.Error("H-001 should not flag single income")
	}
	// 流动资产 130 万 ≈ 50 个月支出 → 无应急金告警
	if _, ok := byID["R-EMERGENCY"]; ok {
		t.Error("H-001 emergency coverage ~50 months should not warn")
	}
	// 每条 risk item 必须带 evidence/rule/impact/advice_hint
	for _, it := range a.RiskItems {
		if len(it.Evidence) == 0 || it.Rule == "" || it.Impact == "" || it.AdviceHint == "" {
			t.Errorf("%s missing evidence/rule/impact/advice", it.ID)
		}
	}

	gapIDs := map[string]bool{}
	for _, g := range a.DataGaps {
		gapIDs[g.ID] = true
		if g.WhyNeeded == "" || g.HowToCollect == "" || len(g.Affects) == 0 {
			t.Errorf("%s missing why/how/affects", g.ID)
		}
	}
	// H-001: 自有房 → 房产市值；职工社保 → 缴费年限；有保单 → 受益人；有公积金 → 余额；赡养 → 父母详情
	for _, want := range []string{"GAP-HOUSING-VALUE", "GAP-SS-YEARS", "GAP-HF-BALANCE", "GAP-BENEFICIARY", "GAP-ELDERLY-DETAIL"} {
		if !gapIDs[want] {
			t.Errorf("data gap %s missing", want)
		}
	}
	// H-008 独有：股权或有负债缺口
	h8, _ := s.ByID("H-008")
	a8 := ComputeAssessment(h8, time.Now())
	found := false
	for _, g := range a8.DataGaps {
		if g.ID == "GAP-EQUITY-LIAB" {
			found = true
		}
	}
	if !found {
		t.Error("H-008 should flag GAP-EQUITY-LIAB")
	}
}

func TestAssessmentH007SingleIncome(t *testing.T) {
	s := testStore(t)
	h7, _ := s.ByID("H-007")
	a := ComputeAssessment(h7, time.Now())
	found := map[string]bool{}
	for _, it := range a.RiskItems {
		found[it.ID] = true
	}
	// 陆远：无任何保单 → 顶梁柱裸奔；自由职业 → 收入波动
	if !found["R-NO-POLICY-TOP"] || !found["R-INCOME-VOLATILITY"] {
		t.Errorf("H-007 items: %v", found)
	}
	// 单身成人家庭不算“收入集中”（adults==1）
	if found["R-SINGLE-INCOME"] {
		t.Error("H-007 single adult should not flag R-SINGLE-INCOME")
	}
}

// H-009 赵和平家：二孩/三代同堂/哮喘小儿/岳母投保的增额寿
func TestGapH009(t *testing.T) {
	s := testStore(t)
	h, ok := s.ByID("H-009")
	if !ok {
		t.Fatal("H-009 missing")
	}
	gap := ComputeGap(h, time.Now())
	// 流动资产 = 25万存款 + 20万理财 + 8万基金 = 53万（增额寿现价不计入）
	if h.LiquidAssets() != 530_000 {
		t.Errorf("liquid = %v, want 530000", h.LiquidAssets())
	}
	// life_gap = 房贷120万+装修贷15万+教育(80+30)万+10×31.8万 − 53万 − 增额寿35万
	if gap.LifeGap != 4_750_000 {
		t.Errorf("life_gap = %v, want 4750000", gap.LifeGap)
	}
	if gap.CriticalIllnessGap != 1_650_000 {
		t.Errorf("ci_gap = %v, want 1650000", gap.CriticalIllnessGap)
	}
	// underwriting_flags: 王雪梅（乳腺增生）+ 赵沐辰（哮喘），不含赵和平
	flagged := map[string]bool{}
	for _, f := range gap.UnderwritingFlags {
		flagged[f.Member] = true
	}
	if !flagged["王雪梅"] || !flagged["赵沐辰"] || flagged["赵和平"] {
		t.Errorf("flags = %v", flagged)
	}
	for _, ms := range gap.MedicalStatus {
		if ms.Member == "王雪梅" && ms.HasMajorMedical {
			t.Error("王雪梅 should have no major medical")
		}
		if ms.Member == "赵和平" && !ms.HasMajorMedical {
			t.Error("赵和平 should have major medical")
		}
	}
	h2, m2, ok := s.LookupIDCard("370203198503104231")
	if !ok || h2.HouseholdID != "H-009" || m2.Name != "赵和平" {
		t.Error("赵和平 id_card lookup failed")
	}
}
