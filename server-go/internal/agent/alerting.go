// Process-level alerting hook (server/src/alerting.ts:28-141 parity +
// the DISCORD_ALERT_WEBHOOK_URL sink from server/src/alert.ts:18-61).
// notifyAlert routes crashes / threshold breaches to a webhook so the
// on-call sees silent failures instead of tailing stderr.
//
// Design goals carried over verbatim from the Node doc-comment:
//   - **Never throw.** Every code path either returns or recovers;
//     alerting runs inside global error handling and must not cascade
//     into a secondary failure.
//   - **Never block the caller.** Callers treat NotifyAlert as
//     fire-and-forget; delivery happens on a detached goroutine with a
//     5s timeout (notifyAlert's AbortController parity).
//   - **Dedupe.** Fingerprint = `<label>:<first 80 chars of message>`
//     (fingerprintOf parity). Two layers, mirroring the ticket:
//     1. in-process Map<fingerprint,lastSentAt> dropped inside
//     ALERT_DEDUPE_MS (shouldSuppressAlert parity);
//     2. a Redis `SET NX EX cgpool:alert:<sha256(fp)[:16]>` claim so
//     replicas share one window instead of N identical webhooks.
//     The Redis layer is additive; unset/errored Redis degrades to
//     in-process-only, matching the original behavior.
//   - **Off-switches.** Unset ALERT_WEBHOOK_URL AND
//     ALERT_DISCORD_WEBHOOK_URL ⇒ log-only no-op (the dedupe maps are
//     still updated, as in shouldSuppressAlert).
//
// Call-site wiring (scheduler.ts:119-124 parity → ScheduleWakeRetry;
// model-policy.ts:57-63 parity → EnforceModelPolicy's ViolationHook):
// run WireAlertsOnce (+ SetViolationsAlerter wiring) from cmd/server;
// tests inject their own AlertWebhook / AlertDeduper.
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AlertContext mirrors AlertContext (alerting.ts:28-37).
type AlertContext struct {
	// Label is the short stable origin tag, e.g. "server.unhandledRejection".
	Label string
	// Error is the thing that was thrown, stringified safely.
	Error error
	// Extras are appended as a fenced JSON block.
	Extras map[string]any
}

const (
	discordContentMax    = 1950 // Discord caps `content` at 2000 chars
	fingerprintPrefixLen = 80
	alertHTTPTimeout     = 5 * time.Second // stuck-webhook budget (alerting.ts:116)
)

// alertEnvOr reads an env var or the fallback (env.ts:70/86 parity,
// read per-call so tests can t.Setenv like the Node suite).
func alertEnvOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func alertDedupeMs() int64 {
	v, err := strconv.ParseInt(alertEnvOr("ALERT_DEDUPE_MS", "60000"), 10, 64)
	if err != nil || v < 0 {
		return 60000
	}
	return v
}

// safeErrorString mirrors safeErrorMessage (alerting.ts:46-50):
// string errors pass through, everything else renders as %v with a %T
// prefix standing in for JSON.stringify — must never panic.
func safeErrorString(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return fmt.Sprintf("%T", err)
	}
	return msg
}

// FingerprintOf mirrors fingerprintOf (alerting.ts:57-60):
// `<label>:<first 80 chars of message>`. Pure + exported for tests.
func FingerprintOf(ctx AlertContext) string {
	msg := safeErrorString(ctx.Error)
	if len(msg) > fingerprintPrefixLen {
		msg = msg[:fingerprintPrefixLen]
	}
	return ctx.Label + ":" + msg
}

func alertClaimKey(fingerprint string) string {
	sum := sha256.Sum256([]byte(fingerprint))
	return "cgpool:alert:" + hex.EncodeToString(sum[:])[:16]
}

