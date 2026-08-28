// Real push providers (push.ts + fcm.ts parity):
//
//   - ApnsSender: ES256 JWT provider token (header {alg,kid,typ},
//     claims {iss,iat}, IEEE-P1363 r||s signature — NOT DER), bearer
//     auth over HTTP/2 (net/http negotiates h2 via ALPN on https),
//     apns-topic/push-type/priority headers, dead-token set
//     {BadDeviceToken, Unregistered, ExpiredToken, DeviceTokenNotForTopic}
//   - 410 → DeadTokenError.
//   - FcmSender: service-account RS256 assertion exchanged at Google's
//     token endpoint (cached 50 min), v1 messages:send with android
//     priority=high + tag collapse, dead statuses
//     {UNREGISTERED, INVALID_ARGUMENT, NOT_FOUND, SENDER_ID_MISMATCH}
//   - 404 → DeadTokenError.
//
// Web Push: Node has NO web-push/VAPID code (push.ts skips 'web'
// device rows) — parity = skip, so no web sender here either.
//
// Credentials are read from env per-call so operators can rotate
// without restart; absent credentials → NewPushSender returns the
// mock and PushSender configured flag reports false.
package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// DeadTokenError marks a provider-declared permanently-invalid token.
// The caller (SendPush sweep) reacts by stamping disabled_at so the
// audit trail survives (push.ts DEAD_REASONS / fcm DEAD_STATUSES).
type DeadTokenError struct {
	Reason string
}

func (e *DeadTokenError) Error() string { return "dead token: " + e.Reason }

// apnsDeadReasons is the APNs dead set (push.ts:190).
var apnsDeadReasons = map[string]bool{
	"BadDeviceToken": true, "Unregistered": true,
	"ExpiredToken": true, "DeviceTokenNotForTopic": true,
}

// fcmDeadStatuses is the FCM dead set (fcm.ts:150).
var fcmDeadStatuses = map[string]bool{
	"UNREGISTERED": true, "INVALID_ARGUMENT": true,
	"NOT_FOUND": true, "SENDER_ID_MISMATCH": true,
}

// --- APNs -------------------------------------------------------------------

// ApnsSender sends over APNs HTTP/2.
type ApnsSender struct {
	// KeyP8 is the .p8 private key PEM (env APNS_KEY_P8 or file
	// APNS_KEY_PATH).
	KeyP8 string
	// KeyID / TeamID / Topic from the developer account.
	KeyID, TeamID, Topic string
	// Host defaults to api.push.apple.com (sandbox via APNS_SANDBOX=1).
	Host   string
	Client *http.Client

	mu    sync.Mutex
	jwt   string
	mints time.Time
}

func (s *ApnsSender) keyPEM() string {
	if s.KeyP8 != "" {
		return s.KeyP8
	}
	if p := os.Getenv("APNS_KEY_P8"); p != "" {
		return p
	}
	if path := os.Getenv("APNS_KEY_PATH"); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
	}
	return ""
}

func (s *ApnsSender) creds() (key, keyID, teamID, topic string) {
	return s.keyPEM(),
		envNonEmpty(s.KeyID, os.Getenv("APNS_KEY_ID")),
		envNonEmpty(s.TeamID, os.Getenv("APNS_TEAM_ID")),
		envNonEmpty(s.Topic, os.Getenv("APNS_TOPIC"))
}

func (s *ApnsSender) host() string {
	if s.Host != "" {
		return s.Host
	}
	if os.Getenv("APNS_SANDBOX") == "1" {
		return "https://api.sandbox.push.apple.com"
	}
	return "https://api.push.apple.com"
}

func b64url(b []byte) string {
	return strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(base64.StdEncoding.EncodeToString(b))
}

// parseECDSAKey decodes a PKCS8 PEM elliptic key.
func parseECDSAKey(pemStr string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("no PEM block in APNs key")
	}
	if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("APNs key is not ECDSA")
	}
	return ec, nil
}

// mintJWT produces the ES256 provider token with IEEE-P1363 signature
// (push.ts mintJwt parity; refresh well under Apple's 60-min cap).
func (s *ApnsSender) mintJWT(key *ecdsa.PrivateKey, keyID, teamID string) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": keyID, "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{"iss": teamID, "iat": time.Now().Unix()})
	signingInput := b64url(header) + "." + b64url(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, ss, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	// P1363: raw r||s, each exactly 32 bytes.
	rb := pad32(r.Bytes())
	sb := pad32(ss.Bytes())
	sig := append(append([]byte{}, rb...), sb...)
	return signingInput + "." + b64url(sig), nil
}

