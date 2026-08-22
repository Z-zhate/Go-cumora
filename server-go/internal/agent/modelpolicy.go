// Model policy (model-policy.ts parity): the big (brain) model is spent
// ONLY on real tasks — an agent's actual conversational output that
// humans read. Everything else (triage, summarization, classification,
// palette, gender inference, compaction, …) is auxiliary "cerebellum"
// work and MUST run on the small support model.
//
// EnforceModelPolicy is the single chokepoint: pass the model you intend
// to use plus the purpose; if a non-real-task purpose is about to spend
// the big model it logs loudly AND falls back to the support model.
package agent

import (
	"fmt"
	"os"
	"strings"
)

// ModelPurpose classifies why an LLM call is being made.
type ModelPurpose string

const (
	// Real tasks — the ONLY purposes allowed the big/brain model.
	PurposeAgentTurn     ModelPurpose = "agent-turn"
	PurposeConveneSpeech ModelPurpose = "convene-speech"
	// Auxiliary cerebellum work.
	PurposeInboxTriage      ModelPurpose = "inbox-triage"
	PurposeCompletionVerify ModelPurpose = "completion-verify"
	PurposeCompaction       ModelPurpose = "compaction"
	PurposeSteerSummary     ModelPurpose = "steer-summary"
	PurposeConveneDecision  ModelPurpose = "convene-decision"
	PurposeAgenda           ModelPurpose = "agenda"
	PurposePalette          ModelPurpose = "palette"
	PurposeGender           ModelPurpose = "gender"
)

func isRealTaskPurpose(p ModelPurpose) bool {
	switch p {
	case PurposeAgentTurn, PurposeConveneSpeech:
		return true
	}
	return false
}

// envBigModel / envSupportModel read the OpenAI model envs once per call
// (cheap; matches Node reading env eagerly).
func envBigModel() string {
	if v := os.Getenv("OPENAI_MODEL"); v != "" {
		return v
	}
	return "gpt-5.5"
}

// SupportModel returns the small/cerebellum model for auxiliary work
// (OPENAI_MODEL_SUPPORT, falling back to the big model's name so a
// single-model deployment still works).
func SupportModel() string {
	if v := os.Getenv("OPENAI_MODEL_SUPPORT"); v != "" {
		return v
	}
	return envBigModel()
}

// ViolationHook, when set, fires on every enforcement (alerting parity:
// notifyAlert fire-and-forget). Nil-safe.
var ViolationHook func(purpose ModelPurpose, attemptedModel, forcedModel string)

// EnforceModelPolicy guards one model selection at the call site and
// returns the model to actually use. An empty model resolves to the
// default for the purpose's tier (real task → big, auxiliary → support).
// A non-real-task purpose about to spend the big model logs a violation
// and forces the support model.
func EnforceModelPolicy(model string, purpose ModelPurpose) string {
	if strings.TrimSpace(model) == "" {
		if isRealTaskPurpose(purpose) {
			return envBigModel()
		}
		return SupportModel()
	}
	big := envBigModel()
	if !isRealTaskPurpose(purpose) && strings.TrimSpace(model) == big {
		forced := SupportModel()
		fmt.Fprintf(os.Stderr,
			"[model-policy] VIOLATION: purpose %q attempted the BIG model %q. Only real tasks (%s, %s) may use the big model; forcing the support model %q.\n",
			purpose, model, PurposeAgentTurn, PurposeConveneSpeech, forced)
		if ViolationHook != nil {
			ViolationHook(purpose, model, forced)
		}
		return forced
	}
	return model
}

// RealTaskModel resolves the brain model for a real task (a per-agent
// override wins over OPENAI_MODEL).
func RealTaskModel(perAgentOverride string) string {
	if perAgentOverride != "" {
		return perAgentOverride
	}
	return envBigModel()
}
