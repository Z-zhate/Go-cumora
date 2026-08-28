// Alerting tests: in-process + shared dedupe, payload formatting,
// off-switch log-only behavior, and model-policy hook installation.
package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type alertFakeDeduper struct {
	mu    sync.Mutex
	seen  map[string]bool
	calls int
}

func (d *alertFakeDeduper) SetNX(_ context.Context, key, _ string, _ time.Duration) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if d.seen[key] {
		return false, nil
	}
	d.seen[key] = true
	return true, nil
}

type alertFakeWebhook struct {
	mu    sync.Mutex
	calls int
	url   string
	body  string
}

func (w *alertFakeWebhook) Post(url, _ string, body []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	w.url = url
	w.body = string(body)
	return 204, nil
}

func TestAlertingDedupeAndWebhook(t *testing.T) {
	t.Setenv("ALERT_DEDUPE_MS", "60000")
	t.Setenv("ALERT_DISCORD_WEBHOOK_URL", "https://discord.test/hook")
	deduper := &alertFakeDeduper{}
	webhook := &alertFakeWebhook{}
	now := time.Unix(1700000000, 0)
	a := newAlerter(deduper)
	a.Webhook = webhook
	a.Now = func() time.Time { return now }
	ac := AlertContext{Label: "test.alert", Error: errors.New("boom"), Extras: map[string]any{"agent": "a1"}}
	if got := a.NotifySuppressible(context.Background(), ac); got != 204 {
		t.Fatalf("first status=%d want 204", got)
	}
	if got := a.NotifySuppressible(context.Background(), ac); got != -1 {
		t.Fatalf("second status=%d want suppressed -1", got)
	}
	if webhook.calls != 1 || deduper.calls != 1 {
		t.Fatalf("webhook calls=%d dedupe calls=%d want 1/1", webhook.calls, deduper.calls)
	}
	if !strings.Contains(webhook.body, "test.alert") || !strings.Contains(webhook.body, "boom") {
		t.Fatalf("payload=%s", webhook.body)
	}
}

func TestAlertingFormatAndFingerprint(t *testing.T) {
	msg := strings.Repeat("x", 120)
	ac := AlertContext{Label: "long", Error: errors.New(msg), Extras: map[string]any{"n": 1}}
	fp := FingerprintOf(ac)
	if len(fp) != len("long:")+80 {
		t.Fatalf("fingerprint length=%d want %d", len(fp), len("long:")+80)
	}
	body := FormatAlertContent(ac)
	if len(body) > discordContentMax || !strings.Contains(body, "```json") {
		t.Fatalf("formatted body len=%d: %s", len(body), body)
	}
}

func TestAlertingOffSwitchAndAsyncNeverThrows(t *testing.T) {
	t.Setenv("ALERT_WEBHOOK_URL", "")
	t.Setenv("ALERT_DISCORD_WEBHOOK_URL", "")
	a := newAlerter(nil)
	if got := a.NotifySuppressible(context.Background(), AlertContext{Label: "off", Error: errors.New("x")}); got != -1 {
		t.Fatalf("off-switch status=%d want -1", got)
	}
	// No webhook and no panic; asynchronous path is fire-and-forget.
	a.NotifyAlert(context.Background(), AlertContext{Label: "async", Error: errors.New("x")})
}

func TestSetViolationsAlerterInstallsHook(t *testing.T) {
	old := ViolationHook
	ViolationHook = nil
	t.Cleanup(func() { ViolationHook = old })
	SetViolationsAlerter()
	if ViolationHook == nil {
		t.Fatal("ViolationHook not installed")
	}
}
