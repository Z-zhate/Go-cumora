// History compaction for the turn hop loop (turn-compaction.ts parity).
// Go's history is a flat transcript ([]string of rendered hops), so the
// three Node stages map as:
//
//	stage 1 — truncateOversizedOutputs: any line carrying a tool-output
//	          marker longer than CompactedOutputBytes is head-trimmed in
//	          place.
//	stage 2 — drop oldest tool-call PAIRS with a marker, always keeping
//	          the KeepRecentPairs most recent pairs.
//	stage 3 — LLM summarization: when a Summarizer is wired, the dropped
//	          lines are replaced with one synthetic "[earlier context
//	          summarized]" message instead of a bare marker. Summarizer
//	          failure falls back to the stage-2 marker.
//
// The estimator is CJK-aware (ascii/3.5 + nonAscii) matching
// estimateTokens, so Chinese transcripts don't sail past the budget.
package agent

import (
	"fmt"
	"strings"
)

const (
	// CompactedOutputBytes caps a tool-output line after stage-1 trim.
	CompactedOutputBytes = 600
	// KeepRecentPairs is how many most-recent tool exchanges stage-2 keeps.
	KeepRecentPairs = 2
	// compactionMarkerPrefix tags synthetic lines left by compaction.
	compactionMarkerPrefix = "… [truncated by auto-compaction"
)

// EstimateTokens is the CJK-aware estimator (estimateTokens parity):
// ascii chars ≈ /3.5 tokens, non-ascii count 1:1.
func EstimateTokens(text string) int {
	ascii, nonAscii := 0, 0
	for _, r := range text {
		if r < 0x80 {
			ascii++
		} else {
			nonAscii++
		}
	}
	tokens := int(float64(ascii)/3.5) + nonAscii
	if tokens < 1 && len(text) > 0 {
		tokens = 1
	}
	return tokens
}

// EstimateHistoryTokens sums per-line estimates (estimateHistoryTokens).
func EstimateHistoryTokens(lines []string) int {
	total := 0
	for _, l := range lines {
		total += EstimateTokens(l)
	}
	return total
}

// CompactionResult reports what one pass did (CompactionResult parity).
type CompactionResult struct {
	Lines                []string
	TruncatedOutputBytes int
	TruncatedOutputCount int
	DroppedPairCount     int
	DroppedItemBytes     int
	UsedLlmSummary       bool
}

// historyTokens sums the per-line estimates.
func historyTokens(lines []string) int {
	total := 0
	for _, l := range lines {
		total += EstimateTokens(l)
	}
	return total
}

// isToolOutputLine detects the "[tool name] output" transcript shape the
// runner appends after each executed call.
func isToolOutputLine(line string) bool {
	return strings.HasPrefix(line, "[tool ") || strings.HasPrefix(line, "[steer msg:")
}

// truncateOversizedOutputs trims any tool-output line past
// CompactedOutputBytes, keeping the head slice that usually carries the
// answer.
func truncateOversizedOutputs(history []string) ([]string, int, int) {
	out := make([]string, len(history))
	copy(out, history)
	bytes := 0
	count := 0
	for i, l := range out {
		if !isToolOutputLine(l) || len(l) <= CompactedOutputBytes {
			continue
		}
		head := l[:CompactedOutputBytes]
		bytes += len(l) - len(head)
		count++
		out[i] = fmt.Sprintf("%s%s original %d bytes]", head[:CompactedOutputBytes], compactionMarkerPrefix, len(l))
	}
	return out, bytes, count
}

// partitionHistory splits the transcript into leading prose, tool-pair
// groups (in order), and trailing prose — mirroring partitionHistory's
// leadingNonToolEnd / pairItems / tailNonTool split.
func partitionHistory(history []string) (leadingEnd int, pairs [][]int, trailingStart int) {
	n := len(history)
	i := 0
	for i < n && !isToolOutputLine(history[i]) {
		i++
	}
	leadingEnd = i

	// Each tool line is one exchange group — the flat transcript renders
	// one "[tool name] output" line per executed call, so per-line groups
	// map 1:1 to Node's call_id pairs.
	for ; i < n; i++ {
		if isToolOutputLine(history[i]) {
			pairs = append(pairs, []int{i})
		}
	}
	trailingStart = n
	if len(pairs) > 0 {
		last := pairs[len(pairs)-1]
		trailingStart = last[len(last)-1] + 1
	}
	return leadingEnd, pairs, trailingStart
}

