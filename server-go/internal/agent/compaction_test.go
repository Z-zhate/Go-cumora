package agent

import (
	"fmt"
	"strings"
	"testing"
)

func TestEstimateTokensCJK(t *testing.T) {
	// ASCII: 35 chars → ~10 tokens.
	if got := EstimateTokens(strings.Repeat("a", 35)); got != 10 {
		t.Fatalf("ascii tokens = %d, want 10", got)
	}
	// CJK counts 1:1 — 20 CJK chars → 20 tokens (byte heuristic would
	// undercount at /3.5 of 60 bytes ≈ 17).
	if got := EstimateTokens(strings.Repeat("中", 20)); got != 20 {
		t.Fatalf("cjk tokens = %d, want 20", got)
	}
}

func TestCompactHistoryStage1TruncatesOutputs(t *testing.T) {
	big := "[tool bash] " + strings.Repeat("x", 2000)
	history := []string{"user asks", big}
	res := CompactHistory(history, func(tokens int) bool { return false }) // stage 1 alone suffices
	if res.TruncatedOutputCount != 1 {
		t.Fatalf("stage1 count = %d, want 1", res.TruncatedOutputCount)
	}
	if res.TruncatedOutputBytes <= 0 || res.TruncatedOutputBytes >= len(big) {
		t.Fatalf("stage1 bytes = %d, want in (0, %d)", res.TruncatedOutputBytes, len(big))
	}
	if !strings.Contains(res.Lines[1], compactionMarkerPrefix) {
		t.Fatalf("marker missing: %q", res.Lines[1])
	}
	if !strings.HasPrefix(res.Lines[1], "[tool bash] ") {
		t.Fatalf("head slice lost: %q", res.Lines[1][:30])
	}
}

func TestCompactHistoryStage2DropsOldestPairs(t *testing.T) {
	var history []string
	history = append(history, "prose")
	for i := range 5 {
		history = append(history, fmt.Sprintf("[tool bash] output number %d %s", i, strings.Repeat("y", 50)))
	}
	history = append(history, "final prose")
	// Budget forces drops; KeepRecentPairs=2 protects the last two groups.
	res := CompactHistory(history, func(tokens int) bool { return true })
	if res.DroppedPairCount != 3 {
		t.Fatalf("dropped pairs = %d, want 3", res.DroppedPairCount)
	}
	out := strings.Join(res.Lines, "\n")
	for i := range 3 {
		if strings.Contains(out, fmt.Sprintf("output number %d ", i)) {
			t.Fatalf("old pair %d survived", i)
		}
	}
	for i := 3; i < 5; i++ {
		if !strings.Contains(out, fmt.Sprintf("output number %d ", i)) {
			t.Fatalf("recent pair %d dropped", i)
		}
	}
	if !strings.Contains(out, "earlier tool exchanges dropped") {
		t.Fatalf("drop marker missing:\n%s", out)
	}
}

func TestCompactHistoryWithSummarySplices(t *testing.T) {
	var history []string
	for i := range 4 {
		history = append(history, fmt.Sprintf("[tool bash] result %d %s", i, strings.Repeat("z", 80)))
	}
	calls := 0
	res := CompactHistoryWithSummary(history, func(int) bool { return true },
		func(dropped []string) (string, error) {
			calls++
			return fmt.Sprintf("summary of %d results", len(dropped)), nil
		})
	if calls != 1 {
		t.Fatalf("summarizer calls = %d, want 1", calls)
	}
	if !res.UsedLlmSummary || res.DroppedPairCount != 2 {
		t.Fatalf("res: %+v", res)
	}
	out := strings.Join(res.Lines, "\n")
	if !strings.Contains(out, "summary of 2 results") {
		t.Fatalf("summary not spliced:\n%s", out)
	}
	// Recent pair kept.
	if !strings.Contains(out, "result 3") {
		t.Fatalf("recent pair lost:\n%s", out)
	}
}

func TestCompactHistoryWithSummaryFallsBackOnError(t *testing.T) {
	var history []string
	for i := range 4 {
		history = append(history, fmt.Sprintf("[tool bash] r%d %s", i, strings.Repeat("q", 60)))
	}
	res := CompactHistoryWithSummary(history, func(int) bool { return true },
		func([]string) (string, error) { return "", fmt.Errorf("llm down") })
	if res.UsedLlmSummary {
		t.Fatal("must fall back to drop-and-marker")
	}
	if res.DroppedPairCount == 0 {
		t.Fatalf("fallback must still drop: %+v", res)
	}
}

func TestContextWindowFor(t *testing.T) {
	if ContextWindowFor("gpt-5.5") != 128_000 {
		t.Fatalf("gpt-5 window = %d", ContextWindowFor("gpt-5.5"))
	}
	if ContextWindowFor("claude-opus-4") != 200_000 {
		t.Fatalf("claude window = %d", ContextWindowFor("claude-opus-4"))
	}
	if CompactThresholdFor("gpt-5.5") != 96_000 || HardLimitFor("gpt-5.5") != 121_600 {
		t.Fatalf("thresholds: %d/%d", CompactThresholdFor("gpt-5.5"), HardLimitFor("gpt-5.5"))
	}
}