// FormatAlertContent pins the webhook body shape (formatAlertContent,
// alerting.ts:64-79, exported for the unit test like in Node):
// **[label]** message, optional ```json extras``` block, optional
// stack fence, hard-truncated at 1950 chars with an ellipsis.
func FormatAlertContent(ctx AlertContext) string {
	lines := []string{}
	lines = append(lines, fmt.Sprintf("**[%s]** %s", ctx.Label, safeErrorString(ctx.Error)))
	if len(ctx.Extras) > 0 {
		if b, err := json.MarshalIndent(ctx.Extras, "", "  "); err == nil {
			lines = append(lines, "```json\n"+string(b)+"\n```")
		} // extras that cannot serialize — skip silently (Node parity)
	}
	if ctx.Error != nil {
		type stacker interface{ StackTrace() string }
		if st, ok := any(ctx.Error).(stacker); ok && st.StackTrace() != "" {
			lines = append(lines, "```\n"+st.StackTrace()+"\n```")
		}
	}
	out := strings.Join(lines, "\n")
	if len(out) > discordContentMax {
		out = out[:discordContentMax-3] + "..."
	}
	return out
}

// AlertDeduper is the shared-window claim surface (*infra.Redis and
// miniredis satisfy it). Mirrors runtime/server.go's local interface idiom.
type AlertDeduper interface {
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
}

// AlertWebhook posts Discord-shaped payloads; swap for httptest.
type AlertWebhook interface {
	Post(url string, contentType string, body []byte) (statusCode int, err error)
}

type httpWebhook struct{ client *http.Client }

