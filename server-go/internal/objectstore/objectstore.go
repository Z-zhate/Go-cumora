// Package objectstore is the shared attachment-storage seam: local-disk
// mode (UPLOAD_DIR, served by GET /uploads/<key>) or Cloudflare R2
// (SigV4). Both internal/api (user uploads) and internal/agent
// (workspace attachment materialization) depend on it; it depends on
// neither — that's the import-cycle seam.
package objectstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxAttachmentBytes is the single 25 MiB ceiling shared by the user
// upload endpoints (searchupload.go) and agent attachment
// materialization.
const MaxAttachmentBytes = 25 * 1024 * 1024

// UploadDir is the local-mode storage root: UPLOAD_DIR env, default
// os.TempDir()/cumora-uploads (api uploadDir() parity).
func UploadDir() string {
	if d := os.Getenv("UPLOAD_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.TempDir(), "cumora-uploads")
}

// --- R2 (SigV4; router.ts / presignR2Put parity) -------------------------

// R2Config holds the R2 endpoint credentials (nil → local mode).
type R2Config struct {
	AccountID string
	AccessKey string
	SecretKey string
	Bucket    string
	PublicURL string
}

// LoadR2 resolves the R2 config from env; nil unless every core
// variable is present (local mode otherwise).
func LoadR2() *R2Config {
	c := &R2Config{
		AccountID: os.Getenv("R2_ACCOUNT_ID"),
		AccessKey: os.Getenv("R2_ACCESS_KEY_ID"),
		SecretKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
		Bucket:    os.Getenv("R2_BUCKET"),
		PublicURL: os.Getenv("R2_PUBLIC_URL"),
	}
	if c.AccountID == "" || c.AccessKey == "" || c.SecretKey == "" || c.Bucket == "" {
		return nil
	}
	return c
}

func (c *R2Config) Endpoint() string {
	if c.PublicURL != "" {
		return strings.TrimSuffix(c.PublicURL, "/")
	}
	return "https://" + c.AccountID + ".r2.cloudflarestorage.com/" + c.Bucket
}

// PresignPut returns a SigV4-signed PUT URL for the key (15-min
// expiry, matching the storage.presignPut surface). Standard SigV4
// query-param signing — no external SDK needed.
func (c *R2Config) PresignPut(key, contentType string, expiresIn time.Duration) (string, error) {
	if expiresIn <= 0 {
		expiresIn = 15 * time.Minute
	}
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	endpoint := c.Endpoint()
	parsed, err := url.Parse(endpoint + "/" + key)
	if err != nil {
		return "", err
	}
	// Canonical request (empty body PUT).
	q := parsed.Query()
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", c.AccessKey+"/"+dateStamp+"/auto/s3/aws4_request")
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", fmt.Sprint(int(expiresIn.Seconds())))
	q.Set("X-Amz-SignedHeaders", "host")
	parsed.RawQuery = q.Encode()
	// The signed payload hash must be in the query for presign (no
	// X-Amz-Content-Sha256 header needed).
	canonicalURI := parsed.EscapedPath()
	canonicalQuery := canonicalQueryString(parsed.Query())
	canonicalHeaders := "host:" + parsed.Host + "\n"
	canonicalRequest := "PUT\n" + canonicalURI + "\n" + canonicalQuery + "\n" + canonicalHeaders + "\nhost\nUNSIGNED-PAYLOAD"
	scope := dateStamp + "/auto/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	sig := hmacSHA256Hex(c.SecretKey, dateStamp, "auto", "s3", stringToSign)
	q.Set("X-Amz-Signature", sig)
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

// put uploads the bytes server-side by PUTting to a presigned URL
// (UNSIGNED-PAYLOAD presign doubles as a signed direct PUT).
func (c *R2Config) put(ctx context.Context, key string, data []byte, mime string) error {
	uploadURL, err := c.PresignPut(key, mime, 15*time.Minute)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("r2 put %s: %s %s", key, resp.Status, string(body))
	}
	return nil
}

// canonicalQueryString sorts query params by key (SigV4 requirement).
func canonicalQueryString(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(awsURIEncode(k))
		b.WriteByte('=')
		b.WriteString(awsURIEncode(q[k][0]))
	}
	return b.String()
}

func awsURIEncode(s string) string {
	// AWS SigV4: encode everything except unreserved chars.
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256Hex(secret, dateStamp, region, service, stringToSign string) string {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	return hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

// --- Put seam ------------------------------------------------------------

// Store is the put-side storage seam. Zero value is local mode over
// UploadDir().
type Store struct {
	r2       *R2Config
	localDir string
}

// NewLocal returns a local-disk store rooted at dir.
func NewLocal(dir string) *Store { return &Store{localDir: dir} }

// NewR2 returns an R2-backed store.
func NewR2(c *R2Config) *Store { return &Store{r2: c} }

// New picks the mode from env: R2 when configured, else local disk.
func New() *Store {
	if c := LoadR2(); c != nil {
		return NewR2(c)
	}
	return NewLocal(UploadDir())
}

// Put writes data under a fresh flat key (attachments-<hex>.<ext>;
// flat because GET /uploads/<key> serving rejects "/" in keys) and
// returns the public URL + storage key ready for an ApiAttachment.
func (s *Store) Put(ctx context.Context, data []byte, ext, mime string) (string, string, error) {
	if ext == "" {
		ext = "bin"
	}
	key := "attachments-" + randomHex(12) + "." + ext
	if s.r2 != nil {
		if err := s.r2.put(ctx, key, data, mime); err != nil {
			return "", "", err
		}
		base := s.r2.PublicURL
		if base == "" {
			base = s.r2.Endpoint()
		}
		return strings.TrimSuffix(base, "/") + "/" + key, key, nil
	}
	dir := s.localDir
	if dir == "" {
		dir = UploadDir()
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(filepath.Join(dir, key), data, 0644); err != nil {
		return "", "", err
	}
	return "/uploads/" + key, key, nil
}

// randomHex returns n random bytes hex-encoded (randomUploadKey style).
func randomHex(n int) string {
	var b [12]byte
	_, _ = rand.Read(b[:n])
	return hex.EncodeToString(b[:n])
}
