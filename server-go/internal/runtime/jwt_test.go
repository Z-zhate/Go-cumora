package runtime

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestJWTVerifyRoundtrip(t *testing.T) {
	secret := "poc-test-secret"
	tok, err := SignAgentToken(secret, "agent-1", "company-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c, err := VerifyAgentToken(secret, tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if c.Sub != "agent-1" || c.CompanyID != "company-1" || c.Scope != "agent-runner" {
		t.Fatalf("claims mismatch: %+v", c)
	}
	if c.Exp-c.Iat != int64(time.Hour.Seconds()) {
		t.Fatalf("ttl mismatch: %d", c.Exp-c.Iat)
	}
}

func TestJWTRejectsTampering(t *testing.T) {
	secret := "poc-test-secret"
	tok, _ := SignAgentToken(secret, "agent-1", "company-1", time.Hour)

	// Flip a character in the payload.
	parts := strings.Split(tok, ".")
	payload := parts[1]
	last := payload[len(payload)-1]
	repl := byte('A')
	if last == 'A' {
		repl = 'B'
	}
	flipped := payload[:len(payload)-1] + string(repl)
	tampered := parts[0] + "." + flipped + "." + parts[2]
	if _, err := VerifyAgentToken(secret, tampered); err == nil {
		t.Fatal("tampered token must be rejected")
	}

	// Wrong secret.
	if _, err := VerifyAgentToken("other-secret", tok); err == nil {
		t.Fatal("wrong secret must be rejected")
	}

	// Expired token.
	old, _ := SignAgentToken(secret, "agent-1", "company-1", -time.Minute)
	if _, err := VerifyAgentToken(secret, old); err == nil {
		t.Fatal("expired token must be rejected")
	}
}

var _ = context.Background