func pad32(b []byte) []byte {
	if len(b) >= 32 {
		return b[len(b)-32:]
	}
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

// token returns the cached provider JWT (50 min TTL parity).
func (s *ApnsSender) token() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jwt != "" && time.Since(s.mints) < 50*time.Minute {
		return s.jwt, nil
	}
	keyPEM, keyID, teamID, _ := s.creds()
	if keyPEM == "" || keyID == "" || teamID == "" {
		return "", errors.New("apns not configured")
	}
	key, err := parseECDSAKey(keyPEM)
	if err != nil {
		return "", err
	}
	jwt, err := s.mintJWT(key, keyID, teamID)
	if err != nil {
		return "", err
	}
	s.jwt, s.mints = jwt, time.Now()
	return jwt, nil
}

// Configured reports whether APNs credentials are all present.
func (s *ApnsSender) Configured() bool {
	keyPEM, keyID, teamID, topic := s.creds()
	return keyPEM != "" && keyID != "" && teamID != "" && topic != ""
}

// Send posts one alert to /3/device/<token>.
func (s *ApnsSender) Send(ctx context.Context, _, token string, p PushPayload) error {
	jwt, err := s.token()
	if err != nil {
		return err
	}
	_, _, _, topic := s.creds()
	aps := map[string]any{
		"alert":           map[string]string{"title": p.Title, "body": p.Body},
		"sound":           "default",
		"mutable-content": 1,
		"thread-id":       p.Data["threadId"],
	}
	apsAny := map[string]any{
		"alert": aps["alert"], "sound": "default", "mutable-content": 1,
	}
	if tid, ok := p.Data["threadId"]; ok && tid != nil {
		apsAny["thread-id"] = fmt.Sprint(tid)
	}
	bodyMap := map[string]any{"aps": apsAny}
	for k, v := range p.Data {
		if k != "threadId" && v != nil {
			bodyMap[k] = v
		}
	}
	body, _ := json.Marshal(bodyMap)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.host()+"/3/device/"+token, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("Content-Type", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("apns transport: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var e struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(data, &e)
	if resp.StatusCode == 410 || apnsDeadReasons[e.Reason] {
		return &DeadTokenError{Reason: e.Reason}
	}
	return fmt.Errorf("apns %d: %s", resp.StatusCode, e.Reason)
}

// --- FCM ----------------------------------------------------------------------

// fcmServiceAccount is the parsed service-account JSON.
type fcmServiceAccount struct {
	ProjectID  string `json:"project_id"`
	ClientMail string `json:"client_email"`
	PrivateKey string `json:"private_key"`
}

// FcmSender sends via FCM HTTP v1.
type FcmSender struct {
	// AccountJSON is the service-account JSON (env FCM_SERVICE_ACCOUNT
	// or file FCM_SERVICE_ACCOUNT_PATH).
	AccountJSON string
	Client      *http.Client
	// TokenURL / FCMBase overridable for tests.
	TokenURL string

	mu          sync.Mutex
	account     *fcmServiceAccount
	accessToken string
	mints       time.Time
}

func (s *FcmSender) accountJSON() string {
	if s.AccountJSON != "" {
		return s.AccountJSON
	}
	if v := os.Getenv("FCM_SERVICE_ACCOUNT"); v != "" {
		return v
	}
	if path := os.Getenv("FCM_SERVICE_ACCOUNT_PATH"); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			return string(b)
		}
	}
	return ""
}

func (s *FcmSender) tokenURL() string {
	if s.TokenURL != "" {
		return s.TokenURL
	}
	return "https://oauth2.googleapis.com/token"
}

// loadAccount parses + caches the service account.
func (s *FcmSender) loadAccount() (*fcmServiceAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.account != nil {
		return s.account, nil
	}
	raw := s.accountJSON()
	if raw == "" {
		return nil, errors.New("fcm not configured")
	}
	var acc fcmServiceAccount
	if err := json.Unmarshal([]byte(raw), &acc); err != nil {
		return nil, fmt.Errorf("fcm service account: %w", err)
	}
	if acc.ProjectID == "" || acc.ClientMail == "" || acc.PrivateKey == "" {
		return nil, errors.New("fcm service account incomplete")
	}
	s.account = &acc
	return s.account, nil
}

