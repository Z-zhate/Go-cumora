// Eino ResponsesModel adapter — wires the track-B verified
// agenticopenai.ResponsesModel (GO_POC.md §3, GO_MIGRATION.md §5.2 path
// A) into the agent turn loop as the TurnModel surface. The model
// consumes the flattened hop transcript and returns either plain text
// or native function_call tool invocations (call_id/name/arguments —
// the exact ResponseStreamEvent shape turn.ts expects).
package agent

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cloudwego/eino-ext/components/model/agenticopenai"
	"github.com/cloudwego/eino/schema"
)

// EinoTurnModel adapts agenticopenai.ResponsesModel to the runner's
// TurnModel + ToolAware surface.
type EinoTurnModel struct {
	m     *agenticopenai.ResponsesModel
	model string
}

// NewEinoTurnModel builds the adapter from a ResponsesModel. apiKey and
// baseURL are optional (empty baseURL → OpenAI default; the config
// passed through NewResponsesModel). model names the ledger model
// column (defaults to the ResponsesModel's configured model).
func NewEinoTurnModel(ctx context.Context, apiKey, baseURL, modelName string, timeout time.Duration) (*EinoTurnModel, error) {
	if modelName == "" {
		modelName = "gpt-5.5"
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	m, err := agenticopenai.NewResponsesModel(ctx, &agenticopenai.ResponsesConfig{
		APIKey:  apiKey,
		BaseURL: baseURL,
		Model:   modelName,
		Timeout: &timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("new responses model: %w", err)
	}
	return &EinoTurnModel{m: m, model: modelName}, nil
}

// Name implements the ledger model column.
func (e *EinoTurnModel) Name() string { return e.model }

// Generate implements TurnModel: renders the history as a user message
// and returns the assistant text (empty when the response was a pure
// tool call — the caller re-invokes via GenerateTools).
func (e *EinoTurnModel) Generate(ctx context.Context, history []string) (string, error) {
	msg, err := e.m.Generate(ctx, []*schema.AgenticMessage{
		schema.UserAgenticMessage(strings.Join(history, "\n")),
	})
	if err != nil {
		return "", err
	}
	return assistantText(msg), nil
}

// ToolCall is one native function_call the model emitted.
type ToolCall struct {
	CallID    string
	Name      string
	Arguments string
}

// GenerateWithTools is the ToolAware surface: returns the assistant
// text (if any) plus every native tool call in the response. The turn
// runner executes calls and feeds results back as history, mirroring
// turn.ts's call_id → function_call_output round-trip.
func (e *EinoTurnModel) GenerateWithTools(ctx context.Context, history []string) (string, []ToolCall, error) {
	msg, err := e.m.Generate(ctx, []*schema.AgenticMessage{
		schema.UserAgenticMessage(strings.Join(history, "\n")),
	})
	if err != nil {
		return "", nil, err
	}
	text := assistantText(msg)
	var calls []ToolCall
	for _, b := range msg.ContentBlocks {
		if b.FunctionToolCall != nil {
			calls = append(calls, ToolCall{
				CallID:    b.FunctionToolCall.CallID,
				Name:      b.FunctionToolCall.Name,
				Arguments: b.FunctionToolCall.Arguments,
			})
		}
	}
	return text, calls, nil
}

func assistantText(msg *schema.AgenticMessage) string {
	var out string
	for _, b := range msg.ContentBlocks {
		if b.AssistantGenText != nil {
			out += b.AssistantGenText.Text
		}
	}
	return out
}

// StreamChunk is one incremental reply token from a streaming call.
type StreamChunk struct {
	Text string
	Done bool
	Err  error
}

// Stream returns a channel of incremental reply tokens. Each Text is
// non-empty when the model emits a delta; Done closes the channel after
// the final delta (also surfaced as a separate {Text: "", Done: true}
// chunk so callers can pick either shape).
func (e *EinoTurnModel) Stream(ctx context.Context, history []string) (<-chan StreamChunk, error) {
	sr, err := e.m.Stream(ctx, []*schema.AgenticMessage{
		schema.UserAgenticMessage(strings.Join(history, "\n")),
	})
	if err != nil {
		return nil, err
	}
	ch := make(chan StreamChunk, 8)
	go func() {
		defer close(ch)
		for {
			msg, eErr := sr.Recv()
			if eErr != nil {
				if eErr == io.EOF {
					ch <- StreamChunk{Done: true}
				} else {
					ch <- StreamChunk{Err: eErr}
				}
				return
			}
			if msg == nil {
				ch <- StreamChunk{Done: true}
				return
			}
			t := assistantText(msg)
			if t == "" {
				continue
			}
			ch <- StreamChunk{Text: t}
		}
	}()
	return ch, nil
}
