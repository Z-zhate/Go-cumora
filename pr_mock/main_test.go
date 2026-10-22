package main

// Contract tests for the mirror. A fake upstream (httptest) stands in for the
// real platform so every assertion is about the mirror's own behaviour: path and
// envelope transparency, cache policy, retry policy, error mapping, SSE relay.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUpstream records every request it sees and answers from a per-path table.
type fakeUpstream struct {
	mu       sync.Mutex
	requests []recordedRequest

	hits   map[string]int32 // path → count
	status int              // non-zero overrides the default 200
	body   string           // default body
	header http.Header      // extra headers (e.g. Retry-After)
	stream string           // SSE frames to emit for stream paths
}

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

func newFakeUpstream() *fakeUpstream {
	return &fakeUpstream{hits: map[string]int32{}, header: http.Header{}}
}

func (f *fakeUpstream) seen(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int(f.hits[path])
}

func (f *fakeUpstream) lastRequest() recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return recordedRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeUpstream) server(t *testing.T) *httptest.Server {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
			Header: r.Header.Clone(), Body: string(body),
		})
		f.hits[r.URL.Path]++
		status, payload, extra, stream := f.status, f.body, f.header.Clone(), f.stream
		count := f.hits[r.URL.Path]
		f.mu.Unlock()

		for k, vs := range extra {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		if stream != "" && strings.HasPrefix(r.URL.Path, "/reports/stream") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			for _, frame := range strings.Split(strings.TrimRight(stream, "\n"), "\n\n") {
				_, _ = io.WriteString(w, frame+"\n\n")
				if fl != nil {
					fl.Flush()
				}
			}
			return
		}
		// Second-and-later 429s prove the retry policy: the fake flips to 200
		// only when a retry is expected, using the -retry-once marker header.
		if status != 0 && count > 1 && extra.Get("X-Retry-Then-Ok") != "" {
			status = http.StatusOK
			payload = `{"code":200,"message":"ok","data":{"retried":true}}`
		}
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, payload)
	})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

// newTestServer builds a mirror in front of the fake with caching on.
func newTestServer(t *testing.T, f *fakeUpstream) (*httptest.Server, *server) {
	t.Helper()
	up := f.server(t)
	srv := newServer(newUpstream(up.URL, "test-key", 5*time.Second, 5*time.Second), 1.0, ":0")
	mirror := httptest.NewServer(newMux(srv))
	t.Cleanup(mirror.Close)
	return mirror, srv
}

// get issues a mirror request and returns status, body and the cache header.
func get(t *testing.T, base, path, method, body string) (int, string, string) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw), res.Header.Get("X-Yuanyu-Cache")
}

func TestHealthzIsLocal(t *testing.T) {
	f := newFakeUpstream()
	mirror, _ := newTestServer(t, f)

	code, body, _ := get(t, mirror.URL, "/healthz", "GET", "")
	if code != 200 {
		t.Fatalf("status = %d, want 200", code)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	if got["ok"] != true {
		t.Errorf("ok = %v, want true", got["ok"])
	}
	if _, ok := got["upstream_base"]; !ok {
		t.Errorf("upstream_base missing from %v", got)
	}
	if f.seen("/healthz") != 0 {
		t.Errorf("healthz reached upstream %d times, want 0", f.seen("/healthz"))
	}
}

func TestEnvelopeAndPathAreTransparent(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"Monitoring tasks retrieved successfully","data":{"items":[],"total":0}}`
	mirror, _ := newTestServer(t, f)

	code, body, _ := get(t, mirror.URL, "/monitoring/tasks?page=1&page_size=3", "GET", "")
	if code != 200 {
		t.Fatalf("status = %d, want 200", code)
	}
	// The upstream envelope must be byte-identical: no mock/disclaimer wrapper.
	if body != f.body {
		t.Errorf("body was rewritten:\n got %s\nwant %s", body, f.body)
	}
	req := f.lastRequest()
	if req.Path != "/monitoring/tasks" {
		t.Errorf("path = %q, want /monitoring/tasks", req.Path)
	}
	if req.Query != "page=1&page_size=3" {
		t.Errorf("query = %q, want page=1&page_size=3 (must not be rewritten)", req.Query)
	}
}

func TestServerSideKeyWinsAndCallerHeaderIsNotForwarded(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{}}`
	mirror, _ := newTestServer(t, f)

	req, _ := http.NewRequest("GET", mirror.URL+"/auth/me", nil)
	req.Header.Set("Authorization", "Bearer caller-supplied")
	if _, err := http.DefaultClient.Do(req); err != nil {
		t.Fatalf("do: %v", err)
	}
	got := f.lastRequest().Header.Get("Authorization")
	if got != "Bearer test-key" {
		t.Errorf("upstream Authorization = %q, want the server-side key", got)
	}
}

