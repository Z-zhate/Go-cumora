package main

// HTTP API for the product mock service. Same envelope style as finance_mock,
// plus a fixed disclaimer on every success response.

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	addr  = flag.String("addr", ":8892", "listen address")
	token = flag.String("token", "", "bearer token; empty disables auth")
)

const disclaimer = "模拟数据，非真实产品，不构成投保建议"

var store *Store

func main() {
	flag.Parse()
	s, err := LoadStore()
	if err != nil {
		log.Fatalf("load products: %v", err)
	}
	store = s
	if err := LoadKB(); err != nil {
		log.Fatalf("load kb: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /products", handleProducts)
	mux.HandleFunc("GET /search", handleSearch)
	mux.HandleFunc("GET /products/compare", handleCompare) // 注册在 {id} 之前语义更清晰；Go 1.22 mux 精确段优先
	mux.HandleFunc("GET /products/{id}", handleProduct)
	mux.HandleFunc("GET /products/{id}/illustration", handleIllustration)
	mux.HandleFunc("GET /kb", handleKB)

	log.Printf("insurance_mock listening on %s (auth=%t)", *addr, *token != "")
	log.Fatal(http.ListenAndServe(*addr, withAuth(mux)))
}

func withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got != *token {
				writeErr(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type envelope struct {
	Data        any    `json:"data"`
	Mock        bool   `json:"mock"`
	GeneratedAt string `json:"generated_at"`
	Disclaimer  string `json:"disclaimer"`
}

func writeOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(envelope{
		Data: data, Mock: true,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Disclaimer:  disclaimer,
	})
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func errBadRequest(msg string) error { return &badRequest{msg} }

type badRequest struct{ msg string }

func (b *badRequest) Error() string { return b.msg }

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeOK(w, map[string]any{"ok": true})
}

// GET /products?query=&category=&insurer=&page=&page_size=
func handleProducts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, pageSize, err := pagination(q)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	items := store.Filter(q.Get("query"), q.Get("category"), q.Get("insurer"))
	writePage(w, items, page, pageSize)
}

// GET /search?q= — 等价 /products?query=
func handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, pageSize, err := pagination(q)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	items := store.Filter(q.Get("q"), q.Get("category"), q.Get("insurer"))
	writePage(w, items, page, pageSize)
}

func pagination(q map[string][]string) (int, int, error) {
	get := func(key string) string {
		if vals, ok := q[key]; ok && len(vals) > 0 {
			return vals[0]
		}
		return ""
	}
	page, pageSize := 1, 10
	if s := get("page"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			return 0, 0, errBadRequest("invalid page")
		}
		page = v
	}
	if s := get("page_size"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			return 0, 0, errBadRequest("invalid page_size")
		}
		pageSize = v
	}
	if pageSize > 50 {
		pageSize = 50
	}
	return page, pageSize, nil
}

func writePage(w http.ResponseWriter, items []*Product, page, pageSize int) {
	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	summaries := make([]Summary, 0, end-start)
	for _, p := range items[start:end] {
		summaries = append(summaries, ToSummary(p))
	}
	writeOK(w, map[string]any{
		"total": total, "page": page, "page_size": pageSize, "items": summaries,
	})
}

// GET /products/compare?ids=a,b,c — 按请求顺序返回全字段数组（最多 5 个）。
func handleCompare(w http.ResponseWriter, r *http.Request) {
	idsParam := strings.TrimSpace(r.URL.Query().Get("ids"))
	if idsParam == "" {
		writeErr(w, http.StatusBadRequest, "missing ids parameter")
		return
	}
	ids := strings.Split(idsParam, ",")
	if len(ids) > 5 {
		writeErr(w, http.StatusBadRequest, "at most 5 products can be compared")
		return
	}
	// 带上预展开示例保费（savings 类为 null），推荐理由可直接引用预算适配
	type compared struct {
		*Product
		PremiumTable []PremiumRow `json:"premium_table"`
	}
	out := make([]compared, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		p, ok := store.ByID(id)
		if !ok {
			writeErr(w, http.StatusNotFound, "product not found: "+id)
			return
		}
		if seen[id] {
			writeErr(w, http.StatusBadRequest, "duplicate id: "+id)
			return
		}
		out = append(out, compared{Product: p, PremiumTable: PremiumTable(p)})
	}
	writeOK(w, out)
}

// GET /products/{id} — 全字段 + premium_table.
func handleProduct(w http.ResponseWriter, r *http.Request) {
	p, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "product not found")
		return
	}
	writeOK(w, map[string]any{
		"product":       p,
		"premium_table": PremiumTable(p),
	})
}

// GET /products/{id}/illustration?age=&annual_premium=&payment_years=
func handleIllustration(w http.ResponseWriter, r *http.Request) {
	p, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "product not found")
		return
	}
	q := r.URL.Query()
	age, err := strconv.Atoi(q.Get("age"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid age")
		return
	}
	premium, err := strconv.ParseFloat(q.Get("annual_premium"), 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid annual_premium")
		return
	}
	payYears, err := strconv.Atoi(q.Get("payment_years"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid payment_years")
		return
	}
	ill, err := ComputeIllustration(p, age, premium, payYears)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, ill)
}

// GET /kb?product_id=&type=&q= — 产品知识库（条款/核保/理赔要点），推荐理由必须引用条目 ID。
func handleKB(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	items := FilterKB(q.Get("product_id"), q.Get("type"), q.Get("q"), q.Get("general") != "false")
	if items == nil {
		items = []*KBEntry{}
	}
	writeOK(w, map[string]any{"total": len(items), "items": items})
}
