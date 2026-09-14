package agent

import (
	"strings"
	"testing"
)

// TestClaimProtocolNegation: generic claims must be refused with the
// exact protocol text; unclaim is a no-op. This pins the CLI contract.
func TestClaimProtocolNegation(t *testing.T) {
	text, ok := ClaimCLI()
	if ok {
		t.Fatal("claim must be an error outcome")
	}
	if !strings.Contains(text, "Claiming a turn / game slot / activity is not a thing anymore") {
		t.Fatalf("protocol text: %q", text)
	}
	if !strings.Contains(text, "cgpool card claim <cardId>") {
		t.Fatalf("must point at card claim: %q", text)
	}

	ut, ok := UnclaimCLI()
	if !ok || !strings.Contains(ut, "nothing to release") {
		t.Fatalf("unclaim no-op: %q ok=%v", ut, ok)
	}
}