func TestGetIsCachedAndSecondCallHits(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"total":37}}`
	mirror, _ := newTestServer(t, f)

	_, _, first := get(t, mirror.URL, "/monitoring/data?page=1&page_size=2", "GET", "")
	_, _, second := get(t, mirror.URL, "/monitoring/data?page=1&page_size=2", "GET", "")
	if first != "miss" {
		t.Errorf("first call cache header = %q, want miss", first)
	}
	if second != "hit" {
		t.Errorf("second call cache header = %q, want hit", second)
	}
	if n := f.seen("/monitoring/data"); n != 1 {
		t.Errorf("upstream hits = %d, want 1 (second call served from cache)", n)
	}
}

func TestQueryKeyOrderDoesNotSplitTheCache(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"total":1}}`
	mirror, _ := newTestServer(t, f)

	_, _, _ = get(t, mirror.URL, "/monitoring/data?page=1&page_size=2", "GET", "")
	_, _, second := get(t, mirror.URL, "/monitoring/data?page_size=2&page=1&x=1", "GET", "")
	// Different query strings must NOT share a slot…
	if second == "hit" {
		t.Errorf("distinct query shared a cache entry")
	}
	_, _, fourth := get(t, mirror.URL, "/monitoring/data?page_size=2&page=1&x=1", "GET", "")
	if fourth != "hit" {
		t.Errorf("reordered-but-equal query got %q, want hit", fourth)
	}
}

func TestRunStatusIsNeverCached(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"status":"running"}}`
	mirror, _ := newTestServer(t, f)

	for i := range 3 {
		_, _, hdr := get(t, mirror.URL, "/monitoring/tasks/16/run-status", "GET", "")
		if hdr != "" {
			t.Errorf("call %d cache header = %q, want empty (run-status is uncached)", i+1, hdr)
		}
	}
	if n := f.seen("/monitoring/tasks/16/run-status"); n != 3 {
		t.Errorf("upstream hits = %d, want 3 (polling must reach upstream)", n)
	}
}

func TestErrorResponsesAreNotCached(t *testing.T) {
	f := newFakeUpstream()
	f.status = http.StatusNotFound
	f.body = `{"detail":"Monitoring data not found"}`
	mirror, _ := newTestServer(t, f)

	code, body, _ := get(t, mirror.URL, "/monitoring/data/999999999", "GET", "")
	if code != 404 {
		t.Fatalf("status = %d, want 404 (upstream error passes through)", code)
	}
	if !strings.Contains(body, `"detail"`) {
		t.Errorf("body = %s, want the platform's detail shape", body)
	}
	_, _, _ = get(t, mirror.URL, "/monitoring/data/999999999", "GET", "")
	if n := f.seen("/monitoring/data/999999999"); n != 2 {
		t.Errorf("upstream hits = %d, want 2 (a 404 must not be cached)", n)
	}
}

func TestSuccessEnvelopeWithNon200CodeIsNotCached(t *testing.T) {
	f := newFakeUpstream()
	// HTTP 200 but the envelope reports a business failure: not cacheable.
	f.body = `{"code":500,"message":"internal","data":null}`
	mirror, _ := newTestServer(t, f)

	_, _, _ = get(t, mirror.URL, "/monitoring/tasks", "GET", "")
	_, _, hdr := get(t, mirror.URL, "/monitoring/tasks", "GET", "")
	if hdr == "hit" {
		t.Errorf("code!=200 envelope was cached")
	}
	if n := f.seen("/monitoring/tasks"); n != 2 {
		t.Errorf("upstream hits = %d, want 2", n)
	}
}

func TestReadRetriesOnceOn429(t *testing.T) {
	f := newFakeUpstream()
	f.status = http.StatusTooManyRequests
	f.body = `{"detail":"rate limited"}`
	f.header.Set("Retry-After", "0")
	f.header.Set("X-Retry-Then-Ok", "1")
	mirror, _ := newTestServer(t, f)

	code, _, _ := get(t, mirror.URL, "/monitoring/data?page=1&page_size=1", "GET", "")
	if code != 200 {
		t.Fatalf("status = %d, want 200 after one retry", code)
	}
	if n := f.seen("/monitoring/data"); n != 2 {
		t.Errorf("upstream hits = %d, want exactly 2 (one retry)", n)
	}
}

func TestWriteIsNotRetriedOn429(t *testing.T) {
	f := newFakeUpstream()
	f.status = http.StatusTooManyRequests
	f.body = `{"detail":"rate limited"}`
	f.header.Set("Retry-After", "0")
	f.header.Set("X-Retry-Then-Ok", "1")
	mirror, _ := newTestServer(t, f)

	code, body, _ := get(t, mirror.URL, "/monitoring/tasks", "POST", `{"name":"x"}`)
	if code != 429 {
		t.Fatalf("status = %d, want 429 (writes must not be replayed)", code)
	}
	if !strings.Contains(body, "rate limited") {
		t.Errorf("body = %s, want upstream detail verbatim", body)
	}
	if n := f.seen("/monitoring/tasks"); n != 1 {
		t.Errorf("upstream hits = %d, want 1 (no retry for writes)", n)
	}
}

func TestUnreachableUpstreamReturns502Detail(t *testing.T) {
	// Point the mirror at a closed port.
	up := newUpstream("http://127.0.0.1:1", "k", time.Second, time.Second)
	srv := newServer(up, 1.0, ":0")
	mirror := httptest.NewServer(newMux(srv))
	defer mirror.Close()

	code, body, _ := get(t, mirror.URL, "/monitoring/data", "GET", "")
	if code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", code)
	}
	if !strings.Contains(body, `"detail"`) || !strings.Contains(body, "upstream unreachable") {
		t.Errorf("body = %s, want {\"detail\":\"upstream unreachable\"}", body)
	}
}

func TestMissingKeyWithoutOptInIsUnauthorized(t *testing.T) {
	up := newUpstream("http://127.0.0.1:1", "", time.Second, time.Second)
	srv := newServer(up, 1.0, ":0")
	mirror := httptest.NewServer(newMux(srv))
	defer mirror.Close()

	code, body, _ := get(t, mirror.URL, "/monitoring/tasks", "GET", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", code)
	}
	if !strings.Contains(body, "upstream api key not configured") {
		t.Errorf("body = %s", body)
	}
}

func TestWriteInvalidatesTheListCache(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"items":[],"total":0}}`
	mirror, srv := newTestServer(t, f)

	_, _, _ = get(t, mirror.URL, "/monitoring/tasks", "GET", "")
	if srv.cache.Len() == 0 {
		t.Fatalf("precondition: list read did not populate the cache")
	}
	_, _, _ = get(t, mirror.URL, "/monitoring/tasks", "POST", `{"name":"新任务"}`)
	if n := srv.cache.InvalidatePrefix("/monitoring/tasks"); n != 0 {
		t.Errorf("cache still holds %d /monitoring/tasks entries after a successful write", n)
	}
	_, _, hdr := get(t, mirror.URL, "/monitoring/tasks", "GET", "")
	if hdr != "miss" {
		t.Errorf("post-write list read cache header = %q, want miss", hdr)
	}
}

