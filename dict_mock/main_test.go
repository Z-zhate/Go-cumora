package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMdict writes a shell script standing in for the real `mdict` binary and
// points the package flags at it. No real .mdx is needed, so this runs anywhere.
func fakeMdict(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "mdict")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write fake mdict: %v", err)
	}
	*binPath = script
	*mdxPath = filepath.Join(dir, "fake.mdx")
	*token = ""
}

func getEntry(t *testing.T, word string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/entry?word="+word, nil)
	rec := httptest.NewRecorder()
	handleEntry(rec, req)
	var body map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
	}
	return rec, body
}

func dataOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	d, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("no data object in %v", body)
	}
	return d
}

// Real mdict output: record, CRLF, a NUL pad byte, then the elapsed-time
// footer. The footer and padding must never leak into html/text.
const realShape = `printf '<link rel="stylesheet" href="cnki.css" />\r\n<div id="titleText">崔浩</div>\r\n<div id="contentText">\n<p>北魏清河东武城人，字伯渊。</p></div>\r\n\000\n'; printf '%80s\n' '--- Elapsed time: 0.185195 seconds ---'`

func TestEntryFound(t *testing.T) {
	fakeMdict(t, realShape)
	rec, body := getEntry(t, "%E5%B4%94%E6%B5%A9")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	d := dataOf(t, body)
	if d["found"] != true {
		t.Fatalf("found = %v, want true", d["found"])
	}
	text, _ := d["text"].(string)
	if !strings.Contains(text, "北魏清河东武城") {
		t.Errorf("text missing entry content: %q", text)
	}
	if strings.Contains(text, "Elapsed time") || strings.Contains(text, "\x00") {
		t.Errorf("footer/padding leaked into text: %q", text)
	}
	if strings.Contains(text, "<p>") || strings.Contains(text, "&nbsp;") {
		t.Errorf("text is not tag-stripped: %q", text)
	}
	entries, _ := d["entries"].([]any)
	if len(entries) != 1 || entries[0] != "崔浩" {
		t.Errorf("entries = %v, want [崔浩]", entries)
	}
	if html, _ := d["html"].(string); !strings.Contains(html, `<div id="titleText">`) {
		t.Errorf("html must keep the raw record: %q", html)
	}
}

// Empty stdout = the word is absent. HTTP 200 + found:false — NOT 404, and
// NOT an error.
func TestEntryNotFound(t *testing.T) {
	fakeMdict(t, `printf '\n'; printf '%80s\n' '--- Elapsed time: 0.18 seconds ---'`)
	rec, body := getEntry(t, "zzzznotaword")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	d := dataOf(t, body)
	if d["found"] != false {
		t.Fatalf("found = %v, want false", d["found"])
	}
	if d["html"] != "" || d["text"] != "" {
		t.Errorf("not-found must carry empty html/text, got %v / %v", d["html"], d["text"])
	}
	if _, isErr := body["error"]; isErr {
		t.Errorf("not-found must not be an error envelope: %v", body)
	}
}

// Non-zero exit = service failure. Must be 500 with MDICT_UNAVAILABLE, and
// must stay distinguishable from not-found.
func TestEntryServiceError(t *testing.T) {
	fakeMdict(t, `echo "cannot open dictionary file" >&2; exit 3`)
	rec, body := getEntry(t, "%E5%B4%94%E6%B5%A9")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	msg, _ := body["error"].(string)
	if !strings.HasPrefix(msg, "MDICT_UNAVAILABLE: ") {
		t.Fatalf("error = %q, want MDICT_UNAVAILABLE prefix", msg)
	}
	if !strings.Contains(msg, "cannot open dictionary file") {
		t.Errorf("stderr detail lost: %q", msg)
	}
	if _, hasData := body["data"]; hasData {
		t.Errorf("error envelope must not carry data: %v", body)
	}
}

func TestEntryMissingBinary(t *testing.T) {
	fakeMdict(t, `exit 0`)
	*binPath = filepath.Join(t.TempDir(), "does-not-exist")
	rec, body := getEntry(t, "word")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if msg, _ := body["error"].(string); !strings.HasPrefix(msg, "MDICT_UNAVAILABLE: ") {
		t.Errorf("error = %q, want MDICT_UNAVAILABLE prefix", msg)
	}
}

func TestEntryWordRequired(t *testing.T) {
	fakeMdict(t, realShape)
	for _, q := range []string{"", "?word=", "?word=%20%20"} {
		rec := httptest.NewRecorder()
		handleEntry(rec, httptest.NewRequest(http.MethodGet, "/entry"+q, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("query %q: status = %d, want 400", q, rec.Code)
		}
	}
}

func TestHealthReportsMissingMdx(t *testing.T) {
	*mdxPath = filepath.Join(t.TempDir(), "absent.mdx")
	rec := httptest.NewRecorder()
	handleHealth(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (health must not hard-fail on a missing file)", rec.Code)
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if d := dataOf(t, body); d["mdx_present"] != false {
		t.Errorf("mdx_present = %v, want false", d["mdx_present"])
	}
}

func TestAuthTokenGate(t *testing.T) {
	fakeMdict(t, realShape)
	*token = "s3cret"
	defer func() { *token = "" }()

	rec := httptest.NewRecorder()
	withAuth(http.HandlerFunc(handleEntry)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/entry?word=x", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no header: status = %d, want 401", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/entry?word=x", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec = httptest.NewRecorder()
	withAuth(http.HandlerFunc(handleEntry)).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid header: status = %d, want 200", rec.Code)
	}
}

func TestHtmlToTextCollapsesBlankLines(t *testing.T) {
	got := htmlToText("<div>a</div>\n\n\n\n<div>b&nbsp;c</div>\r\n")
	want := "a\n\nb c"
	if got != want {
		t.Errorf("htmlToText = %q, want %q", got, want)
	}
}