// accessTokenMint builds the RS256 assertion and exchanges it
// (fcm.ts getAccessToken parity, 50 min cache).
func (s *FcmSender) accessTokenMint(ctx context.Context) (string, error) {
	s.mu.Lock()
	if s.accessToken != "" && time.Since(s.mints) < 50*time.Minute {
		tok := s.accessToken
		s.mu.Unlock()
		return tok, nil
	}
	s.mu.Unlock()
	// loadAccount takes the same mutex; never call it while holding it.
	acc, err := s.loadAccount()
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode([]byte(acc.PrivateKey))
	if block == nil {
		return "", errors.New("fcm private key: no PEM block")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return "", errors.New("fcm key not RSA")
		}
		key = rk
	} else {
		rk, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return "", err
		}
		key = rk
	}
	now := time.Now().Unix()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": acc.ClientMail, "scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud": s.tokenURL(), "iat": now, "exp": now + 3600,
	})
	signingInput := b64url(header) + "." + b64url(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	assertion := signingInput + "." + b64url(sig)
	form := "grant_type=" + urlEncode("urn:ietf:params:oauth:grant-type:jwt-bearer") +
		"&assertion=" + urlEncode(assertion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL(), strings.NewReader(form))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("fcm token endpoint: %v", err)
	}
	s.mu.Lock()
	s.accessToken, s.mints = out.AccessToken, time.Now()
	s.mu.Unlock()
	return out.AccessToken, nil
}

// Configured reports whether the FCM service account is present.
func (s *FcmSender) Configured() bool {
	_, err := s.loadAccount()
	return err == nil
}

// Send posts one v1 message.
func (s *FcmSender) Send(ctx context.Context, _, token string, p PushPayload) error {
	acc, err := s.loadAccount()
	if err != nil {
		return err
	}
	access, err := s.accessTokenMint(ctx)
	if err != nil {
		return err
	}
	data := map[string]string{}
	for k, v := range p.Data {
		if v != nil {
			data[k] = fmt.Sprint(v)
		}
	}
	android := map[string]any{
		"priority":     "high",
		"notification": map[string]any{"sound": "default"},
	}
	if tid, ok := p.Data["threadId"]; ok && tid != nil {
		android["notification"].(map[string]any)["tag"] = fmt.Sprint(tid)
	}
	message := map[string]any{
		"token":        token,
		"notification": map[string]string{"title": p.Title, "body": p.Body},
		"data":         data,
		"android":      android,
	}
	body, _ := json.Marshal(map[string]any{"message": message})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://fcm.googleapis.com/v1/projects/"+acc.ProjectID+"/messages:send",
		bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fcm transport: %w", err)
	}
	defer resp.Body.Close()
	data2, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data2, &e)
	reason := e.Error.Status
	for _, d := range e.Error.Details {
		if d.ErrorCode != "" {
			reason = d.ErrorCode
			break
		}
	}
	if resp.StatusCode == 404 || fcmDeadStatuses[reason] {
		return &DeadTokenError{Reason: reason}
	}
	return fmt.Errorf("fcm %d: %s", resp.StatusCode, reason)
}

// --- factory -------------------------------------------------------------------

// NewPushSender builds the production sender from env: APNs + FCM
// credentials present → a fan-out sender covering both; none → mock.
// Web platform rows are skipped by SendPush's platform filter (Node
// parity: no web-push transport exists).
func NewPushSender() PushSender {
	apns := &ApnsSender{}
	fcm := &FcmSender{}
	a, f := apns.Configured(), fcm.Configured()
	if !a && !f {
		return MockPushSender{}
	}
	return &fanoutPushSender{apns: apns, useApns: a, fcm: fcm, useFcm: f}
}

type fanoutPushSender struct {
	apns    *ApnsSender
	useApns bool
	fcm     *FcmSender
	useFcm  bool
}

func (f *fanoutPushSender) Send(ctx context.Context, platform, token string, p PushPayload) error {
	switch platform {
	case "ios":
		if !f.useApns {
			return nil
		}
		return f.apns.Send(ctx, platform, token, p)
	case "android":
		if !f.useFcm {
			return nil
		}
		return f.fcm.Send(ctx, platform, token, p)
	default:
		return nil // web: skipped (Node parity)
	}
}

func envNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func urlEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
