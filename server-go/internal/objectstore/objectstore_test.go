package objectstore

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPresignPutMintsSigV4URL: with R2 config, PresignPut returns a URL
// carrying the SigV4 query params + a verifiable signature (recomputed
// from the same inputs). Moved from api/pushsend_test.go with the code.
func TestPresignPutMintsSigV4URL(t *testing.T) {
	cfg := &R2Config{AccountID: "acct", AccessKey: "ak", SecretKey: "sk", Bucket: "cgpool"}
	u, err := cfg.PresignPut("attachments/x.png", "image/png", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		t.Fatalf("missing algorithm: %s", u)
	}
	if q.Get("X-Amz-Signature") == "" || q.Get("X-Amz-Credential") == "" {
		t.Fatalf("missing signature fields: %s", u)
	}
	if !strings.Contains(q.Get("X-Amz-Credential"), "/auto/s3/aws4_request") {
		t.Fatalf("bad credential scope: %s", u)
	}
	// Verify the signature independently (signature is computed over the
	// query WITHOUT the X-Amz-Signature field itself).
	verifyQ := url.Values{}
	for k, v := range q {
		if k != "X-Amz-Signature" {
			verifyQ[k] = v
		}
	}
	amzDate := q.Get("X-Amz-Date")
	dateStamp := amzDate[:8]
	canonicalQuery := canonicalQueryString(verifyQ)
	canonicalRequest := "PUT\n" + parsed.EscapedPath() + "\n" + canonicalQuery + "\nhost:" + parsed.Host + "\n\nhost\nUNSIGNED-PAYLOAD"
	scope := dateStamp + "/auto/s3/aws4_request"
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	want := hmacSHA256Hex(cfg.SecretKey, dateStamp, "auto", "s3", sts)
	if q.Get("X-Amz-Signature") != want {
		t.Fatalf("signature mismatch:\n got %s\nwant %s", q.Get("X-Amz-Signature"), want)
	}
	t.Logf("R2 presign OK: %s", parsed.Host+parsed.Path)
}

// TestPutLocalFlatKey: local-mode Put lands a readable file under the
// configured dir with a flat "attachments-<hex>.<ext>" key (flat
// because GET /uploads/<key> rejects "/" in keys) and returns the
// matching /uploads/ URL.
func TestPutLocalFlatKey(t *testing.T) {
	dir := t.TempDir()
	s := NewLocal(dir)
	url, key, err := s.Put(t.Context(), []byte("# demo"), "md", "text/markdown")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "attachments-") || strings.Contains(key, "/") || !strings.HasSuffix(key, ".md") {
		t.Fatalf("bad key: %q", key)
	}
	if url != "/uploads/"+key {
		t.Fatalf("url %q != /uploads/%q", url, key)
	}
	data, err := os.ReadFile(filepath.Join(dir, key))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "# demo" {
		t.Fatalf("content mismatch: %q", data)
	}
}
