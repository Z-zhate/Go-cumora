package main

import (
	"encoding/json"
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

func TestFixtureIntegrity(t *testing.T) {
	s := testStore(t)
	if len(s.Interactions) != 19 {
		t.Fatalf("interactions = %d, want 19", len(s.Interactions))
	}
	households := map[string]bool{}
	for i := range s.Interactions {
		households[s.Interactions[i].HouseholdID] = true
		in := &s.Interactions[i]
		if len(in.Transcript) < 4 {
			t.Errorf("%s transcript too short (%d turns)", in.ID, len(in.Transcript))
		}
		if len(in.Tags) == 0 {
			t.Errorf("%s missing tags", in.ID)
		}
	}
	// all 9 households covered
	if len(households) != 9 {
		t.Errorf("households covered = %d, want 9", len(households))
	}
}

func TestKeywordSearch(t *testing.T) {
	s := testStore(t)
	cases := []struct {
		q    string
		min  int
		note string
	}{
		{"甲状腺", 2, "H-001 李娜 + H-005 周琳"},
		{"裁员", 1, "H-001 裁员线索"},
		{"苏州", 1, "H-001 换城市"},
		{"抚养费", 1, "H-002 前夫抚养费"},
		{"小产权房", 1, "H-002 预期继承"},
		{"小舅子", 1, "H-003 借款"},
		{"抵押", 1, "H-008 未来扩产贷款"},
		{"跨境", 1, "H-005 周琳兼职"},
		{"支架", 1, "H-006 隐藏健康史"},
		{"美元", 1, "H-007 海外收入"},
		{"股权", 1, "H-008 股权调整"},
		{"尿酸", 1, "H-009 尿酸偏高"},
		{"马拉松", 2, "H-009 马拉松（C-017/C-019）"},
	}
	for _, c := range cases {
		if got := len(s.Filter("", "", "", "", "", c.q, "", "")); got < c.min {
			t.Errorf("q=%q hit %d, want >= %d (%s)", c.q, got, c.min, c.note)
		}
	}
	// nonsense hits nothing
	if got := len(s.Filter("", "", "", "", "", "不存在的关键字xyz", "", "")); got != 0 {
		t.Errorf("nonsense q hit %d, want 0", got)
	}
}

func TestPersonAndKeywordCombined(t *testing.T) {
	s := testStore(t)
	// 张伟的 id_card 定位其全部 3 条记录
	if got := s.Filter("", "110101198801011234", "", "", "", "", "", ""); len(got) != 3 {
		t.Errorf("id_card filter = %d, want 3", len(got))
	}
	// 人 + 关键字组合：H-001 内搜「意外险」中 C-002/C-003
	got := s.Filter("H-001", "", "", "", "", "意外险", "", "")
	if len(got) != 2 || got[0].ID != "C-002" || got[1].ID != "C-003" {
		t.Errorf("H-001+意外险 = %v, want [C-002 C-003]", ids(got))
	}
	// 同一关键字换到 H-008 应为 0（交叉家庭不串）
	// C-015 的 summary 提到"企业团体意外险"，属正常命中
	if got := s.Filter("H-008", "", "", "", "", "意外险", "", ""); len(got) != 1 || got[0].ID != "C-015" {
		t.Errorf("H-008+意外险 = %v, want [C-015]", ids(got))
	}
	// member 子串 + channel
	if got := s.Filter("", "", "陈晓芸", "面谈", "", "", "", ""); len(got) != 1 {
		t.Errorf("陈晓芸+面谈 = %d, want 1", len(got))
	}
	// 时间范围
	if got := s.Filter("", "", "", "", "", "", "2026-04-01", "2026-06-30"); len(got) != 3 {
		t.Errorf("date range = %d, want 3", len(got))
	}
	// H-009：人 + 关键字组合与 id_card 定位
	if got := s.Filter("H-009", "", "", "", "", "哮喘", "", ""); len(got) != 1 || got[0].ID != "C-018" {
		t.Errorf("H-009+哮喘 = %v, want [C-018]", ids(got))
	}
	if got := s.Filter("", "370203198503104231", "", "", "", "", "", ""); len(got) != 3 {
		t.Errorf("赵和平 id_card = %d, want 3", len(got))
	}
}

func ids(items []*Interaction) []string {
	out := []string{}
	for _, in := range items {
		out = append(out, in.ID)
	}
	return out
}

func TestTimeline(t *testing.T) {
	s := testStore(t)
	tl := s.Timeline("H-001")
	if tl.Total != 3 || len(tl.Interactions) != 3 {
		t.Fatalf("H-001 timeline total = %d, want 3", tl.Total)
	}
	// 按时间升序
	if !strings.HasPrefix(tl.Interactions[0].ID, "C-001") || tl.Interactions[2].ID != "C-003" {
		t.Errorf("timeline order = %v", ids(tl.Interactions))
	}
	if tl.LastContact < tl.FirstContact {
		t.Error("last_contact before first_contact")
	}
	if len(tl.OpenFollowUps) == 0 {
		t.Error("H-001 should have open follow-ups")
	}
	// 未知家庭 404（HTTP 层验）
	if tl2 := s.Timeline("H-999"); tl2.Total != 0 {
		t.Error("unknown household should return empty timeline")
	}
}

func serve(t *testing.T) *httptest.Server {
	t.Helper()
	store = testStore(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /interactions", handleInteractions)
	mux.HandleFunc("GET /interactions/{id}", handleInteraction)
	mux.HandleFunc("GET /customers/{id}/timeline", handleTimeline)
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
		t.Errorf("healthz = %d %v", code, body)
	}

	// 人 + 关键字组合检索
	code, body = getJSON(t, ts.URL+"/interactions?household_id=H-001&q="+urlenc("甲状腺"))
	d := body["data"].(map[string]any)
	if code != 200 || d["total"].(float64) != 1 {
		t.Errorf("H-001+甲状腺 = %d %v", code, d["total"])
	}
	item := d["items"].([]any)[0].(map[string]any)
	if item["id"] != "C-001" {
		t.Errorf("hit = %v, want C-001", item["id"])
	}
	if item["transcript"] == nil || item["recommendations_made"] == nil || item["customer_mentions"] == nil {
		t.Error("interaction item missing transcript/recommendations/mentions")
	}

	// id_card 检索
	code, body = getJSON(t, ts.URL+"/interactions?id_card=510104198403052242")
	d = body["data"].(map[string]any)
	if code != 200 || d["total"].(float64) != 2 {
		t.Errorf("陈晓芸 id_card = %d %v", code, d["total"])
	}

	// detail
	code, body = getJSON(t, ts.URL+"/interactions/C-012")
	if code != 200 || body["data"].(map[string]any)["topic"] == nil {
		t.Errorf("C-012 detail = %d", code)
	}
	if code, _ = getJSON(t, ts.URL+"/interactions/C-999"); code != 404 {
		t.Error("missing detail should 404")
	}

	// timeline
	code, body = getJSON(t, ts.URL+"/customers/H-008/timeline")
	d = body["data"].(map[string]any)
	if code != 200 || d["total"].(float64) != 2 {
		t.Errorf("H-008 timeline = %d %v", code, d)
	}
	if code, _ = getJSON(t, ts.URL+"/customers/H-999/timeline"); code != 404 {
		t.Error("unknown household timeline should 404")
	}
}

func urlenc(s string) string {
	var b strings.Builder
	for _, r := range []byte(s) {
		if r > 32 && r < 128 && r != '&' && r != '=' && r != '%' {
			b.WriteByte(r)
		} else {
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[r>>4])
			b.WriteByte(hex[r&15])
		}
	}
	return b.String()
}