// CompactHistory compacts in two stages without an LLM (compactHistory
// parity): stage 1 output truncation, then drop-oldest-pairs with a
// generic marker until under budget.
func CompactHistory(history []string, stillOverThreshold func(tokens int) bool) *CompactionResult {
	lines, tBytes, tCount := truncateOversizedOutputs(history)
	res := &CompactionResult{Lines: lines, TruncatedOutputBytes: tBytes, TruncatedOutputCount: tCount}
	if !stillOverThreshold(historyTokens(lines)) {
		return res
	}

	_, pairs, _ := partitionHistory(lines)
	dropEligible := pairs
	if len(pairs) > KeepRecentPairs {
		dropEligible = pairs[:len(pairs)-KeepRecentPairs]
	} else {
		dropEligible = nil
	}
	dropped := map[int]bool{}
	for _, grp := range dropEligible {
		for _, idx := range grp {
			res.DroppedItemBytes += len(lines[idx])
			dropped[idx] = true
		}
		res.DroppedPairCount++
	}
	if res.DroppedPairCount == 0 {
		return res
	}
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		if dropped[i] {
			continue
		}
		out = append(out, l)
	}
	// Insert one marker where the first dropped group began.
	markerAt := len(out)
	for i, idx := range sortedInts(dropped) {
		_ = i
		markerAt = idx
		break
	}
	marker := fmt.Sprintf("%s earlier tool exchanges dropped by auto-compaction (%d pairs, %d bytes)]",
		compactionMarkerPrefix, res.DroppedPairCount, res.DroppedItemBytes)
	if markerAt > len(out) {
		markerAt = len(out)
	}
	out = append(out[:markerAt], append([]string{marker}, out[markerAt:]...)...)
	res.Lines = out
	return res
}

// CompactHistoryWithSummary adds stage 3: when stage 1 isn't enough, the
// dropped lines are summarized via the callback and spliced as one
// synthetic line; on failure it falls back to CompactHistory
// (compactHistoryWithSummary parity).
func CompactHistoryWithSummary(history []string, stillOverThreshold func(tokens int) bool, summarize func(dropped []string) (string, error)) *CompactionResult {
	lines, tBytes, tCount := truncateOversizedOutputs(history)
	if !stillOverThreshold(historyTokens(lines)) {
		return &CompactionResult{Lines: lines, TruncatedOutputBytes: tBytes, TruncatedOutputCount: tCount}
	}

	_, pairs, _ := partitionHistory(lines)
	dropEligible := pairs
	if len(pairs) > KeepRecentPairs {
		dropEligible = pairs[:len(pairs)-KeepRecentPairs]
	} else {
		dropEligible = nil
	}
	if len(dropEligible) == 0 {
		return &CompactionResult{Lines: lines, TruncatedOutputBytes: tBytes, TruncatedOutputCount: tCount}
	}

	dropped := map[int]bool{}
	var droppedLines []string
	bytes := 0
	for _, grp := range dropEligible {
		for _, idx := range grp {
			dropped[idx] = true
			droppedLines = append(droppedLines, lines[idx])
			bytes += len(lines[idx])
		}
	}
	summary, err := summarize(droppedLines)
	if err != nil {
		// Fall back to the pure-drop path.
		fallback := CompactHistory(history, stillOverThreshold)
		return fallback
	}

	firstDropped := len(lines)
	for _, idx := range sortedInts(dropped) {
		firstDropped = idx
		break
	}
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		if dropped[i] {
			if i == firstDropped {
				out = append(out, fmt.Sprintf("%s summary of %d dropped tool exchanges (%d bytes): %s]",
					compactionMarkerPrefix, len(dropEligible), bytes, summary))
			}
			continue
		}
		out = append(out, l)
	}
	return &CompactionResult{
		Lines: out, TruncatedOutputBytes: tBytes, TruncatedOutputCount: tCount,
		DroppedPairCount: len(dropEligible), DroppedItemBytes: bytes, UsedLlmSummary: true,
	}
}

func sortedInts(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// ContextWindowFor returns the model's token budget (contextWindowFor
// parity). Unknown models get a conservative 128k default.
func ContextWindowFor(model string) int {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "gpt-4.1"), strings.Contains(m, "gpt-4o"):
		return 128_000
	case strings.Contains(m, "claude"):
		return 200_000
	case strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return 200_000
	}
	return 128_000
}

// CompactThresholdFor is the soft trigger: 75% of the window.
func CompactThresholdFor(model string) int {
	return ContextWindowFor(model) * 75 / 100
}

// HardLimitFor is the hard ceiling: 95% of the window.
func HardLimitFor(model string) int {
	return ContextWindowFor(model) * 95 / 100
}
