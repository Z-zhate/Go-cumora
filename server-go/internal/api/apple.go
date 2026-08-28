// Sign in with Apple identity-token verification (apple.ts parity).
// Apple native sends an OIDC JWT directly; verify RS256 against Apple's
// published JWKS, then enforce issuer, bundle-id audience, subject, and
// expiry. JWKS is cached for 24h and refreshed once on an unknown kid.
package api

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

var appleJWKSURL = "https://appleid.apple.com/auth/keys"

const appleIssuer = "https://appleid.apple.com"

// AppleClaims are the trusted claims returned after verification.
type AppleClaims struct {
	Sub           string
	Email         *string
	EmailVerified bool
	PrivateEmail  bool
	Audience      string
}

type appleJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

var appleJWKSCache struct {
	sync.Mutex
	at   time.Time
	keys map[string]appleJWK
}

func b64URLDecode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}

func fetchAppleJWKS(ctx context.Context) (map[string]appleJWK, error) {
	appleJWKSCache.Lock()
	defer appleJWKSCache.Unlock()
	if appleJWKSCache.keys != nil && time.Since(appleJWKSCache.at) < 24*time.Hour {
		return appleJWKSCache.keys, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, appleJWKSURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("apple JWKS fetch %d", resp.StatusCode)
	}
	var body struct {
		Keys []appleJWK `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, err
	}
	keys := make(map[string]appleJWK, len(body.Keys))
	for _, k := range body.Keys {
		if k.Kid != "" {
			keys[k.Kid] = k
		}
	}
	appleJWKSCache.keys, appleJWKSCache.at = keys, time.Now()
	return keys, nil
}

func applePublicKey(j appleJWK) (*rsa.PublicKey, error) {
	if j.Kty != "RSA" || j.Alg != "RS256" {
		return nil, errors.New("apple signing key is not RS256 RSA")
	}
	n, err := b64URLDecode(j.N)
	if err != nil {
		return nil, err
	}
	e, err := b64URLDecode(j.E)
	if err != nil {
		return nil, err
	}
	if len(e) == 0 || len(e) > 4 {
		return nil, errors.New("invalid apple RSA exponent")
	}
	exp := 0
	for _, b := range e {
		exp = exp<<8 | int(b)
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}, nil
}

// VerifyAppleIdentityToken verifies a native Apple JWT.
func VerifyAppleIdentityToken(ctx context.Context, token string, audiences []string) (AppleClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return AppleClaims{}, errors.New("malformed apple identity_token")
	}
	headerRaw, err := b64URLDecode(parts[0])
	if err != nil {
		return AppleClaims{}, errors.New("malformed apple identity_token header")
	}
	var header struct{ Alg, Kid string }
	if json.Unmarshal(headerRaw, &header) != nil {
		return AppleClaims{}, errors.New("malformed apple identity_token header")
	}
	if header.Alg != "RS256" {
		return AppleClaims{}, fmt.Errorf("apple alg %s not supported", header.Alg)
	}
	if header.Kid == "" {
		return AppleClaims{}, errors.New("apple identity_token missing kid")
	}
	keys, err := fetchAppleJWKS(ctx)
	if err != nil {
		return AppleClaims{}, err
	}
	j, ok := keys[header.Kid]
	if !ok {
		appleJWKSCache.Lock()
		appleJWKSCache.keys = nil
		appleJWKSCache.Unlock()
		keys, err = fetchAppleJWKS(ctx)
		if err != nil {
			return AppleClaims{}, err
		}
		j, ok = keys[header.Kid]
	}
	if !ok {
		return AppleClaims{}, fmt.Errorf("apple identity_token signed with unknown key kid=%s", header.Kid)
	}
	pub, err := applePublicKey(j)
	if err != nil {
		return AppleClaims{}, err
	}
	sig, err := b64URLDecode(parts[2])
	if err != nil {
		return AppleClaims{}, errors.New("bad apple signature encoding")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return AppleClaims{}, errors.New("apple identity_token bad signature")
	}
	payload, err := b64URLDecode(parts[1])
	if err != nil {
		return AppleClaims{}, errors.New("malformed apple identity_token payload")
	}
	var raw struct {
		Iss, Aud, Sub string
		Exp, Iat      int64
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"`
		PrivateEmail  any    `json:"is_private_email"`
	}
	if json.Unmarshal(payload, &raw) != nil {
		return AppleClaims{}, errors.New("malformed apple identity_token payload")
	}
	if raw.Iss != appleIssuer {
		return AppleClaims{}, fmt.Errorf("apple iss=%s expected %s", raw.Iss, appleIssuer)
	}
	if raw.Sub == "" {
		return AppleClaims{}, errors.New("apple identity_token missing sub")
	}
	validAud := false
	for _, a := range audiences {
		if raw.Aud == a {
			validAud = true
			break
		}
	}
	if !validAud {
		return AppleClaims{}, fmt.Errorf("apple aud=%s not accepted", raw.Aud)
	}
	if raw.Exp < time.Now().Unix() {
		return AppleClaims{}, errors.New("apple identity_token expired")
	}
	var email *string
	if raw.Email != "" {
		v := strings.ToLower(raw.Email)
		email = &v
	}
	truthy := func(v any) bool { return v == true || v == "true" }
	return AppleClaims{Sub: raw.Sub, Email: email, EmailVerified: truthy(raw.EmailVerified), PrivateEmail: truthy(raw.PrivateEmail), Audience: raw.Aud}, nil
}