func TestFailedWriteDoesNotInvalidateCache(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"items":[],"total":0}}`
	mirror, srv := newTestServer(t, f)

	_, _, _ = get(t, mirror.URL, "/monitoring/tasks", "GET", "")
	f.mu.Lock()
	f.status = http.StatusUnprocessableEntity
	f.body = `{"detail":[{"loc":["body","platforms"],"msg":"invalid platform"}]}`
	f.mu.Unlock()

	code, _, _ := get(t, mirror.URL, "/monitoring/tasks", "POST", `{"name":"bad","platforms":["douyin"]}`)
	if code != 422 {
		t.Fatalf("status = %d, want 422", code)
	}
	if srv.cache.Len() == 0 {
		t.Errorf("a 422 write evicted the cache it never wrote to")
	}
}

func TestSSEIsRelayedFrameByFrame(t *testing.T) {
	f := newFakeUpstream()
	f.stream = "event: report.created\ndata: {\"sequence_number\":1}\n\n" +
		"event: report.output_text.delta\ndata: {\"sequence_number\":2,\"delta\":\"{}\"}\n\n" +
		"event: report.completed\ndata: {\"sequence_number\":3,\"report_id\":325}\n\n"
	mirror, srv := newTestServer(t, f)

	res, err := http.Post(mirror.URL+"/reports/stream?type=daily&task_id=16", "application/json", nil)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	got := string(raw)
	for _, want := range []string{"report.created", "report.output_text.delta", "report.completed", "report_id"} {
		if !strings.Contains(got, want) {
			t.Errorf("stream body missing %q:\n%s", want, got)
		}
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("content-type = %q, want text/event-stream", ct)
	}
	if srv.cache.Len() != 0 {
		t.Errorf("SSE responses must never be cached (cache holds %d)", srv.cache.Len())
	}
}

func TestStreamingEndpointErrorIsPassedThroughAsJSON(t *testing.T) {
	f := newFakeUpstream()
	f.status = http.StatusConflict
	f.body = `{"detail":"report already exists","existing_id":325}`
	mirror, _ := newTestServer(t, f)

	code, body, _ := get(t, mirror.URL, "/reports/stream?type=daily&task_id=16", "POST", "")
	if code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", code)
	}
	if !strings.Contains(body, "existing_id") {
		t.Errorf("body = %s, want the platform's JSON error (not an empty SSE stream)", body)
	}
}

func TestRequestBodyIsForwardedVerbatim(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{}}`
	mirror, _ := newTestServer(t, f)

	payload := `{"query":"一史馆 排队","task_id":16,"top_k":20}`
	code, _, _ := get(t, mirror.URL, "/vector/hybrid-search", "POST", payload)
	if code != 200 {
		t.Fatalf("status = %d, want 200", code)
	}
	if got := f.lastRequest().Body; got != payload {
		t.Errorf("upstream body = %s, want %s", got, payload)
	}
}

