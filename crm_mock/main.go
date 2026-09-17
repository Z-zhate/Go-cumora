package main

// HTTP API for the CRM communication-record mock service.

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
	addr  = flag.String("addr", ":8893", "listen address")
	token = flag.String("token", "", "bearer token; empty disables auth")
)

const disclaimer = "模拟数据，非真实沟通记录"

var store *Store

func main() {
	flag.Parse()
	s, err := LoadStore()
	if err != nil {
		log.Fatalf("load interactions: %v", err)
	}
	store = s

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /interactions", handleInteractions)
	mux.HandleFunc("GET /interactions/{id}", handleInteraction)
	mux.HandleFunc("GET /customers/{id}/timeline", handleTimeline)

	log.Printf("crm_mock listening on %s (auth=%t)", *addr, *token != "")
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

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeOK(w, map[string]any{"ok": true})
}

// GET /interactions?household_id=&id_card=&member=&channel=&staff=&q=&from=&to=&page=&page_size=
func handleInteractions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, pageSize := 1, 10
	if s := q.Get("page"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			writeErr(w, http.StatusBadRequest, "invalid page")
			return
		}
		page = v
	}
	if s := q.Get("page_size"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			writeErr(w, http.StatusBadRequest, "invalid page_size")
			return
		}
		pageSize = v
	}
	if pageSize > 50 {
		pageSize = 50
	}

	items := store.Filter(
		q.Get("household_id"), q.Get("id_card"), q.Get("member"),
		q.Get("channel"), q.Get("staff"), q.Get("q"),
		q.Get("from"), q.Get("to"),
	)
	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	pageItems := items[start:end]
	if pageItems == nil {
		pageItems = []*Interaction{}
	}
	writeOK(w, map[string]any{
		"total": total, "page": page, "page_size": pageSize, "items": pageItems,
	})
}

// GET /interactions/{id}
func handleInteraction(w http.ResponseWriter, r *http.Request) {
	in, ok := store.ByID(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "interaction not found")
		return
	}
	writeOK(w, in)
}

// GET /customers/{id}/timeline
func handleTimeline(w http.ResponseWriter, r *http.Request) {
	tl := store.Timeline(r.PathValue("id"))
	if tl.Total == 0 {
		writeErr(w, http.StatusNotFound, "no interactions for household")
		return
	}
	writeOK(w, tl)
}