func (h httpWebhook) Post(url, contentType string, body []byte) (int, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return -1, err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := h.client.Do(req)
	if err != nil {
		return -1, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// Alerter bundles the alert sinks + shared-window store.
type Alerter struct {
	// Deduper claims the shared window across replicas; nil degrades to
	// in-process dedupe only.
	Deduper AlertDeduper
	// Webhook performs the POST (httptest-swappable).
	Webhook AlertWebhook
	// Now lets tests freeze the dedupe clock; zero ⇒ time.Now.
	Now func() time.Time

	mu        sync.Mutex
	lastSent  map[string]int64
	lastSweep int64
}

func newAlerter(deduper AlertDeduper) *Alerter {
	return &Alerter{
		Deduper:  deduper,
		Webhook:  httpWebhook{client: &http.Client{Timeout: alertHTTPTimeout}},
		lastSent: map[string]int64{},
	}
}

var (
	wireOnce      sync.Once
	defaultAlertr *Alerter
)

// WireAlerts installs the process-wide default Alerter (Redis-backed
// shared window). Safe to call multiple times; only the first wins.
// cmd/server/main.go calls this at boot.
func WireAlerts(r AlertDeduper) {
	wireOnce.Do(func() { defaultAlertr = newAlerter(r) })
}

// DefaultAlerter returns whatever WireAlerts installed (or nil).
func DefaultAlerter() *Alerter { return defaultAlertr }

// shouldSuppress checks the in-process window (shouldSuppressAlert,
// alerting.ts:84-97 parity incl. the opportunistic >256-entry sweep).
func (a *Alerter) shouldSuppress(fingerprint string, now time.Time) bool {
	window := alertDedupeMs()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastSent == nil {
		a.lastSent = map[string]int64{}
	}
	nowMs := now.UnixMilli()
	if prev, ok := a.lastSent[fingerprint]; ok && nowMs-prev < window {
		return true
	}
	a.lastSent[fingerprint] = nowMs
	if len(a.lastSent) > 256 && nowMs-a.lastSweep > window*10 {
		cutoff := nowMs - window*10
		for k, t := range a.lastSent {
			if t < cutoff {
				delete(a.lastSent, k)
			}
		}
		a.lastSweep = nowMs
	}
	return false
}

// NotifySuppressible is NotifyAlert without the goroutine escape hatch:
// returns 200-style status on delivered POST, -1 on no-op / transport
// failure (notifyAlert's null, alerting.ts:102-135). Exposed for tests.
func (a *Alerter) NotifySuppressible(ctx context.Context, ac AlertContext) int {
	// Always log locally; the webhook is additive (notifyAlert:104).
	stack := ""
	if ac.Error != nil {
		stack = fmt.Sprintf("%+v", ac.Error)
	}
	log.Printf("[alert] %s: %s%s", ac.Label, safeErrorString(ac.Error), tailOf(stack))

	nowFn := a.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	fp := FingerprintOf(ac)
	if a.shouldSuppress(fp, nowFn()) {
		return -1
	}
	// Shared window (Redis SET NX EX); a lost claim means another replica
	// already alerted this fingerprint. Errors degrade open — in-proc
	// dedupe already ran.
	ttl := time.Duration(alertDedupeMs()) * time.Millisecond
	if ttl <= 0 {
		ttl = time.Millisecond
	}
	if a.Deduper != nil {
		ctxClaim, cancel := context.WithTimeout(ctx, alertHTTPTimeout)
		ok, _ := a.Deduper.SetNX(ctxClaim, alertClaimKey(fp), "1", ttl)
		cancel()
		if !ok {
			return -1
		}
	}

	url := alertEnvOr("ALERT_WEBHOOK_URL", "")
	var ct, payload string
	if url != "" {
		ct = "application/json"
		payload = alertMarshalJSON(map[string]string{"content": FormatAlertContent(ac)})
	} else if url = alertEnvOr("ALERT_DISCORD_WEBHOOK_URL", ""); url != "" {
		// Embed sink (alert.ts:36-46): red error / amber warn / blue info.
		levelColor := 0x00A8F0
		switch alertEnvOr("ALERT_LEVEL", "info") {
		case "error":
			levelColor = 0xC43C32
		case "warn":
			levelColor = 0xE8A33C
		}
		ct = "application/json"
		payload = alertMarshalJSON(map[string]any{"embeds": []map[string]any{{
			"title":       ac.Label[:minStr(len(ac.Label), 256)],
			"description": FormatAlertContent(ac),
			"color":       levelColor,
			"timestamp":   nowFn().UTC().Format(time.RFC3339),
		}}})
	} else {
		return -1 // off-switch: log-only (tests still exercised dedupe above)
	}

	status, err := a.Webhook.Post(url, ct, []byte(payload))
	if err != nil {
		// Never cascades: swallow like notifyAlert's catch (alerting.ts:128).
		log.Printf("[alert] webhook POST failed — alert dropped: %v", err)
		return -1
	}
	return status
}

// NotifyAlert fires asynchronously (every caller is fire-and-forget —
// index.ts:398 `void notifyAlert(...)` parity). Never panics into the
// caller's goroutine; a rejected send only logs.
func (a *Alerter) NotifyAlert(ctx context.Context, ac AlertContext) {
	go func() {
		defer func() { _ = recover() }()
		_ = a.NotifySuppressible(context.WithoutCancel(ctx), ac)
	}()
}

func alertMarshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func tailOf(stack string) string {
	if stack == "" || stack == "<nil>" {
		return ""
	}
	const head = 400
	trunc := stack
	if len(trunc) > head {
		trunc = trunc[:head]
	}
	if i := strings.IndexByte(trunc, '\n'); i > 0 {
		trunc = trunc[:i]
	}
	return " | " + trunc
}

func minStr(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// AlertCtxFromExtras builds the model-policy alert context
// (model-policy.ts:59-63 parity).
func AlertViolationContext(purpose ModelPurpose, attemptedModel, forcedModel string) AlertContext {
	return AlertContext{
		Label: "model-policy.violation",
		Error: fmt.Errorf(`big model used for non-real-task purpose "%s"`, purpose),
		Extras: map[string]any{
			"purpose":        purpose,
			"attemptedModel": attemptedModel,
			"forcedModel":    forcedModel,
		},
	}
}

// WakeRetryExhaustedContext builds the scheduler.wake_retry_exhausted
// alert context (scheduler.ts:120-124 parity).
func WakeRetryExhaustedContext(agentID, reason, convoID, failure string, attempt int) AlertContext {
	return AlertContext{
		Label: "scheduler.wake_retry_exhausted",
		Error: fmt.Errorf("wake retry exhausted for %s: %s", agentID, failure),
		Extras: map[string]any{
			"agentId": agentID, "reason": reason, "conversationId": convoID,
			"attempt": attempt, "failureReason": failure,
		},
	}
}

// SetViolationsAlerter installs ViolationHook → NotifyAlert. Idempotent:
// no-op when an alerter was already wired or a hook already set, so
// tests can overwrite before/after without fighting.
func SetViolationsAlerter() {
	if ViolationHook != nil {
		return
	}
	ViolationHook = func(purpose ModelPurpose, attemptedModel, forcedModel string) {
		if a := DefaultAlerter(); a != nil {
			a.NotifyAlert(context.Background(), AlertViolationContext(purpose, attemptedModel, forcedModel))
		}
	}
}
