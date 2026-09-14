// Push delivery (push.ts parity, abstract sender): the Go tier owns
// device registration + the delivery surface; the actual APNs/FCM/Web
// Push transports are injected via PushSender so tests and mock mode
// run without provider credentials. SendPush sweeps a user's enabled
// devices and hands each payload to the sender.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PushPayload is the notification envelope sent to a device.
type PushPayload struct {
	Title string         `json:"title"`
	Body  string         `json:"body"`
	Data  map[string]any `json:"data,omitempty"`
}

// PushDevice is one registered device row.
type PushDevice struct {
	ID       string
	Platform string
	Token    string
}

// PushSender delivers a payload to one device (APNs/FCM/Web Push impls
// inject at production; mock returns ok without network).
type PushSender interface {
	Send(ctx context.Context, platform, token string, p PushPayload) error
}

// MockPushSender accepts everything (no provider credentials — local /
// test parity with the mock Resend semantics).
type MockPushSender struct{}

func (MockPushSender) Send(_ context.Context, _, _ string, _ PushPayload) error { return nil }

// SendPush delivers a payload to every enabled device for a user.
// Fail-open: a provider error on one device is logged, not fatal.
func SendPush(ctx context.Context, pool *pgxpool.Pool, sender PushSender, userID string, p PushPayload) (delivered int, err error) {
	if sender == nil {
		sender = MockPushSender{}
	}
	rows, err := pool.Query(ctx, `
		SELECT id, platform, token FROM push_devices
		 WHERE user_id=$1 AND disabled_at IS NULL AND platform IN ('ios','android')`, userID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	devices := []PushDevice{}
	for rows.Next() {
		var d PushDevice
		if err := rows.Scan(&d.ID, &d.Platform, &d.Token); err != nil {
			return 0, err
		}
		devices = append(devices, d)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, d := range devices {
		if err := sender.Send(ctx, d.Platform, d.Token, p); err != nil {
			var dead *DeadTokenError
			if errors.As(err, &dead) {
				_, _ = pool.Exec(ctx, `UPDATE push_devices SET disabled_at=NOW() WHERE id=$1`, d.ID)
			}
			// Fail-open: one broken device never blocks the rest.
			log.Printf("[push] send failed to %s/%s: %v", d.Platform, d.ID, err)
			continue
		}
		delivered++
		_, _ = pool.Exec(ctx, `UPDATE push_devices SET last_seen_at=NOW() WHERE id=$1`, d.ID)
	}
	return delivered, nil
}

// --- OG preview (infra.go 501 → real fetch) ------------------------------

// fetchOGPreview GETs the URL (http/https only, 5s timeout, 256KiB cap)
// and extracts title + meta description for the /og endpoint. Fail-
// open: any error returns a generic fallback so the gateway never 500s.
//
// SSRF guard (og.ts parity): scheme must be http(s), the hostname is
// resolved and every resulting IP is checked against private / loopback /
// link-local ranges BEFORE the request fires. This blocks metadata
// endpoints (169.254.169.254), localhost, and hostname-literal rebinding
// where the DNS answer is a private address that didn't show in the name.
func ogURLAllowed(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return false
		}
	}
	return true
}

// ogAllow is the SSRF gate; a var so tests can bypass it when serving
// fixtures from httptest (which always binds loopback). Production
// uses ogURLAllowed.
var ogAllow = ogURLAllowed

func fetchOGPreview(ctx context.Context, rawURL string) map[string]any {
	fallback := map[string]any{"title": "", "description": ""}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return fallback
	}
	if !ogAllow(rawURL) {
		return fallback
	}
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fallback
	}
	req.Header.Set("User-Agent", "Cgpool-OG/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return fallback
	}
	defer resp.Body.Close()
	limited := &ioLimitedReader{r: resp.Body, n: 256 * 1024}
	buf := make([]byte, 0, 32*1024)
	tmp := make([]byte, 16*1024)
	for {
		n, rerr := limited.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if rerr != nil {
			break
		}
		if len(buf) >= 256*1024 {
			break
		}
	}
	html := string(buf)
	return map[string]any{
		"title":       extractHTMLTitle(html),
		"description": extractHTMLMeta(html, "description"),
	}
}

type ioLimitedReader struct {
	r interface{ Read([]byte) (int, error) }
	n int64
}

func (l *ioLimitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, fmt.Errorf("limit")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

func extractHTMLTitle(html string) string {
	low := strings.ToLower(html)
	i := strings.Index(low, "<title")
	if i < 0 {
		return ""
	}
	j := strings.Index(html[i:], ">")
	if j < 0 {
		return ""
	}
	start := i + j + 1
	end := strings.Index(low[start:], "</title")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(html[start : start+end])
}

func extractHTMLMeta(html, name string) string {
	low := strings.ToLower(html)
	needle := `name="` + name + `"`
	i := strings.Index(low, needle)
	if i < 0 {
		needle2 := `name='` + name + `'`
		i = strings.Index(low, needle2)
		if i < 0 {
			return ""
		}
	}
	seg := html[i:]
	ci := strings.Index(strings.ToLower(seg), "content=")
	if ci < 0 {
		return ""
	}
	rest := seg[ci+len("content="):]
	if len(rest) == 0 {
		return ""
	}
	if rest[0] == '"' {
		end := strings.Index(rest[1:], `"`)
		if end < 0 {
			return ""
		}
		return strings.TrimSpace(rest[1 : 1+end])
	}
	if rest[0] == '\'' {
		end := strings.Index(rest[1:], "'")
		if end < 0 {
			return ""
		}
		return strings.TrimSpace(rest[1 : 1+end])
	}
	end := strings.IndexAny(rest, " >")
	if end < 0 {
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(rest[:end])
}

// jsonPushPayload marshals for callers that need the wire shape.
func jsonPushPayload(p PushPayload) string {
	b, _ := json.Marshal(p)
	return string(b)
}