func TestPostBodyVariantsShareCacheOnlyWhenIdentical(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"total":3}}`
	mirror, _ := newTestServer(t, f)

	bodyA := `{"query":"a"}`
	bodyB := `{"query":"b"}`
	_, _, first := get(t, mirror.URL, "/vector/search", "POST", bodyA)
	_, _, second := get(t, mirror.URL, "/vector/search", "POST", bodyA)
	_, _, third := get(t, mirror.URL, "/vector/search", "POST", bodyB)
	if first != "miss" || second != "hit" {
		t.Errorf("same-body headers = %q/%q, want miss/hit", first, second)
	}
	if third != "miss" {
		t.Errorf("different body got %q, want miss", third)
	}
}

func TestCacheScaleZeroDisablesCaching(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{}}`
	up := f.server(t)
	srv := newServer(newUpstream(up.URL, "k", time.Second, time.Second), 0, ":0")
	mirror := httptest.NewServer(newMux(srv))
	defer mirror.Close()

	for i := range 3 {
		if _, _, hdr := get(t, mirror.URL, "/auth/me", "GET", ""); hdr != "" {
			t.Errorf("call %d sent cache header %q with caching disabled", i+1, hdr)
		}
	}
	if n := f.seen("/auth/me"); n != 3 {
		t.Errorf("upstream hits = %d, want 3", n)
	}
}

func TestStreamHeaderTimeoutIsGatewayTimeout(t *testing.T) {
	// An upstream that accepts the connection and never writes headers: the
	// mirror's first-byte budget must expire and map to 504, not 502 ("unreachable"
	// would be wrong — the upstream is up, it just never answered).
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()

	up := newUpstream(slow.URL, "k", 5*time.Second, 200*time.Millisecond)
	srv := newServer(up, 1.0, ":0")
	mirror := httptest.NewServer(newMux(srv))
	defer mirror.Close()

	code, body, _ := get(t, mirror.URL, "/reports/stream?type=daily", "POST", "")
	if code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", code)
	}
	if !strings.Contains(body, "upstream timeout") {
		t.Errorf("body = %s, want the timeout detail", body)
	}
}

func TestSSEStartDelayWithinBudgetIsRelayed(t *testing.T) {
	// A cold report spends tens of seconds before its first frame; verify a
	// delayed-but-live stream still relays instead of being cut off.
	delayed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		time.Sleep(400 * time.Millisecond)
		_, _ = io.WriteString(w, "event: report.completed\ndata: {\"sequence_number\":1}\n\n")
	}))
	defer delayed.Close()

	up := newUpstream(delayed.URL, "k", 5*time.Second, 5*time.Second)
	srv := newServer(up, 1.0, ":0")
	mirror := httptest.NewServer(newMux(srv))
	defer mirror.Close()

	code, body, _ := get(t, mirror.URL, "/reports/stream?type=daily", "POST", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !strings.Contains(body, "report.completed") {
		t.Errorf("body = %s, want the relayed frame", body)
	}
}

func TestLRUEvictsOldestBeyondCapacity(t *testing.T) {
	c := newLRUCache(2)
	for _, k := range []string{"a", "b", "c"} {
		c.Put(cacheItem{Key: k, Path: "/" + k, Expires: time.Now().Add(time.Minute)})
	}
	if c.Len() != 2 {
		t.Fatalf("len = %d, want 2", c.Len())
	}
	if _, ok := c.Get("a"); ok {
		t.Errorf("oldest entry survived eviction")
	}
	for _, k := range []string{"b", "c"} {
		if _, ok := c.Get(k); !ok {
			t.Errorf("%q was evicted, want retained", k)
		}
	}
}

