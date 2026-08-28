// ResendEmailSender tests against an httptest fake endpoint: auth
// header, headers field (Message-ID / In-Reply-To / References /
// Auto-Submitted), attachments shape, error classification with
// retryability, and mock degradation without a key. No PG. sendViaProvider
// parity: server/src/email.ts:369-507.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/metrics"
)

// fakeResend spins up a stub api.resend.com and points a sender at it.
func fakeResend(t *testing.T, status int, respond string) (*ResendEmailSender, *map[string]any, *map[string]string) {
	t.Helper()
	var gotBody map[string]any
	var gotHeaders map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emails" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		gotHeaders = map[string]string{
			"Authorization": r.Header.Get("Authorization"),
			"Content-Type":  r.Header.Get("Content-Type"),
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respond))
	}))
	t.Cleanup(srv.Close)
	return &ResendEmailSender{APIKey: "rk-test", BaseURL: srv.URL + "/emails"}, &gotBody, &gotHeaders
}

func TestResendSenderWireShape(t *testing.T) {
	s, body, headers := fakeResend(t, 200, `{"id":"prov-1"}`)
	id, err := s.Send(context.Background(),
		"Atlas <atlas@cumora.ai>", "hello", "body text",
		[]string{"a@x.com"}, []string{"cc@x.com"},
		"parent@x.com", `["r1@x.com","r2@x.com"]`, "m-123@cumora.ai")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if id != "m-123@cumora.ai" {
		t.Fatalf("smtp id = %q (must be OUR minted id, not the provider's)", id)
	}
	if (*headers)["Authorization"] != "Bearer rk-test" {
		t.Fatalf("auth = %v", *headers)
	}
	if !strings.HasPrefix((*headers)["Content-Type"], "application/json") {
		t.Fatalf("content-type = %v", (*headers)["Content-Type"])
	}
	if (*body)["from"] != "Atlas <atlas@cumora.ai>" || (*body)["subject"] != "hello" || (*body)["text"] != "body text" {
		t.Fatalf("body basics: %v", *body)
	}
	hdr, _ := (*body)["headers"].(map[string]any)
	if hdr == nil || hdr["Message-ID"] != "<m-123@cumora.ai>" || hdr["In-Reply-To"] != "<parent@x.com>" {
		t.Fatalf("threading headers: %v", hdr)
	}
	if hdr["References"] != "<r1@x.com> <r2@x.com>" {
		t.Fatalf("references: %v", hdr["References"])
	}
}

// Comma-flattened references (EmailReply joins on ",") must split into
// distinct ids, not one malformed <a,b> token.
func TestResendReferencesCommaJoined(t *testing.T) {
	s, body, _ := fakeResend(t, 200, `{"id":"p"}`)
	if _, err := s.Send(context.Background(), "f", "s", "t",
		[]string{"a@x.com"}, nil, "", "<r1@x.com>, <r2@x.com>", "m@x.com"); err != nil {
		t.Fatalf("send: %v", err)
	}
	hdr, _ := (*body)["headers"].(map[string]any)
	if hdr["References"] != "<r1@x.com> <r2@x.com>" {
		t.Fatalf("comma references: %v", hdr["References"])
	}
}

func TestResendSenderAttachments(t *testing.T) {
	s, body, _ := fakeResend(t, 200, `{"id":"p"}`)
	id, rerr := s.SendViaProvider(context.Background(), ResendSendArgs{
		From: "f@x.com", Subject: "s", Text: "t", AutoSubmitted: "auto-generated",
		To: []string{"to@x.com"}, MessageID: "mid@x.com",
		Attachments: []EmailAttachment{
			{Filename: "a.txt", Base64: "QUJD"},
			{Filename: "b.txt", Path: "https://r2/b.txt"},
			{Filename: "empty.txt"}, // neither → dropped
		},
	})
	if rerr != nil || id != "mid@x.com" {
		t.Fatalf("send: %v %q", rerr, id)
	}
	atts, _ := (*body)["attachments"].([]any)
	if len(atts) != 2 {
		t.Fatalf("attachments = %v, want 2 (neither-field entry dropped)", atts)
	}
	first, _ := atts[0].(map[string]any)
	if first["filename"] != "a.txt" || first["content"] != "QUJD" {
		t.Fatalf("base64 attachment: %v", first)
	}
	second, _ := atts[1].(map[string]any)
	if second["path"] != "https://r2/b.txt" {
		t.Fatalf("path attachment: %v", second)
	}
	hdr, _ := (*body)["headers"].(map[string]any)
	if hdr["Auto-Submitted"] != "auto-generated" {
		t.Fatalf("auto-submitted: %v", hdr)
	}
}

