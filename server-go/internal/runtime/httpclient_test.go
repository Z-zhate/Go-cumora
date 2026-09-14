// HttpRuntimeClient tests: httptest server verifies the method face —
// paths, auth header, body shape, error propagation, swallow
// semantics, finishRun retry, and the busy-heartbeat degraded alert.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type recordedRequest struct {
	Method string
	Path   string
	Auth   string
	Body   map[string]any
}

func newRecordingServer(t *testing.T, handler func(r recordedRequest) (int, any)) (*HttpRuntimeClient, *[]recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.ContentLength > 0 {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Body: body}
		mu.Lock()
		reqs = append(reqs, rec)
		mu.Unlock()
		status, out := handler(rec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if out != nil {
			_ = json.NewEncoder(w).Encode(out)
		}
	}))
	t.Cleanup(srv.Close)
	h := NewHttpRuntimeClient(HttpClientOptions{BaseURL: srv.URL, Token: "jwt-test"})
	return h, &reqs
}

// TestHttpRuntimeClientMethodFace: every read hits the right path with
// the bearer token and decodes the response.
func TestHttpRuntimeClientMethodFace(t *testing.T) {
	h, reqs := newRecordingServer(t, func(r recordedRequest) (int, any) {
		switch r.Path {
		case "/runtime/persona":
			return 200, map[string]any{"persona": map[string]any{"id": "ag1", "companyId": "co1", "name": "Atlas", "status": "avail"}}
		case "/runtime/inbox":
			return 200, map[string]any{"rows": []map[string]any{{"id": "m1", "conversationId": "c1", "authorId": "u1", "body": "hi", "kind": "text", "sequence": 1}}}
		case "/runtime/conversation/company-id":
			return 200, map[string]any{"companyId": "co9"}
		case "/runtime/memory/query":
			return 200, map[string]any{"rows": []map[string]any{{"id": "mem1", "body": "fact", "kind": "fact"}}}
		case "/runtime/context":
			return 200, map[string]any{"rows": []map[string]any{{"conversationId": "c1", "messages": []map[string]any{{"id": "m1", "sequence": 1, "authorId": "u1", "body": "b", "kind": "text"}}}}}
		case "/runtime/climate":
			return 200, map[string]any{"rows": []map[string]any{{"aboutId": "u1", "affinity": 0.5, "trust": 0.4, "lastNote": ""}}}
		case "/runtime/skills":
			return 200, map[string]any{"rows": []map[string]any{{"name": "s", "description": "d"}}}
		case "/runtime/faces":
			return 200, map[string]any{"rows": []map[string]any{{"id": "p1", "name": "N"}}}
		case "/runtime/runs":
			return 200, map[string]any{"runId": "run1"}
		}
		return 404, map[string]any{"error": "nope"}
	})
	ctx := context.Background()

	p, err := h.LoadPersona(ctx, "ag1")
	if err != nil || p == nil || p.Name != "Atlas" {
		t.Fatalf("persona: %v %+v", err, p)
	}
	companyID, err := h.GetConversationCompanyID(ctx, "c1")
	if err != nil || companyID != "co9" {
		t.Fatalf("company-id: %v %q", err, companyID)
	}
	inbox, err := h.LoadInbox(ctx, "ag1")
	if err != nil || len(inbox) != 1 {
		t.Fatalf("inbox: %v %+v", err, inbox)
	}
	mem, err := h.LoadMemory(ctx, "ag1", "query", MemoryLimits{Total: 5})
	if err != nil || len(mem) != 1 {
		t.Fatalf("memory: %v %+v", err, mem)
	}
	ctxRows, err := h.LoadContext(ctx, "ag1", []string{"c1"})
	if err != nil || len(ctxRows) != 1 {
		t.Fatalf("context: %v %+v", err, ctxRows)
	}
	cl, err := h.LoadClimate(ctx, "ag1")
	if err != nil || len(cl) != 1 {
		t.Fatalf("climate: %v %+v", err, cl)
	}
	sk, err := h.LoadSkillsIndex(ctx, "ag1")
	if err != nil || len(sk) != 1 {
		t.Fatalf("skills: %v %+v", err, sk)
	}
	faces, err := h.LoadFaces(ctx, []string{"p1"})
	if err != nil || len(faces) != 1 {
		t.Fatalf("faces: %v %+v", err, faces)
	}
	runID, err := h.CreateRun(ctx, CreateRunArgs{})
	if err != nil || runID != "run1" {
		t.Fatalf("createRun: %v %q", err, runID)
	}
	for _, r := range *reqs {
		if r.Auth != "Bearer jwt-test" {
			t.Fatalf("missing bearer on %s", r.Path)
		}
	}
}

