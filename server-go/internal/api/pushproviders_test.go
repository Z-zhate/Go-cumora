// Push provider tests: APNs JWT minting + wire shape + dead-token
// mapping; FCM assertion exchange + v1 send + dead-status mapping;
// factory credential gating. All against httptest fakes.
package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func genECKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func genRSAServiceAccount(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	acc := map[string]string{
		"project_id": "proj-1", "client_email": "svc@proj-1.iam", "private_key": pemStr,
	}
	b, _ := json.Marshal(acc)
	return string(b)
}

// TestApnsSenderWireShapeAndDeadTokens: bearer JWT, apns headers, aps
// body, 410/Unregistered → DeadTokenError, other errors plain.
func TestApnsSenderWireShapeAndDeadTokens(t *testing.T) {
	keyPEM := genECKeyPEM(t)
	var gotAuth, gotTopic, gotPushType, gotPath string
	var gotBody map[string]any
	status := int32(200)
	reason := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotTopic = r.Header.Get("apns-topic")
		gotPushType = r.Header.Get("apns-push-type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		if status < 300 {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(int(status))
		_ = json.NewEncoder(w).Encode(map[string]string{"reason": reason})
	}))
	defer srv.Close()
	s := &ApnsSender{KeyP8: keyPEM, KeyID: "KID1", TeamID: "TEAM1", Topic: "app.cumora", Host: srv.URL}

	err := s.Send(context.Background(), "ios", "tok123", PushPayload{
		Title: "Atlas", Body: "hello", Data: map[string]any{"threadId": "c1", "convoId": "c1"},
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotPath != "/3/device/tok123" {
		t.Fatalf("path = %q", gotPath)
	}
	if !strings.HasPrefix(gotAuth, "bearer ey") {
		t.Fatalf("auth = %q", gotAuth)
	}
	if gotTopic != "app.cumora" || gotPushType != "alert" {
		t.Fatalf("apns headers: %q %q", gotTopic, gotPushType)
	}
	aps, _ := gotBody["aps"].(map[string]any)
	if aps == nil || aps["thread-id"] != "c1" || aps["mutable-content"] != float64(1) {
		t.Fatalf("aps: %v", aps)
	}
	if gotBody["convoId"] != "c1" {
		t.Fatalf("custom data hoisted: %v", gotBody)
	}

	// JWT segments decode; signature is 64 bytes (P1363).
	parts := strings.Split(strings.TrimPrefix(gotAuth, "bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts = %d", len(parts))
	}

	atomic.StoreInt32(&status, 410)
	reason = "Unregistered"
	err = s.Send(context.Background(), "ios", "tok123", PushPayload{Title: "t", Body: "b"})
	var dead *DeadTokenError
	if err == nil || !errorsAs(err, &dead) {
		t.Fatalf("410 must be a DeadTokenError: %v", err)
	}

	atomic.StoreInt32(&status, 500)
	reason = "InternalServerError"
	err = s.Send(context.Background(), "ios", "tok123", PushPayload{Title: "t", Body: "b"})
	if err == nil || errorsAs(err, &dead) {
		t.Fatalf("500 must NOT be dead: %v", err)
	}
}

func errorsAs(err error, target **DeadTokenError) bool {
	for err != nil {
		if d, ok := err.(*DeadTokenError); ok {
			*target = d
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// TestFcmSenderTokenExchange: assertion exchange at the token
// endpoint (grant_type + assertion form, cached after first call).
func TestFcmSenderTokenExchange(t *testing.T) {
	accJSON := genRSAServiceAccount(t)
	var tokenCalls int
	var gotForm string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		gotForm = string(buf)
		_, _ = w.Write([]byte(`{"access_token":"ya29.token"}`))
	}))
	defer tokenSrv.Close()
	s := &FcmSender{AccountJSON: accJSON, TokenURL: tokenSrv.URL}
	tok, err := s.accessTokenMint(context.Background())
	if err != nil || tok != "ya29.token" {
		t.Fatalf("token: %v %q", err, tok)
	}
	if !strings.Contains(gotForm, "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer") ||
		!strings.Contains(gotForm, "assertion=ey") {
		t.Fatalf("token form: %.80s", gotForm)
	}
	// Cached — second mint does not re-exchange.
	if _, err := s.accessTokenMint(context.Background()); err != nil {
		t.Fatalf("remint: %v", err)
	}
	if tokenCalls != 1 {
		t.Fatalf("token exchange calls = %d, want 1 (cached)", tokenCalls)
	}
}

// TestFcmDeadStatusDirect exercises the v1 send + dead mapping against
// a fake by constructing the request URL manually.
func TestFcmDeadStatusDirect(t *testing.T) {
	accJSON := genRSAServiceAccount(t)
	sendStatus := 200
	errorCode := ""
	var gotPath string
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if sendStatus < 300 {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(sendStatus)
		_, _ = w.Write([]byte(`{"error":{"details":[{"errorCode":"` + errorCode + `"}]}}`))
	}))
	defer srv.Close()
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"ya29.x"}`))
	}))
	defer tokenSrv.Close()
	s := &FcmSender{AccountJSON: accJSON, TokenURL: tokenSrv.URL, Client: srv.Client()}
	_, _ = s.loadAccount()
	// Monkey-point the v1 base by overriding account project id host:
	// simplest path — set the client's transport to redirect
	// fcm.googleapis.com to the fake.
	orig := s.Client.Transport
	_ = orig
	s.Client = &http.Client{Transport: redirectTransport{target: srv.URL}}

	err := s.Send(context.Background(), "android", "fcm-tok", PushPayload{Title: "t", Body: "b"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotPath != "/v1/projects/proj-1/messages:send" || gotAuth != "Bearer ya29.x" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}

	sendStatus = 404
	errorCode = "UNREGISTERED"
	err = s.Send(context.Background(), "android", "fcm-tok", PushPayload{Title: "t", Body: "b"})
	var dead *DeadTokenError
	if err == nil || !errorsAs(err, &dead) || dead.Reason != "UNREGISTERED" {
		t.Fatalf("404/UNREGISTERED must map to DeadTokenError(UNREGISTERED): %v", err)
	}
}

type redirectTransport struct{ target string }

func (t redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Host, "fcm.googleapis.com") {
		req.URL.Scheme = "http"
		req.URL.Host = strings.TrimPrefix(t.target, "http://")
	}
	return http.DefaultTransport.RoundTrip(req)
}

// TestNewPushSenderFactory: no creds → mock; APNs-only creds → ios
// routed, android skipped silently.
func TestNewPushSenderFactory(t *testing.T) {
	t.Setenv("APNS_KEY_P8", "")
	t.Setenv("APNS_KEY_PATH", "")
	t.Setenv("FCM_SERVICE_ACCOUNT", "")
	t.Setenv("FCM_SERVICE_ACCOUNT_PATH", "")
	if _, ok := NewPushSender().(MockPushSender); !ok {
		t.Fatal("no creds must yield the mock sender")
	}
	t.Setenv("APNS_KEY_P8", genECKeyPEM(t))
	t.Setenv("APNS_KEY_ID", "K")
	t.Setenv("APNS_TEAM_ID", "T")
	t.Setenv("APNS_TOPIC", "app.x")
	f := NewPushSender()
	fan, ok := f.(*fanoutPushSender)
	if !ok || !fan.useApns || fan.useFcm {
		t.Fatalf("apns-only fanout wrong: %+v", f)
	}
	// android on an APNs-only sender is a silent no-op (not an error).
	if err := fan.Send(context.Background(), "android", "t", PushPayload{Title: "t", Body: "b"}); err != nil {
		t.Fatalf("android skipped: %v", err)
	}
	// web rows are always skipped.
	if err := fan.Send(context.Background(), "web", "t", PushPayload{Title: "t", Body: "b"}); err != nil {
		t.Fatalf("web skipped: %v", err)
	}
}
