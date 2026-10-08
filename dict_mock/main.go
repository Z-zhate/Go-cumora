package main

// HTTP front-end for the local .mdx 历史辞典 queried through the `mdict`
// CLI. stdlib only.
//
// Envelope: success {"data":..., "mock":true, "generated_at":...}
//           error   {"error":"..."} + 400/401/405/500.
//
// Three query outcomes are deliberately distinct and MUST NOT be conflated:
//   found      → HTTP 200, data.found=true,  html/text populated
//   not_found  → HTTP 200, data.found=false, html="" text=""
//   error      → HTTP 500, {"error":"MDICT_UNAVAILABLE: ..."}
//   bad input  → HTTP 400, {"error":"word required"}

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var (
	addr    = flag.String("addr", ":8896", "listen address")
	mdxPath = flag.String("mdx", "./dict/历史辞典4合1.mdx", "mdict .mdx dictionary file")
	binPath = flag.String("bin", "", "mdict executable; empty = auto (a `mdict` on PATH, else uvx --from mdict-utils)")
	token   = flag.String("token", "", "bearer token; empty disables auth")
)

const queryTimeout = 15 * time.Second

// mdictCLI is the resolved command prefix: how to invoke the mdict tool.
// Auto-resolution keeps `go run .` working on a bare machine — `mdict` may not
// be installed, but `uvx` (or the venv's mdict) usually is. Cost is one
// LookPath per request, negligible next to the subprocess itself, and it keeps
// -bin authoritative for tests and operators.
type mdictCLI struct {
	bin  string
	args []string
}

func (m mdictCLI) String() string { return strings.TrimSpace(m.bin + " " + strings.Join(m.args, " ")) }

func resolveMdict() mdictCLI {
	if *binPath != "" {
		return mdictCLI{bin: *binPath}
	}
	if p, err := exec.LookPath("mdict"); err == nil {
		return mdictCLI{bin: p}
	}
	uvx, err := exec.LookPath("uvx")
	if err != nil {
		// Nothing usable found; leave the bare name so the failure surfaces as
		// a clear MDICT_UNAVAILABLE instead of an empty exec.
		return mdictCLI{bin: "mdict"}
	}
	return mdictCLI{bin: uvx, args: []string{"--from", "mdict-utils", "mdict"}}
}

func main() {
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("GET /entry", handleEntry)

	log.Printf("dict_mock listening on %s (mdx=%s, mdict=%s, auth=%t)", *addr, *mdxPath, resolveMdict(), *token != "")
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

// GET /healthz → always 200; mdx_present lets the caller decide how to degrade.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	present := false
	if _, err := os.Stat(*mdxPath); err == nil {
		present = true
	}
	writeOK(w, map[string]any{"ok": true, "mdx": *mdxPath, "mdx_present": present, "mdict": resolveMdict().String()})
}

// GET /entry?word=<词条>
func handleEntry(w http.ResponseWriter, r *http.Request) {
	word := strings.TrimSpace(r.URL.Query().Get("word"))
	if word == "" {
		writeErr(w, http.StatusBadRequest, "word required")
		return
	}
	raw, err := runMdict(word)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	html := cleanMdictOutput(raw)
	found := html != ""
	writeOK(w, map[string]any{
		"word":    word,
		"found":   found,
		"html":    html,
		"text":    htmlToText(html),
		"entries": entryTitles(html),
	})
}

// runMdict shells out to `mdict -q <word> <mdx>`. A non-zero exit (missing
// binary, bad mdx, timeout) is an ERROR, never "not found".
func runMdict(word string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	c := resolveMdict()
	cmd := exec.CommandContext(ctx, c.bin, append(append([]string{}, c.args...), "-q", word, *mdxPath)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return "", &mdictError{detail: truncRunes(detail, 300)}
	}
	return stdout.String(), nil
}

type mdictError struct{ detail string }

func (e *mdictError) Error() string { return "MDICT_UNAVAILABLE: " + e.detail }

var elapsedFooter = regexp.MustCompile(`(?m)^\s*-{3} Elapsed time: [0-9.]+ seconds -{3}\s*$`)

// cleanMdictOutput drops mdict_utils' trailing "--- Elapsed time: ... ---"
// footer plus NUL/padding, leaving only the dictionary record. An empty
// result here is the ONLY definition of not-found.
func cleanMdictOutput(raw string) string {
	if i := elapsedFooter.FindStringIndex(raw); i != nil {
		raw = raw[:i[0]]
	}
	return strings.TrimRight(raw, "\x00 \t\r\n")
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

var entities = strings.NewReplacer(
	"&nbsp;", " ",
	"&amp;", "&",
	"&lt;", "<",
	"&gt;", ">",
	"&quot;", `"`,
)

// htmlToText is lossy by design: five entities, tags stripped, blank-line
// runs collapsed. `html` stays authoritative for anything richer.
func htmlToText(html string) string {
	t := entities.Replace(tagRe.ReplaceAllString(html, ""))
	t = strings.ReplaceAll(t, "\r\n", "\n")
	lines := strings.Split(t, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	t = strings.Join(lines, "\n")
	for strings.Contains(t, "\n\n\n") {
		t = strings.ReplaceAll(t, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(t)
}

var titleRe = regexp.MustCompile(`(?s)<div id="titleText">(.*?)</div>`)

// entryTitles lists the <div id="titleText"> titles present in the raw
// record (prefix queries can return several). The payload is never split:
// `html` remains the whole record.
func entryTitles(html string) []string {
	ms := titleRe.FindAllStringSubmatch(html, -1)
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, htmlToText(m[1]))
	}
	return out
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
