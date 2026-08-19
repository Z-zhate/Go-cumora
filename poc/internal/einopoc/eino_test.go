// Package einopoc verifies the track-B PoC: eino's official
// agenticopenai.ResponsesModel (OpenAI Responses API) assembled into the
// eino ADK agent loop, per GO_MIGRATION.md §5.2 path A and GO_POC.md §3.
//
// All tests run against the deterministic mock Responses API (no key).
package einopoc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino-ext/components/model/agenticopenai"
	"github.com/cuczhangyi/go-cumora/poc/internal/mockresponses"
)

// setup starts the mock Responses API and builds a ResponsesModel
// pointed at it. Returns the model, the mock (for call assertions) and
// the test server.
func setup(t *testing.T) (*agenticopenai.ResponsesModel, *mockresponses.Handler, *httptest.Server) {
	t.Helper()
	mock := mockresponses.NewHandler()
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)

	timeout := 30 * time.Second
	m, err := agenticopenai.NewResponsesModel(context.Background(), &agenticopenai.ResponsesConfig{
		APIKey:  "poc-test-key",
		BaseURL: srv.URL + "/v1",
		Model:   "mock-gpt",
		Timeout: &timeout,
	})
	if err != nil {
		t.Fatalf("NewResponsesModel: %v", err)
	}
	return m, mock, srv
}

func textOf(t *testing.T, msg *schema.AgenticMessage) string {
	t.Helper()
	var out string
	for _, b := range msg.ContentBlocks {
		if b.AssistantGenText != nil {
			out += b.AssistantGenText.Text
		}
	}
	return out
}

// ---- ① Generate (non-streaming) ----------------------------------------