// TestHttpRuntimeClientSwallowsUXFailures: status/typing/events return
// nil even when the server 500s.
func TestHttpRuntimeClientSwallowsUXFailures(t *testing.T) {
	h, _ := newRecordingServer(t, func(r recordedRequest) (int, any) {
		return 500, map[string]any{"error": "boom"}
	})
	ctx := context.Background()
	if err := h.SetStatus(ctx, "ag1", StatusThinking); err != nil {
		t.Fatalf("SetStatus should swallow: %v", err)
	}
	if err := h.HeartbeatStatus(ctx, "ag1", StatusWorking); err != nil {
		t.Fatalf("HeartbeatStatus should swallow: %v", err)
	}
	if err := h.PublishTyping(ctx, "c1", "ag1", true, "co1"); err != nil {
		t.Fatalf("PublishTyping should swallow: %v", err)
	}
	if err := h.RecordEvent(ctx, RecordEventArgs{Kind: "x", Title: "t"}); err != nil {
		t.Fatalf("RecordEvent should swallow: %v", err)
	}
	if err := h.MarkThinking(ctx, "ag1", []string{"c1"}, 60); err != nil {
		t.Fatalf("MarkThinking should swallow: %v", err)
	}
	// claimWork fails OPEN.
	res, err := h.ClaimWork(ctx, ClaimWorkArgs{ScopeKey: "s", TaskType: WorkGeneric, Subject: "x"})
	if err != nil || !res.Accepted {
		t.Fatalf("ClaimWork should fail open: %v %+v", err, res)
	}
	// Reads still propagate.
	if _, err := h.LoadInbox(ctx, "ag1"); err == nil {
		t.Fatal("LoadInbox should propagate 500")
	}
}

// TestHttpRuntimeClientFinishRunRetries: finishRun retries through
// transient failures (4 attempts) and succeeds on the last.
func TestHttpRuntimeClientFinishRunRetries(t *testing.T) {
	var count int
	h, _ := newRecordingServer(t, func(r recordedRequest) (int, any) {
		if r.Path == "/runtime/runs/run1/finish" {
			count++
			if count < 3 {
				return 503, map[string]any{"error": "mid-restart"}
			}
			return 200, map[string]any{"ok": true}
		}
		return 404, nil
	})
	if err := h.FinishRun(context.Background(), FinishRunArgs{RunID: "run1", Status: "completed"}); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if count != 3 {
		t.Fatalf("attempts = %d, want 3 (two 503s then success)", count)
	}
}

// TestHttpRuntimeClientBusyHeartbeatAlert: five consecutive failures
// fire the degraded hook exactly once; success resets the streak.
func TestHttpRuntimeClientBusyHeartbeatAlert(t *testing.T) {
	var degraded int
	h, _ := newRecordingServer(t, func(r recordedRequest) (int, any) {
		if r.Path == "/runtime/busy/heartbeat" {
			return 500, map[string]any{"error": "down"}
		}
		return 200, nil
	})
	h.degraded = func(string, int, error) { degraded++ }
	ctx := context.Background()
	for range 5 {
		_ = h.RecordBusyHeartbeat(ctx, "ag1", 5)
	}
	if degraded != 1 {
		t.Fatalf("degraded fired %d times, want 1", degraded)
	}
	// Sixth failure must NOT re-fire (streak continues past threshold).
	_ = h.RecordBusyHeartbeat(ctx, "ag1", 5)
	if degraded != 1 {
		t.Fatalf("degraded fired again: %d", degraded)
	}
}

// TestSelectRuntimeClientEnv: http mode only when URL+token present.
func TestSelectRuntimeClientEnv(t *testing.T) {
	t.Setenv("RUNTIME_MODE", "")
	t.Setenv("CGPOOL_AGENT_RUNTIME_URL", "")
	t.Setenv("CGPOOL_AGENT_RUNTIME_TOKEN", "")
	inproc := &InProcRuntimeClient{}
	if SelectRuntimeClient(inproc) != inproc {
		t.Fatal("default must be inproc")
	}
	t.Setenv("RUNTIME_MODE", "http")
	if SelectRuntimeClient(inproc) != inproc {
		t.Fatal("http mode without URL+token falls back to inproc")
	}
	t.Setenv("CGPOOL_AGENT_RUNTIME_URL", "http://x")
	t.Setenv("CGPOOL_AGENT_RUNTIME_TOKEN", "tok")
	if _, ok := SelectRuntimeClient(inproc).(*HttpRuntimeClient); !ok {
		t.Fatal("URL+token must select the HTTP client")
	}
}

var errUnused = errors.New("")
var _ = time.Second
