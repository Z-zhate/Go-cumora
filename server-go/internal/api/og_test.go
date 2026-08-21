package api

import (
	"context"
	"testing"
)

func testCtx(t *testing.T) context.Context { return context.Background() }

func TestOgURLAllowed(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		// Literal private / loopback / link-local hosts are refused.
		{"http://127.0.0.1/x", false},
		{"http://10.0.0.1/x", false},
		{"http://192.168.1.1/x", false},
		{"http://172.16.0.1/x", false},
		{"http://169.254.169.254/latest/meta-data", false}, // cloud metadata
		{"http://[::1]/x", false},
		{"http://0.0.0.0/x", false},
		// Scheme guard.
		{"ftp://example.com/x", false},
		{"file:///etc/passwd", false},
		{"not a url", false},
		{"", false},
	}
	for _, c := range cases {
		if got := ogURLAllowed(c.url); got != c.want {
			t.Errorf("ogURLAllowed(%q) = %v, want %v", c.url, got, c.want)
		}
	}
	// Public DNS name resolves to public IPs in this environment; when the
	// sandbox has no network, LookupIP fails → refused (also correct:
	// fail-closed). Either outcome is safe for the explicit public case.
	pub := ogURLAllowed("https://example.com/")
	t.Logf("public URL allowed=%v (network-dependent, both safe)", pub)
}

func TestFetchOGPreviewBlocksPrivate(t *testing.T) {
	// fetchOGPreview must return the empty fallback (never fetch) for
	// metadata / loopback targets.
	for _, u := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:8080/",
	} {
		got := fetchOGPreview(testCtx(t), u)
		if got["title"] != "" || got["description"] != "" {
			t.Errorf("fetchOGPreview(%q) leaked content: %v", u, got)
		}
	}
}
