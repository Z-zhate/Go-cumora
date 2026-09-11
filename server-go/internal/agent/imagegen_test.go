package agent

import (
	"strings"
	"testing"
)

func TestParseDashScopeImageURL(t *testing.T) {
	body := `{"output":{"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":"hi"},{"type":"image","image":"https://example.com/a.png"}]}}]},"request_id":"x"}`
	u, err := parseDashScopeImageURL([]byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if u != "https://example.com/a.png" {
		t.Fatalf("url = %q", u)
	}
	if _, err := parseDashScopeImageURL([]byte(`{"output":{"choices":[]}}`)); err == nil {
		t.Fatal("expected error for imageless response")
	}
	if _, err := parseDashScopeImageURL([]byte(`not json`)); err == nil {
		t.Fatal("expected error for malformed body")
	}
}

func TestImageGenSize(t *testing.T) {
	if imageGenSize("wide") != "1664*928" {
		t.Fatal("wide")
	}
	if imageGenSize("tall") != "928*1664" {
		t.Fatal("tall")
	}
	if imageGenSize("") != "1328*1328" || imageGenSize("bogus") != "1328*1328" {
		t.Fatal("default square")
	}
}

func TestStripImageGenFlags(t *testing.T) {
	got := stripImageGenFlags([]string{"a", "cat", "--json", "--as", "someone", "--size", "wide"})
	// --size is unknown here on purpose: stripReplyFlags owns it upstream.
	// This helper only drops --json / --as <id>.
	joined := strings.Join(got, " ")
	if strings.Contains(joined, "--json") || strings.Contains(joined, "--as") || strings.Contains(joined, "someone") {
		t.Fatalf("leaked flags: %q", joined)
	}
}

func TestGenerateImageNeedsKey(t *testing.T) {
	t.Setenv("DASHSCOPE_API_KEY", "")
	if _, _, err := GenerateImage(t.Context(), "a cat", ""); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("expected not-configured error, got %v", err)
	}
}