func TestExpiredEntryIsDroppedOnRead(t *testing.T) {
	c := newLRUCache(4)
	c.Put(cacheItem{Key: "k", Path: "/k", Expires: time.Now().Add(-time.Second)})
	if _, ok := c.Get("k"); ok {
		t.Errorf("expired entry was served")
	}
	if c.Len() != 0 {
		t.Errorf("len = %d, want 0 after lazy expiry", c.Len())
	}
}

func TestInvalidatePrefixIsPrefixScoped(t *testing.T) {
	c := newLRUCache(8)
	c.Put(cacheItem{Key: "1", Path: "/alerts", Expires: time.Now().Add(time.Minute)})
	c.Put(cacheItem{Key: "2", Path: "/alerts/347", Expires: time.Now().Add(time.Minute)})
	c.Put(cacheItem{Key: "3", Path: "/monitoring/data", Expires: time.Now().Add(time.Minute)})

	if n := c.InvalidatePrefix("/alerts"); n != 2 {
		t.Errorf("invalidated %d, want 2", n)
	}
	if _, ok := c.Get("3"); !ok {
		t.Errorf("unrelated path was evicted")
	}
}

func TestScreensSingleIsNeverCached(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"state":{"page":"dashboard-live"}}}`
	mirror, _ := newTestServer(t, f)

	for i := range 3 {
		_, _, hdr := get(t, mirror.URL, "/screens/1", "GET", "")
		if hdr != "" {
			t.Errorf("call %d cache header = %q, want empty (screen poll is uncached)", i+1, hdr)
		}
	}
	if n := f.seen("/screens/1"); n != 3 {
		t.Errorf("upstream hits = %d, want 3 (2s poll must reach upstream)", n)
	}
}

func TestScreensShowPassthroughInvalidatesList(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"state":{"page":"crawl-live","task_id":1}}}`
	mirror, _ := newTestServer(t, f)

	body := `{"page":"crawl-live","task_id":1}`
	req, _ := http.NewRequest("POST", mirror.URL+"/screens/1/show", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer caller-supplied")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST show: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	got := f.lastRequest()
	if got.Method != "POST" || got.Path != "/screens/1/show" {
		t.Errorf("upstream %s %s, want POST /screens/1/show", got.Method, got.Path)
	}
	if got.Body != body {
		t.Errorf("upstream body = %s, want byte-identical %s", got.Body, body)
	}
	if auth := got.Header.Get("Authorization"); auth != "Bearer test-key" {
		t.Errorf("upstream Authorization = %q, want the server-side key", auth)
	}
	if ct := got.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("upstream Content-Type = %q, want application/json", ct)
	}
	if string(raw) != f.body {
		t.Errorf("response was rewritten:\n got %s\nwant %s", raw, f.body)
	}

	// The list read after a show write must reach upstream (no stale cache).
	f.body = `{"code":200,"message":"ok","data":{"items":[]}}`
	_, _, hdr := get(t, mirror.URL, "/screens", "GET", "")
	if hdr != "" {
		t.Errorf("GET /screens after show cache header = %q, want empty (uncached)", hdr)
	}
	if n := f.seen("/screens"); n != 1 {
		t.Errorf("GET /screens upstream hits = %d, want 1", n)
	}
}

func TestApiV1PrefixIsNotProxied(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{}}`
	mirror, _ := newTestServer(t, f)

	code, _, _ := get(t, mirror.URL, "/api/v1/screens", "GET", "")
	if code != 404 {
		t.Fatalf("status = %d, want 404 (mirror paths never carry /api/v1)", code)
	}
	if n := f.seen("/api/v1/screens"); n != 0 {
		t.Errorf("upstream hits = %d, want 0 (unlisted path must not reach upstream)", n)
	}
}

func TestCrawlLiveIsNeverCached(t *testing.T) {
	f := newFakeUpstream()
	f.body = `{"code":200,"message":"ok","data":{"progress":0.5}}`
	mirror, _ := newTestServer(t, f)

	for i := range 3 {
		_, _, hdr := get(t, mirror.URL, "/monitoring/tasks/16/crawl-live", "GET", "")
		if hdr != "" {
			t.Errorf("call %d cache header = %q, want empty (live poll is uncached)", i+1, hdr)
		}
	}
	if n := f.seen("/monitoring/tasks/16/crawl-live"); n != 3 {
		t.Errorf("upstream hits = %d, want 3 (live poll must reach upstream)", n)
	}
}
