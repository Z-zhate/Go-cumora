package agent

import "testing"

func TestEnforceModelPolicy(t *testing.T) {
	t.Setenv("OPENAI_MODEL", "gpt-5.5")
	t.Setenv("OPENAI_MODEL_SUPPORT", "gpt-4o-mini")

	// Real task keeps the big model.
	if got := EnforceModelPolicy("gpt-5.5", PurposeAgentTurn); got != "gpt-5.5" {
		t.Fatalf("agent-turn: %q", got)
	}
	if got := EnforceModelPolicy("", PurposeConveneSpeech); got == "" {
		t.Fatal("convene-speech empty")
	}
	// Auxiliary purpose on the big model → forced to support.
	if got := EnforceModelPolicy("gpt-5.5", PurposeCompaction); got != "gpt-4o-mini" {
		t.Fatalf("compaction forced = %q, want gpt-4o-mini", got)
	}
	if got := EnforceModelPolicy("gpt-5.5", PurposeInboxTriage); got != "gpt-4o-mini" {
		t.Fatalf("triage forced = %q", got)
	}
	// Auxiliary purpose already on support → unchanged.
	if got := EnforceModelPolicy("gpt-4o-mini", PurposeAgenda); got != "gpt-4o-mini" {
		t.Fatalf("agenda passthrough = %q", got)
	}
}

func TestSupportModelFallback(t *testing.T) {
	t.Setenv("OPENAI_MODEL", "")
	t.Setenv("OPENAI_MODEL_SUPPORT", "")
	// No envs at all → SupportModel falls back to the default big name so
	// single-model deployments still resolve.
	if SupportModel() != envBigModel() {
		t.Fatalf("fallback mismatch: %q vs %q", SupportModel(), envBigModel())
	}
}