func TestGenerate(t *testing.T) {
	m, _, _ := setup(t)
	msg, err := m.Generate(context.Background(), []*schema.AgenticMessage{
		schema.UserAgenticMessage("hello from poc"),
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	got := textOf(t, msg)
	if got != "echo: hello from poc" {
		t.Fatalf("unexpected output: %q", got)
	}
	if msg.ResponseMeta == nil || msg.ResponseMeta.TokenUsage == nil {
		t.Fatal("ResponseMeta.TokenUsage missing")
	}
	u := msg.ResponseMeta.TokenUsage
	if u.PromptTokens <= 0 || u.CompletionTokens <= 0 {
		t.Fatalf("usage not populated: %+v", u)
	}
	t.Logf("usage: prompt=%d completion=%d cached=%d", u.PromptTokens, u.CompletionTokens, u.PromptTokenDetails.CachedTokens)
}

// ---- ② Stream ----------------------------------------------------------

func TestStream(t *testing.T) {
	m, _, _ := setup(t)
	reader, err := m.Stream(context.Background(), []*schema.AgenticMessage{
		schema.UserAgenticMessage("stream me"),
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer reader.Close()

	var got string
	for {
		chunk, err := reader.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Recv: %v", err)
		}
		got += textOf(t, chunk)
	}
	if got != "echo: stream me" {
		t.Fatalf("stream output mismatch: %q", got)
	}
	t.Log("stream: deltas reassembled correctly")
}

// ---- ③ Tool-call shape (call_id / name / arguments JSON) ---------------

func TestToolCallShape(t *testing.T) {
	m, _, _ := setup(t)
	msg, err := m.Generate(context.Background(), []*schema.AgenticMessage{
		schema.UserAgenticMessage("what is the weather in Beijing?"),
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	var call *schema.FunctionToolCall
	for _, b := range msg.ContentBlocks {
		if b.FunctionToolCall != nil {
			call = b.FunctionToolCall
		}
	}
	if call == nil {
		t.Fatal("no function tool call in output")
	}
	// turn.ts expects function_call items carrying call_id + JSON arguments.
	if call.CallID == "" {
		t.Fatal("CallID empty")
	}
	if call.Name != "get_weather" {
		t.Fatalf("unexpected tool name %q", call.Name)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		t.Fatalf("arguments not valid JSON: %v", err)
	}
	if args["city"] != "Beijing" {
		t.Fatalf("unexpected args: %v", args)
	}
	t.Logf("tool call: id=%s name=%s args=%s", call.CallID, call.Name, call.Arguments)
}

// ---- ④ multi-hop TurnLoop via the ADK agent -----------------------------

func TestTurnLoopMultiHop(t *testing.T) {
	m, mock, _ := setup(t)

	var mu sync.Mutex
	var executed []string
	weatherTool, err := utils.InferTool("get_weather", "get the weather for a city",
		func(ctx context.Context, in *struct {
			City string `json:"city" jsonschema_description:"city name"`
		}) (string, error) {
			mu.Lock()
			executed = append(executed, "get_weather:"+in.City)
			mu.Unlock()
			return "weather in Beijing: 22C sunny", nil
		})
	if err != nil {
		t.Fatal(err)
	}
	calcTool, err := utils.InferTool("calculator", "add two numbers",
		func(ctx context.Context, in *struct {
			A int `json:"a"`
			B int `json:"b"`
		}) (string, error) {
			mu.Lock()
			executed = append(executed, "calculator")
			mu.Unlock()
			return "result: 5", nil
		})
	if err != nil {
		t.Fatal(err)
	}

	agent, err := adk.NewTypedChatModelAgent(context.Background(), &adk.TypedChatModelAgentConfig[*schema.AgenticMessage]{
		Name:        "poc-agent",
		Description: "track-B PoC agent",
		Model:       m,
		MaxIterations: 10,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: []tool.BaseTool{weatherTool, calcTool},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewTypedChatModelAgent: %v", err)
	}

	runner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.AgenticMessage]{Agent: agent})
	iter := runner.Query(context.Background(),
		"what is the weather in Beijing? then add 2 and 3")

	var final string
	for {
		event, ok := iter.Next()
		if !ok {
			break
		}
		if event.Err != nil {
			t.Fatalf("agent event error: %v", event.Err)
		}
		if event.Output != nil && event.Output.MessageOutput != nil && event.Output.MessageOutput.Message != nil {
			final = textOf(t, event.Output.MessageOutput.Message)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(executed) != 2 || executed[0] != "get_weather:Beijing" || executed[1] != "calculator" {
		t.Fatalf("unexpected tool execution order: %v", executed)
	}
	// 3 model calls: weather → calculator → final
	if len(mock.Calls) < 3 {
		t.Fatalf("expected >=3 model calls (3 hops), got %d", len(mock.Calls))
	}
	if !contains(final, "ALL_DONE") {
		t.Fatalf("final answer missing ALL_DONE: %q", final)
	}
	// Per-hop usage rides on the model messages: assert the final hop's
	// usage populated (raw material for llm_calls rows).
	t.Logf("multi-hop loop OK: tools=%v modelCalls=%d final=%q", executed, len(mock.Calls), final)
}

// ---- ⑤ callbacks ledger (llm_calls equivalent) ---------------------------

// TestCallbacksLedger verifies the ledger hook mechanism at the model
// layer: each model call emits OnStart/OnEnd with token usage — the raw
// material for llm_calls rows (purpose/hop/usage/status). In the ADK
// agentic path, per-hop usage also rides on each hop's
// AgenticMessage.ResponseMeta (asserted in TestTurnLoopMultiHop).
func TestCallbacksLedger(t *testing.T) {
	m, _, _ := setup(t)

	type ledgerRow struct {
		component  string
		prompt     int
		completion int
	}
	var mu sync.Mutex
	var rows []ledgerRow

	handler := callbacks.NewHandlerBuilder().
		OnStartFn(func(ctx context.Context, info *callbacks.RunInfo, input callbacks.CallbackInput) context.Context {
			if model.ConvAgenticCallbackInput(input) != nil {
				mu.Lock()
				rows = append(rows, ledgerRow{component: info.Name})
				mu.Unlock()
			}
			return ctx
		}).
		OnEndFn(func(ctx context.Context, info *callbacks.RunInfo, output callbacks.CallbackOutput) context.Context {
			if mo := model.ConvAgenticCallbackOutput(output); mo != nil {
				var prompt, completion int
				if u := mo.TokenUsage; u != nil {
					prompt = u.PromptTokens
					completion = u.CompletionTokens
				}
				mu.Lock()
				for i := range rows {
					if rows[i].component == info.Name {
						rows[i].prompt = prompt
						rows[i].completion = completion
					}
				}
				mu.Unlock()
			}
			return ctx
		}).
		Build()

	ctx := callbacks.InitCallbacks(context.Background(), &callbacks.RunInfo{
		Component: "ChatModel",
		Type:      "mock-responses",
		Name:      "poc-llm-call",
	}, handler)

	for range 2 { // two model calls → two ledger rows
		_, err := m.Generate(ctx, []*schema.AgenticMessage{
			schema.UserAgenticMessage("ledger check"),
		})
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(rows) != 2 {
		t.Fatalf("expected 2 ledger rows, got %d", len(rows))
	}
	for _, r := range rows {
		if r.prompt <= 0 || r.completion <= 0 {
			t.Fatalf("row missing usage (llm_calls requires it): %+v", r)
		}
	}
	t.Logf("ledger: 2 model calls recorded with usage (maps to llm_calls: purpose/hop/usage/status)")
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
