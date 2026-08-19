// Package mockresponses is a deterministic OpenAI Responses API mock used
// by the track-B PoC (no API key required). It speaks the standard wire
// shapes — POST /v1/responses, JSON + SSE streaming, function_call items
// with call_id — so agenticopenai.ResponsesModel can be exercised end to
// end and the tool-call shape compared against what turn.ts expects.
package mockresponses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Item is the wire input item (message / function_call / function_call_output).
// Note: user text messages arrive as content = plain string (EasyInputMessage
// shape from openai-go), while assistant/tool turns carry content arrays.
type Item struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	CallID  string          `json:"call_id,omitempty"`
	Output  json.RawMessage `json:"output,omitempty"`
	Name    string          `json:"name,omitempty"`
}

type request struct {
	Model    string            `json:"model"`
	Stream   bool              `json:"stream"`
	Input    []json.RawMessage `json:"input"`
	Tools    []json.RawMessage `json:"tools"`
	PreviousResponseID string `json:"previous_response_id,omitempty"`
}

type usage struct {
	InputTokens          int `json:"input_tokens"`
	InputTokensDetails   struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens          int `json:"output_tokens"`
	OutputTokensDetails   struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	TotalTokens int `json:"total_tokens"`
}

func newUsage() usage {
	var u usage
	u.InputTokens = 12
	u.InputTokensDetails.CachedTokens = 0
	u.OutputTokens = 7
	u.OutputTokensDetails.ReasoningTokens = 3
	u.TotalTokens = 19
	return u
}

// Handler serves POST /v1/responses.
type Handler struct {
	mu       sync.Mutex
	Calls    []request // recorded requests (for assertions)
	NextID   int
}

// NewHandler builds the mock. Serve via http.Handle("/v1/responses", h).
func NewHandler() *Handler { return &Handler{} }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req request
	body, _ := io.ReadAll(r.Body)
	if os.Getenv("MOCK_DEBUG") != "" {
		fmt.Printf("MOCK_DEBUG request: %s\n", string(body))
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&req); err != nil {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	h.Calls = append(h.Calls, req)
	h.NextID++
	id := fmt.Sprintf("resp_%d", h.NextID)
	h.mu.Unlock()

	texts, outputs := parseInput(req.Input)
	callName, callArgs := decide(texts, outputs)

	if req.Stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		emit := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
		emit(map[string]any{"type": "response.created", "response": baseResponse(id, req.Model)})
		if callName != "" {
			item := map[string]any{
				"id": "fc_" + id, "type": "function_call", "status": "in_progress",
				"call_id": "call_" + id, "name": callName, "arguments": callArgs,
			}
			emit(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": item})
			done := map[string]any{
				"id": "fc_" + id, "type": "function_call", "status": "completed",
				"call_id": "call_" + id, "name": callName, "arguments": callArgs,
			}
			emit(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": done})
			resp := baseResponse(id, req.Model)
			resp["output"] = []any{done}
			resp["usage"] = newUsage()
			emit(map[string]any{"type": "response.completed", "response": resp})
			return
		}
		text := answerText(texts, outputs)
		msgItem := map[string]any{
			"id": "msg_" + id, "type": "message", "status": "in_progress", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": ""}},
		}
		emit(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": msgItem})
		emit(map[string]any{"type": "response.content_part.added", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": ""}})
		// two delta chunks to exercise incremental streaming
		half := len(text) / 2
		emit(map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "delta": text[:half]})
		emit(map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "delta": text[half:]})
		emit(map[string]any{"type": "response.output_text.done", "output_index": 0, "content_index": 0, "text": text})
		fullItem := map[string]any{
			"id": "msg_" + id, "type": "message", "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}
		emit(map[string]any{"type": "response.content_part.done", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": text}})
		emit(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": fullItem})
		resp := baseResponse(id, req.Model)
		resp["output"] = []any{fullItem}
		resp["usage"] = newUsage()
		emit(map[string]any{"type": "response.completed", "response": resp})
		return
	}

	// Non-streaming JSON response.
	resp := baseResponse(id, req.Model)
	if callName != "" {
		resp["output"] = []any{
			map[string]any{
				"id": "fc_" + id, "type": "function_call", "status": "completed",
				"call_id": "call_" + id, "name": callName, "arguments": callArgs,
			},
		}
	} else {
		text := answerText(texts, outputs)
		resp["output"] = []any{
			map[string]any{
				"id": "msg_" + id, "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": text}},
			},
		}
	}
	resp["usage"] = newUsage()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func baseResponse(id, model string) map[string]any {
	return map[string]any{
		"id": id, "object": "response", "created_at": float64(time.Now().Unix()),
		"model": model, "status": "completed",
	}
}

// parseInput walks the wire input items and collects plain text + tool
// call outputs in order.
func parseInput(raw []json.RawMessage) (texts []string, outputs []string) {
	for _, r := range raw {
		var it Item
		if err := json.Unmarshal(r, &it); err != nil {
			continue
		}
		switch it.Type {
		case "", "message":
			for _, t := range itemTexts(it.Content) {
				texts = append(texts, t)
			}
		case "function_call_output":
			for _, t := range itemTexts(it.Output) {
				outputs = append(outputs, t)
			}
		}
	}
	return texts, outputs
}

// itemTexts extracts plain text from a message item's content field,
// which may be a plain string (user input) or an array of content
// blocks (input_text / output_text).
func itemTexts(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s != "" {
			return []string{s}
		}
		return nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var out []string
	for _, b := range blocks {
		if b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return out
}

// decide implements the deterministic tool-call script. Returns "" when
// the model should answer directly.
func decide(texts, outputs []string) (name, args string) {
	joined := strings.Join(texts, " ")
	hasWeather := strings.Contains(joined, "weather")
	hasCalc := strings.Contains(joined, "add")
	gotWeather := false
	gotCalc := false
	for _, o := range outputs {
		if strings.Contains(o, "weather") || strings.Contains(o, "Beijing") {
			gotWeather = true
		}
		if strings.Contains(o, "5") {
			gotCalc = true
		}
	}
	switch {
	case gotWeather && hasCalc && !gotCalc:
		return "calculator", `{"a":2,"b":3}`
	case gotWeather && gotCalc:
		return "", "" // both hops done → final answer
	case hasWeather && !gotWeather:
		return "get_weather", `{"city":"Beijing"}`
	case hasCalc && !gotCalc:
		return "calculator", `{"a":2,"b":3}`
	}
	return "", ""
}

// answerText produces the final assistant text for non-tool replies.
func answerText(texts, outputs []string) string {
	if len(outputs) > 0 {
		return "ALL_DONE: " + strings.Join(outputs, " | ")
	}
	if len(texts) > 0 {
		last := texts[len(texts)-1]
		if len(last) > 40 {
			last = last[:40]
		}
		return "echo: " + last
	}
	return "echo: (empty)"
}
