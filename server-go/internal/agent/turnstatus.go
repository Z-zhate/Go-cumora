// Turn-status protocol (turn.ts parity): the model declares its turn
// state via set_turn_status — done / continue / needs_clarification /
// blocked / waiting — plus optional reason/next_step/assistant_text/
// reply_conversation_id. The loop exits with reason 'turn_status' when
// a status is declared; done/waiting are terminal (silence ≠ done:
// the completion verifier is a separate layer).
package agent

import "encoding/json"

// TurnStatusValues mirrors TURN_STATUS_VALUES.
var turnStatusValues = map[string]bool{
	"done": true, "continue": true, "needs_clarification": true,
	"blocked": true, "waiting": true,
}

// ValidTurnStatus reports whether s is a protocol status.
func ValidTurnStatus(s string) bool {
	return turnStatusValues[s]
}

// TurnStatusOutput is the parsed set_turn_status payload.
type TurnStatusOutput struct {
	Status              string
	Reason              string
	NextStep            string
	AssistantTextAction string // none | reply | drop
	ReplyConversationID string
}

// IsTerminalTurnStatus — done/waiting end the loop.
func IsTerminalTurnStatus(status string) bool {
	return status == "done" || status == "waiting"
}

// ParseTurnStatusOutput extracts a valid status payload from the tool
// output JSON (camelCase + snake_case field compatibility, mirroring
// turnStatusOutput). ok=false when status is missing/invalid.
func ParseTurnStatusOutput(raw []byte) (TurnStatusOutput, bool) {
	var v struct {
		Status              any `json:"status"`
		Reason              any `json:"reason"`
		NextStep            any `json:"nextStep"`
		NextStepSnake       any `json:"next_step"`
		AssistantTextAction any `json:"assistantTextAction"`
		AssistantText       any `json:"assistant_text"`
		ReplyConversationID any `json:"replyConversationId"`
		ReplyConvoSnake     any `json:"reply_conversation_id"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return TurnStatusOutput{}, false
	}
	status, _ := v.Status.(string)
	if !ValidTurnStatus(status) {
		return TurnStatusOutput{}, false
	}
	out := TurnStatusOutput{Status: status}
	if s, ok := v.Reason.(string); ok {
		out.Reason = s
	}
	if s, ok := v.NextStep.(string); ok {
		out.NextStep = s
	} else if s, ok := v.NextStepSnake.(string); ok {
		out.NextStep = s
	}
	action := ""
	if s, ok := v.AssistantTextAction.(string); ok {
		action = s
	} else if s, ok := v.AssistantText.(string); ok {
		action = s
	}
	if action == "reply" || action == "drop" || action == "none" {
		out.AssistantTextAction = action
	} else {
		out.AssistantTextAction = "none"
	}
	if s, ok := v.ReplyConversationID.(string); ok {
		out.ReplyConversationID = s
	} else if s, ok := v.ReplyConvoSnake.(string); ok {
		out.ReplyConversationID = s
	}
	return out, true
}