func TestResendSenderErrorClassification(t *testing.T) {
	metrics.ResetForTests()
	s, _, _ := fakeResend(t, 422, `{"message":"invalid to address"}`)
	_, err := s.Send(context.Background(), "f@x.com", "s", "t", []string{"bad"}, nil, "", "", "m@x.com")
	var rerr *ResendError
	if !errors.As(err, &rerr) || rerr.Status != 422 || rerr.Retryable() {
		t.Fatalf("422 must be terminal resend-class error: %v", err)
	}
	if err.Error() != "resend 422: {\"message\":\"invalid to address\"}" {
		t.Fatalf("provider reject wording: %q", err.Error())
	}

	// Retryable matrix: transport(0)/429/5xx retryable; other 4xx not.
	codes := []struct {
		code      int
		retryable bool
	}{
		{400, false}, {401, false}, {403, false}, {429, true},
		{500, true}, {503, true}, {0, true},
	}
	for _, tc := range codes {
		var e error
		switch tc.code {
		case 0:
			e = &ResendError{Status: 0, Body: "dial refused"}
		default:
			e = &ResendError{Status: tc.code, Body: "detail"}
		}
		got := e.(*ResendError).Retryable()
		if got != tc.retryable {
			t.Fatalf("status %d: retryable=%v want %v", tc.code, got, tc.retryable)
		}
	}

	// Transport failure end-to-end via an unreachable endpoint.
	unreachable := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := unreachable.URL // closed below to get connection-refused
	unreachable.Close()
	s2 := &ResendEmailSender{APIKey: "rk-test", BaseURL: url}
	_, terr := s2.Send(context.Background(), "f@x.com", "s", "t", []string{"a@x.com"}, nil, "", "", "m@x.com")
	if terr == nil || !strings.HasPrefix(terr.Error(), "network:") {
		t.Fatalf("transport failure should be network-class: %v", terr)
	}
	if !errors.As(terr, &rerr) || rerr.Status != 0 || !rerr.Retryable() {
		t.Fatalf("network classification: %#v", rerr)
	}

	rendered := metrics.Render()
	if strings.Count(rendered, `email.send.fail{mock=false}`) != 1 {
		t.Fatalf("fail counters: %s", rendered)
	}
}

func TestResendSenderDegradesWithoutKey(t *testing.T) {
	s := &ResendEmailSender{} // no key override
	t.Setenv("RESEND_API_KEY", "")
	id, err := s.Send(context.Background(), "f@x.com", "s", "t", []string{"a@x.com"}, nil, "", "", "m@x.com")
	if err != nil || id != "m@x.com" {
		t.Fatalf("no-key send should degrade to mock acceptance: %v %q", err, id)
	}
	// Factory: unset → mock.
	t.Setenv("RESEND_API_KEY", "")
	if _, ok := EmailSenderFromEnv().(*MockEmailSender); !ok {
		t.Fatal("unset RESEND_API_KEY must pick the mock")
	}
	// Factory: set → real client (bounded-read of the value is enough).
	os.Setenv("RESEND_API_KEY", "rk-live")
	defer os.Unsetenv("RESEND_API_KEY")
	picked, ok := EmailSenderFromEnv().(*ResendEmailSender)
	if !ok {
		t.Fatal("set RESEND_API_KEY must pick the real client")
	}
	if picked.apiKey() != "rk-live" {
		t.Fatalf("picked client lost the key: %q", picked.apiKey())
	}
}

// Fallback minting when no caller-supplied Message-ID exists.
func TestResendMintMessageIDFallback(t *testing.T) {
	t.Setenv("EMAIL_DOMAIN", "cumora.ai")
	s, _, _ := fakeResend(t, 200, `{"id":"p"}`)
	id, err := s.Send(context.Background(), "f", "s", "t", []string{"a@x.com"}, nil, "", "", "")
	if err != nil || !strings.HasSuffix(id, "@cumora.ai") || strings.Contains(id, "<") {
		t.Fatalf("fallback id: %q err=%v", id, err)
	}
	if refs := splitReferences("<r1@c.ai>, <r2@c.ai>"); len(refs) != 2 || refs[0] != "r1@c.ai" {
		t.Fatalf("splitReferences csv: %#v", refs)
	}
	if refs := splitReferences(`["j1@c.ai","j2@c.ai"]`); len(refs) != 2 || refs[1] != "j2@c.ai" {
		t.Fatalf("splitReferences json: %#v", refs)
	}
}
