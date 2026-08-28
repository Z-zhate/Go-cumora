// Resend outbound REST client (email.ts sendViaProvider parity,
// server/src/email.ts:309-507): POST /emails with Bearer auth carries the
// RFC threading headers inside the payload `headers` object (Message-ID /
// In-Reply-To / References / Auto-Submitted — Resend has no first-class
// fields for them, email.ts:400-428), snake_case `reply_to`
// (email.ts:343-349), and attachments shaped {filename, content(base64)}
// or {filename, path(URL)} with neither-field entries dropped at this
// layer (email.ts:429-444).
//
// Env selection mirrors the Node provider gate (email.ts:372-399): the
// key is re-read per call so an operator rotates/ REMOVES RESEND_API_KEY
// without restarting; unset → EmailSenderFromEnv hands back
// MockEmailSender, and a directly-built ResendEmailSender with no key
// degrades to mock acceptance (accept, echo our minted id) so wiring can
// never hard-fail — same outcomes as the Node mock branch.
//
// Error classification: failed attempts surface as *ResendError —
//
//	Status 0             transport/network failure  → Retryable()
//	Status 429 or >= 500 provider-side transient     → Retryable()
//	other 4xx            terminal rejection          → not retryable
//
// Wording matches email.ts:466 ("network: …") and :481 ("resend <st>: …").
//
// Idempotency rides on the Message-ID header: the write-first email flow
// persists its minted id BEFORE the hop (email.go EmailReply / email.ts
// 947-961) and replays the SAME id on retry, so SES emits it on the wire
// and Resend dedupes server-side — a retried send cannot duplicate-deliver.
package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/metrics"
)

const defaultResendEndpoint = "https://api.resend.com/emails"

// Compile-time proof ResendEmailSender slots into every EmailSender seam
// (EmailReply / EmailSendNew / StartEmailRetry).
var _ EmailSender = (*ResendEmailSender)(nil)

// ResendEmailSender is the real provider client. Tests point BaseURL at
// an httptest fake; production builds come from EmailSenderFromEnv.
type ResendEmailSender struct {
	// APIKey overrides the env lookup (tests). Empty → RESEND_API_KEY is
	// re-read per call (email.ts:372-376 parity: key rotation + the retry
	// integration tests flipping live ↔ mock without a restart).
	APIKey  string
	BaseURL string       // test hook; empty → defaultResendEndpoint
	HTTP    *http.Client // test hook; nil → 20s-timeout default
}

// EmailAttachment is one outbound file. Base64 wins when both fields are
// set (email.ts:360-366); entries with neither are dropped here while the
// persistence layer still records the truncated audit row.
type EmailAttachment struct {
	Filename string
	Base64   string
	Path     string
}

// ResendSendArgs is the full sendViaProvider surface (email.ts SendArgs,
// 320-367): threading ids, RFC 3834 auto-submission, reply-to rerouting,
// attachments. MessageID becomes the wire Message-ID header.
type ResendSendArgs struct {
	From          string
	To, CC, BCC   []string
	Subject, Text string
	HTML          string
	InReplyTo     string
	References    []string
	MessageID     string
	AutoSubmitted string // "" | "auto-replied" | "auto-generated"
	ReplyTo       string
	Attachments   []EmailAttachment
}

// ResendError classifies one failed send attempt.
type ResendError struct {
	Status int    // HTTP status; 0 = transport-level failure
	Body   string // truncated provider detail or Go error text
}

func (e *ResendError) Error() string {
	if e.Status == 0 {
		return "network: " + e.Body
	}
	return fmt.Sprintf("resend %d: %s", e.Status, e.Body)
}

// Retryable reports whether another attempt can plausibly succeed:
// transport failures and 429/5xx yes; validation-grade 4xx no.
func (e *ResendError) Retryable() bool {
	return e.Status == 0 || e.Status == http.StatusTooManyRequests || e.Status >= 500
}

func (s *ResendEmailSender) apiKey() string {
	if s.APIKey != "" {
		return s.APIKey
	}
	return os.Getenv("RESEND_API_KEY")
}

// Send implements the EmailSender seam used by EmailReply /
// EmailSendNew / StartEmailRetry: threading ids, no attachments.
func (s *ResendEmailSender) Send(ctx context.Context, from, subject, text string, to, cc []string, inReplyTo, references, messageID string) (string, error) {
	id, rerr := s.sendOnce(ctx, ResendSendArgs{
		From: from, To: to, CC: cc, Subject: subject, Text: text,
		InReplyTo: inReplyTo, References: splitReferences(references), MessageID: messageID,
	})
	if rerr != nil {
		return "", rerr
	}
	return id, nil
}

// SendViaProvider performs one provider round trip for the rich form.
// Like the Node original it NEVER throws: any failure comes back as a
// classified *ResendError. Accepted id = OUR pre-persisted Message-ID —
// Resend's {id} response is its internal dashboard id, not the wire id
// (email.ts:485-503).
func (s *ResendEmailSender) SendViaProvider(ctx context.Context, args ResendSendArgs) (string, *ResendError) {
	return s.sendOnce(ctx, args)
}

