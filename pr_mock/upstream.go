package main

// Client for the real 舆情分析平台 (元舆) upstream API.
//
// The mirror never authenticates callers: it holds ONE API key
// (YUANYU_API_KEY) server-side so pods don't each carry the real credential.
// A caller-supplied Authorization header is ignored on purpose when a
// server-side key exists — forwarding it would spend whatever credential a pod
// happens to hold and would leak that header upstream.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// errNoAPIKey is the boundary case: no server-side key and no caller key.
var errNoAPIKey = errors.New("upstream api key not configured")

type upstream struct {
	base string
	key  string

	// plain is for ordinary request/response calls: hard timeout.
	plain *http.Client
	// stream has no total deadline (an SSE report can run minutes) but caps
	// time-to-first-byte at 60s so a black-holed connection fails loudly.
	stream *http.Client
}

// defaultStreamHeaderTimeout is the first-byte budget for an SSE call. A cold
// report generation spends tens of seconds on aggregation + LLM before the first
// frame; measured TTFB is ~29s, so 180s leaves room without hanging forever on a
// truly dead connection.
const defaultStreamHeaderTimeout = 180 * time.Second

func newUpstream(base, key string, timeout time.Duration, streamHeaderTimeout time.Duration) *upstream {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if streamHeaderTimeout <= 0 {
		streamHeaderTimeout = defaultStreamHeaderTimeout
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &upstream{
		base:  strings.TrimRight(base, "/"),
		key:   key,
		plain: &http.Client{Timeout: timeout, CheckRedirect: noRedirect},
		stream: &http.Client{
			Timeout:       0,
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				ResponseHeaderTimeout: streamHeaderTimeout,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
}

// target builds the absolute upstream URL. query must already be encoded.
func (u *upstream) target(path, query string) string {
	if query == "" {
		return u.base + path
	}
	return u.base + path + "?" + query
}

// apiKey resolves the credential for one call: the server-side key wins; only
// when it is unset may a caller-supplied bearer token through. Empty means the
// mirror cannot call upstream at all.
func (u *upstream) apiKey(callerAuth string) (string, error) {
	if u.key != "" {
		return u.key, nil
	}
	if tok := strings.TrimSpace(strings.TrimPrefix(callerAuth, "Bearer ")); tok != "" {
		return tok, nil
	}
	return "", errNoAPIKey
}

// newRequest builds the outbound request. body may be nil.
func (u *upstream) newRequest(ctx context.Context, method, path, query, contentType, callerAuth string, body []byte) (*http.Request, error) {
	key, err := u.apiKey(callerAuth)
	if err != nil {
		return nil, err
	}
	var rdr io.Reader
	if len(body) > 0 {
		rdr = strings.NewReader(string(body))
	}
	raw := u.target(path, query)
	if _, perr := url.Parse(raw); perr != nil {
		return nil, fmt.Errorf("bad upstream url: %w", perr)
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// do performs a buffered call. Reads are retried once through a 429 (the
// platform allows 120 req/min and the mirror fans in every pod); writes are
// NOT retried — replaying "create task" or "generate report" could double-spend
// the order quota.
func (u *upstream) do(ctx context.Context, method, path, query, contentType, callerAuth string, body []byte, retry bool) (*http.Response, []byte, error) {
	res, payload, err := u.once(ctx, u.plain, method, path, query, contentType, callerAuth, body)
	if err == nil && res.StatusCode == http.StatusTooManyRequests && retry {
		select {
		case <-time.After(retryAfter(res)):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		res, payload, err = u.once(ctx, u.plain, method, path, query, contentType, callerAuth, body)
	}
	return res, payload, err
}

// openStream starts an SSE call and hands back the live response. The caller
// owns closing the body.
func (u *upstream) openStream(ctx context.Context, method, path, query, contentType, callerAuth string, body []byte) (*http.Response, error) {
	req, err := u.newRequest(ctx, method, path, query, contentType, callerAuth, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	return u.stream.Do(req)
}

// once is a single buffered round trip; the whole body is read so the
// connection can be reused and the caller can decide on caching.
func (u *upstream) once(ctx context.Context, client *http.Client, method, path, query, contentType, callerAuth string, body []byte) (*http.Response, []byte, error) {
	req, err := u.newRequest(ctx, method, path, query, contentType, callerAuth, body)
	if err != nil {
		return nil, nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(res.Body, maxUpstreamBody))
	if err != nil {
		return res, nil, err
	}
	return res, payload, nil
}

// retryAfter reads the Retry-After header, falling back to 1s. Only the
// delta-seconds form is honoured; the HTTP-date form would require clock
// agreement with the upstream, which is not worth the failure mode.
func retryAfter(res *http.Response) time.Duration {
	if res == nil {
		return time.Second
	}
	v := strings.TrimSpace(res.Header.Get("Retry-After"))
	if v == "" {
		return time.Second
	}
	var secs int
	if _, err := fmt.Sscanf(v, "%d", &secs); err != nil || secs < 0 {
		return time.Second // absent or HTTP-date form: use the default
	}
	if secs > 10 {
		secs = 10 // never block a caller's request on a long upstream backoff
	}
	return time.Duration(secs) * time.Second
}
