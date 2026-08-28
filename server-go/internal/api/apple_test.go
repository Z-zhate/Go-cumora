package api

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVerifyAppleIdentityToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "kid-test"})
	claims, _ := json.Marshal(map[string]any{"iss": appleIssuer, "aud": "io.cumora.app", "sub": "apple-sub", "exp": time.Now().Add(time.Hour).Unix(), "email": "User@privaterelay.appleid.com", "email_verified": "true", "is_private_email": "true"})
	input := b64(header) + "." + b64(claims)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	token := input + "." + b64(sig)
	jwk := map[string]any{"kty": "RSA", "kid": "kid-test", "use": "sig", "alg": "RS256", "n": b64(key.N.Bytes()), "e": b64([]byte{1, 0, 1})}
	// Note: n/e are base64url; the test server's JWK is enough to verify.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{jwk}})
	}))
	defer srv.Close()
	oldURL := appleJWKSURL
	oldAt, oldKeys := appleJWKSCache.at, appleJWKSCache.keys
	appleJWKSURL = srv.URL
	appleJWKSCache.keys = nil
	t.Cleanup(func() { appleJWKSURL = oldURL; appleJWKSCache.at = oldAt; appleJWKSCache.keys = oldKeys })
	got, err := VerifyAppleIdentityToken(context.Background(), token, []string{"io.cumora.app"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Sub != "apple-sub" || got.Email == nil || *got.Email != "user@privaterelay.appleid.com" || !got.EmailVerified || !got.PrivateEmail {
		t.Fatalf("claims=%+v", got)
	}
	if _, err := VerifyAppleIdentityToken(context.Background(), token, []string{"wrong"}); err == nil {
		t.Fatal("wrong audience accepted")
	}
	badToken := input + "." + b64(append([]byte{sig[0] ^ 1}, sig[1:]...))
	if _, err := VerifyAppleIdentityToken(context.Background(), badToken, []string{"io.cumora.app"}); err == nil {
		t.Fatal("bad signature accepted")
	}
}
