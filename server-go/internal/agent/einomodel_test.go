package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// mockResponsesHandler is a deterministic OpenAI Responses API mock for
// the agent package's eino integration tests (no API key required). It
// mirrors the poc/internal/mockresponses wire shapes.
type mockResponsesHandler struct {
	mu    sync.Mutex
	Calls []map[string]any
	Next  int
}

func (h *mockResponsesHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	h.mu.Lock()
	h.Calls = append(h.Calls, req)
	h.Next++
	id := fmt.Sprintf("resp_%d", h.Next)
	h.mu.Unlock()
	if os.Getenv("MOCK_DEBUG") != "" {
		fmt.Printf("MOCK_DEBUG input: %s\n", string(body))
	}

	// Extract user texts from input to drive the scripted tool call.
	texts := mockInputTexts(req["input"])
	callName, callArgs := mockDecide(texts)

	resp := map[string]any{
		"id": id, "object": "response", "status": "completed", "model": "mock-gpt",
	}
	if callName != "" {
		call := map[string]any{
			"id": "fc_" + id, "type": "function_call", "status": "completed",
			"call_id": "call_" + id, "name": callName, "arguments": callArgs,
		}
		resp["output"] = []any{call}
	} else {
		resp["output"] = []any{map[string]any{
			"id": "msg_" + id, "type": "message", "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": mockAnswer(texts)}},
		}}
	}
	resp["usage"] = map[string]any{
		"input_tokens": 12, "output_tokens": 7, "total_tokens": 19,
		"input_tokens_details":  map[string]any{"cached_tokens": 0},
		"output_tokens_details": map[string]any{"reasoning_tokens": 3},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func mockInputTexts(input any) []string {
	var texts []string
	if arr, ok := input.([]any); ok {
		for _, raw := range arr {
			if m, ok := raw.(map[string]any); ok {
				switch m["type"] {
				case nil, "message", "": // EasyInputMessage omits type
					if content, ok := m["content"].(string); ok {
						texts = append(texts, content)
					} else if arr2, ok := m["content"].([]any); ok {
						for _, c := range arr2 {
							if cm, ok := c.(map[string]any); ok {
								if t, ok := cm["text"].(string); ok {
									texts = append(texts, t)
								}
							}
						}
					}
				case "function_call_output":
					if o, ok := m["output"].(string); ok {
						texts = append(texts, "[output] "+o)
					}
				}
			}
		}
	}
	return texts
}

// mockDecide: on the first prompt containing "count", the model emits a
// bash tool call; after the tool output comes back it answers directly.
func mockDecide(texts []string) (name, args string) {
	joined := strings.Join(texts, "\n")
	if strings.Contains(joined, "count") && !strings.Contains(joined, "[tool bash]") {
		return "bash", `{"command":"echo 42"}`
	}
	return "", ""
}

func mockAnswer(texts []string) string {
	for _, t := range texts {
		if strings.Contains(t, "42") {
			return "the count is 42"
		}
	}
	return "echo: " + strings.Join(texts, " | ")
}

// TestEinoResponsesModelGenerate verifies the eino ResponsesModel
// adapter produces text + populated usage (mock API).
func TestEinoResponsesModelGenerate(t *testing.T) {
	mock := &mockResponsesHandler{}
	srv := httptest.NewServer(mock)
	defer srv.Close()

	m, err := NewEinoTurnModel(context.Background(), "test-key", srv.URL+"/v1", "mock-gpt", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	text, err := m.Generate(context.Background(), []string{"user says hello"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "hello") {
		t.Fatalf("generate text = %q", text)
	}
	if m.Name() != "mock-gpt" {
		t.Fatalf("name = %q", m.Name())
	}
}

// TestEinoResponsesModelToolCallShape verifies the native function_call
// shape (call_id/name/arguments) surfaces through GenerateWithTools.
func TestEinoResponsesModelToolCallShape(t *testing.T) {
	mock := &mockResponsesHandler{}
	srv := httptest.NewServer(mock)
	defer srv.Close()

	m, err := NewEinoTurnModel(context.Background(), "test-key", srv.URL+"/v1", "mock-gpt", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	text, calls, err := m.GenerateWithTools(context.Background(), []string{"count the widgets"})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1 (text=%q)", len(calls), text)
	}
	c := calls[0]
	if c.Name != "bash" || c.CallID == "" || !strings.Contains(c.Arguments, "echo 42") {
		t.Fatalf("tool call shape: %+v", c)
	}
	t.Logf("native tool call: id=%s name=%s args=%s", c.CallID, c.Name, c.Arguments)
}

// TestEinoTurnRunnerMultiHop runs the full TurnRunner against the eino
// ResponsesModel (mock): the model emits a bash tool call on hop 1, the
// runner executes it, feeds the output back, and the model answers on
// hop 2. Verifies per-hop ledger rows + the completed outcome.
func TestEinoTurnRunnerMultiHop(t *testing.T) {
	pool, r, ctx := testPoolT(t)
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns
	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		// The human is listed in members and authors the seeded message, so it
		// needs a participants row before the conversation insert (the members
		// projection trigger FKs participants(id, company_id)).
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Poc Human','H','#00f','avail') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','please count the widgets',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agent_runs WHERE company_id=$1`,
			`DELETE FROM llm_calls WHERE company_id=$1`,
			`DELETE FROM messages WHERE conversation_id=$1`,
			`DELETE FROM conversation_counters WHERE conversation_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
	})

	mock := &mockResponsesHandler{}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	model, err := NewEinoTurnModel(context.Background(), "test-key", srv.URL+"/v1", "mock-gpt", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	store := &Store{Pool: pool}
	ledger := &Ledger{Pool: pool}
	tr := &TurnRunner{
		Store:  store,
		Ledger: ledger,
		Redis:  r,
		Model:  model,
		Tools: map[string]ToolFunc{
			"bash": func(_ context.Context, argsJSON string) (string, error) {
				var args struct {
					Command string `json:"command"`
				}
				_ = json.Unmarshal([]byte(argsJSON), &args)
				if args.Command == "echo 42" {
					return "42", nil
				}
				return "ok", nil
			},
		},
	}
	out, err := tr.RunTurn(ctx, agentID, convoID, companyID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "completed" {
		t.Fatalf("outcome: %+v", out)
	}
	// Hop 1 = tool call, hop 2 = answer.
	if out.Hops != 2 {
		t.Fatalf("hops = %d, want 2", out.Hops)
	}

	// The agent posted the final answer (the runner's history loop ends
	// on the plain-text reply — verify via ledger hops instead of a
	// message, since RunTurn doesn't auto-post).
	var hopCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM llm_calls WHERE run_id=$1 AND company_id=$2`, out.RunID, companyID).Scan(&hopCount); err != nil {
		t.Fatal(err)
	}
	if hopCount != 2 {
		t.Fatalf("ledger hops = %d, want 2", hopCount)
	}
	t.Logf("multi-hop turn OK: hops=%d runID=%s", out.Hops, out.RunID)
}

// testPoolT builds a real PG pool for agent tests (same URL-shape
// guard as the runtime test).
func testPoolT(t *testing.T) (*pgxpool.Pool, *infra.Redis, context.Context) {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://:redis6379@192.168.10.241:6379/0"
	}
	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	r := infra.New(ropts)
	t.Cleanup(func() { r.Close() })
	return pool, r, ctx
}

func TestEinoTurnModelStreamErrorsPropagate(t *testing.T) {
	// The ResponsesModel expects an SSE / streaming HTTP body; the
	// default mockResponsesHandler returns a flat JSON object, so the
	// Stream() call must surface an error either synchronously or
	// on the chunk channel — never hang forever.
	mock := &mockResponsesHandler{}
	srv := httptest.NewServer(mock)
	defer srv.Close()

	m2, err := NewEinoTurnModel(context.Background(), "test-key", srv.URL+"/v1", "mock-gpt", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := m2.Stream(ctx, []string{"hello"})
	if err != nil {
		// Synchronous failure is acceptable.
		return
	}
	// Verify the channel closes within the context deadline — the
	// adapter must NEVER hang on a malformed stream.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case _, ok := <-ch:
		if !ok {
			return // channel closed cleanly — fine
		}
	case <-timer.C:
		t.Fatalf("Stream channel never closed against a non-SSE mock")
	}
	// Drain the rest.
	for range ch {
	}
}