func (s *ResendEmailSender) sendOnce(ctx context.Context, args ResendSendArgs) (string, *ResendError) {
	key := s.apiKey()
	if key == "" {
		// Mock-mode parity (email.ts:377-399): accepted with our id.
		if args.MessageID == "" {
			args.MessageID = mintMessageID()
		}
		log.Printf("[email/mock] %s → %s · subj=%.80q", args.From, strings.Join(args.To, ","), args.Subject)
		return args.MessageID, nil
	}

	payload := map[string]any{"from": args.From, "to": args.To, "subject": args.Subject, "text": args.Text}
	if args.HTML != "" {
		payload["html"] = args.HTML
	}
	if len(args.CC) > 0 {
		payload["cc"] = args.CC
	}
	if len(args.BCC) > 0 {
		payload["bcc"] = args.BCC
	}
	if args.ReplyTo != "" {
		payload["reply_to"] = args.ReplyTo
	}
	headers := map[string]string{}
	if args.MessageID != "" {
		headers["Message-ID"] = "<" + args.MessageID + ">"
	}
	if args.InReplyTo != "" {
		headers["In-Reply-To"] = "<" + args.InReplyTo + ">"
	}
	if len(args.References) > 0 {
		parts := make([]string, 0, len(args.References))
		for _, r := range args.References {
			parts = append(parts, "<"+strings.TrimSpace(r)+">")
		}
		headers["References"] = strings.Join(parts, " ")
	}
	if args.AutoSubmitted != "" {
		headers["Auto-Submitted"] = args.AutoSubmitted
	}
	if len(headers) > 0 {
		payload["headers"] = headers
	}
	var atts []map[string]string
	for _, a := range args.Attachments {
		switch {
		case a.Base64 != "":
			atts = append(atts, map[string]string{"filename": a.Filename, "content": a.Base64})
		case a.Path != "":
			atts = append(atts, map[string]string{"filename": a.Filename, "path": a.Path})
		}
	}
	if len(atts) > 0 {
		payload["attachments"] = atts
	}

	buf, err := json.Marshal(payload)
	if err != nil {
		return "", &ResendError{Body: err.Error()}
	}
	endpoint := s.BaseURL
	if endpoint == "" {
		endpoint = defaultResendEndpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buf))
	if err != nil {
		return "", &ResendError{Body: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")

	hc := s.HTTP
	if hc == nil {
		// Cap the hop so a wedged connection cannot stall a retry tick.
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	t0 := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		metrics.Inc("email.send.fail", map[string]string{"mock": "false"})
		return "", &ResendError{Body: err.Error()}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		metrics.Inc("email.send.fail", map[string]string{"mock": "false"})
		return "", &ResendError{Status: resp.StatusCode, Body: truncate(strings.TrimSpace(string(data)), 400)}
	}
	var parsed struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &parsed)
	log.Printf("[email] resend ok provider_id=%q latency_ms=%d to_count=%d cc_count=%d attachment_count=%d",
		parsed.ID, time.Since(t0).Milliseconds(), len(args.To), len(args.CC), len(atts))
	metrics.Inc("email.send.ok", map[string]string{"mock": "false"})
	if args.MessageID == "" {
		args.MessageID = mintMessageID()
	}
	return args.MessageID, nil
}

// EmailSenderFromEnv picks the provider by RESEND_API_KEY presence fresh
// at every construction site (boot wiring): mock default, real client the
// moment the key lands.
func EmailSenderFromEnv() EmailSender {
	if os.Getenv("RESEND_API_KEY") != "" {
		return &ResendEmailSender{}
	}
	return &MockEmailSender{}
}

// splitReferences parses the flattened references field passed through
// the EmailSender seam: EmailReply joins on ",", the retry worker on "
// ", older rows may carry a JSON array string or angle-wrapped ids.
// Returns bare ids ready for <> wrapping.
func splitReferences(refs string) []string {
	refs = strings.TrimSpace(refs)
	if refs == "" {
		return nil
	}
	var fields []string
	if strings.HasPrefix(refs, "[") {
		var arr []string
		if json.Unmarshal([]byte(refs), &arr) == nil {
			fields = arr
		}
	}
	if fields == nil {
		fields = strings.FieldsFunc(refs, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n'
		})
	}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, strings.Trim(f, "<>"))
		}
	}
	return out
}

// mintMessageID fills the wire id when a caller sent without one
// (mintMessageId parity, email.ts:284-296): base36-millis + hex local
// half @ EMAIL_DOMAIN (fallback cumora.local).
func mintMessageID() string {
	dom := os.Getenv("EMAIL_DOMAIN")
	if dom == "" {
		dom = "cumora.local"
	}
	var b [11]byte
	_, _ = rand.Read(b[:])
	local := strconv.FormatInt(time.Now().UnixMilli(), 36) + "-" + hex.EncodeToString(b[:])[:22]
	return local + "@" + dom
}
