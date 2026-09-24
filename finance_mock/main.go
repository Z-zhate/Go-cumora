package main

// HTTP API for the household finance mock service. stdlib only.
//
// Envelope: success {"data":..., "mock":true, "generated_at":...}
//           error   {"error":"..."} + 400/401/404/405.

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
	addr     = flag.String("addr", ":8891", "listen address")
	fixtures = flag.String("fixtures", "./fixtures", "fixtures dir; households.json on disk overrides the embedded copy")
	token    = flag.String("token", "", "bearer token; empty disables auth")
)

var store *Store

func main() {
	flag.Parse()
	s, err := LoadStore(*fixtures)
	if err != nil {
		log.Fatalf("load fixtures: %v", err)
	}
	store = s

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /households", handleHouseholds)
	mux.HandleFunc("GET /households/{id}", handleHousehold)
	mux.HandleFunc("GET /households/{id}/gap", handleGap)
	mux.HandleFunc("GET /households/{id}/projections", handleProjections)
	mux.HandleFunc("GET /households/{id}/assessment", handleAssessment)
	mux.HandleFunc("GET /lookup", handleLookup)

	log.Printf("finance_mock listening on %s (fixtures=%s, auth=%t)", *addr, *fixtures, *token != "")
	log.Fatal(http.ListenAndServe(*addr, withAuth(mux)))
}

func withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *token != "" {
			got := r.Header.Get("Authorization")
			got = strings.TrimPrefix(got, "Bearer ")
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
}

func writeOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(envelope{Data: data, Mock: true, GeneratedAt: time.Now().UTC().Format(time.RFC3339)})
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeOK(w, map[string]any{"ok": true})
}

// GET /households → summary list.
func handleHouseholds(w http.ResponseWriter, _ *http.Request) {
	ids := store.HouseholdIDs()
	items := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		h, _ := store.ByID(id)
		tags := h.Tags
		if tags == nil {
			tags = []string{}
		}
		items = append(items, map[string]any{
			"household_id":   h.HouseholdID,
			"family_name":    h.FamilyName,
			"residence_city": h.ResidenceCity,
			"tags":           tags,
			"member_count":   len(h.Members),
		})
	}
	writeOK(w, items)
}

// GET /households/{id} → full profile.
func handleHousehold(w http.ResponseWriter, r *http.Request) {
	h, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "household not found")
		return
	}
	writeOK(w, h)
}

// GET /households/{id}/gap → 保障缺口（固定公式，禁止调用方心算）.
func handleGap(w http.ResponseWriter, r *http.Request) {
	h, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "household not found")
		return
	}
	writeOK(w, ComputeGap(h, time.Now()))
}

// GET /households/{id}/projections?rate=2.5 → 教育/养老等目标测算.
func handleProjections(w http.ResponseWriter, r *http.Request) {
	h, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "household not found")
		return
	}
	rate := 2.5
	if s := r.URL.Query().Get("rate"); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid rate")
			return
		}
		if v <= 0 || v >= 50 {
			writeErr(w, http.StatusBadRequest, "rate out of range (percent, 0<r<50)")
			return
		}
		rate = v
	}
	writeOK(w, ComputeProjections(h, rate, time.Now()))
}

// GET /lookup?id_card=<号> | /lookup?name=<姓名> → locate household + member.
// id_card wins when both are given. name is an exact member-name match
// (names are unique across fixtures); id_card remains the preferred key.
func handleLookup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	idCard := strings.TrimSpace(q.Get("id_card"))
	name := strings.TrimSpace(q.Get("name"))
	if idCard == "" && name == "" {
		writeErr(w, http.StatusBadRequest, "missing id_card or name parameter")
		return
	}
	var h *Household
	var m *Member
	var ok bool
	if idCard != "" {
		h, m, ok = store.LookupIDCard(idCard)
		if !ok {
			writeErr(w, http.StatusNotFound, "id_card not found")
			return
		}
	} else {
		h, m, ok = store.LookupName(name)
		if !ok {
			writeErr(w, http.StatusNotFound, "name not found")
			return
		}
	}
	writeOK(w, map[string]any{
		"household_id":   h.HouseholdID,
		"family_name":    h.FamilyName,
		"member_name":    m.Name,
		"id_card":        m.IDCard,
		"age":            m.Age,
		"residence_city": h.ResidenceCity,
		"social_security": map[string]any{
			"type": m.SocialSecurity.Type,
			"city": m.SocialSecurity.City,
		},
	})
}

// GET /households/{id}/assessment → 机械规则产出的风险项与信息缺口.
// 技能负责逐条解读与建议；本端点只产出可引用的事实与规则命中.
func handleAssessment(w http.ResponseWriter, r *http.Request) {
	h, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "household not found")
		return
	}
	writeOK(w, ComputeAssessment(h, time.Now()))
}
