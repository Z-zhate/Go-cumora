package computer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeKubectl struct {
	mu        sync.Mutex
	calls     int
	active    int
	maxActive int
	delay     time.Duration
	err       error
}

func (f *fakeKubectl) Delete(_ context.Context, _, _ string) error { return nil }

func (f *fakeKubectl) Apply(ctx context.Context, _ []byte) error {
	f.mu.Lock()
	f.calls++
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	select {
	case <-time.After(f.delay):
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestOrchestratorDeduplicatesInFlightApply(t *testing.T) {
	fake := &fakeKubectl{delay: 20 * time.Millisecond}
	o := NewOrchestrator(fake, 2, time.Second)
	defer o.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- o.EnsurePod(context.Background(), "agent-a", []byte("manifest"))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.calls != 1 {
		t.Fatalf("expected one apply, got %d", fake.calls)
	}
}

func TestOrchestratorBoundsDifferentKeysAndTimeouts(t *testing.T) {
	fake := &fakeKubectl{delay: 30 * time.Millisecond}
	o := NewOrchestrator(fake, 1, 10*time.Millisecond)
	defer o.Close()
	var wg sync.WaitGroup
	for _, key := range []string{"a", "b"} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			if err := o.EnsurePod(context.Background(), key, nil); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s error = %v", key, err)
			}
		}(key)
	}
	wg.Wait()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.maxActive > 1 {
		t.Fatalf("concurrency exceeded: %d", fake.maxActive)
	}
}

func TestFuseAdmission(t *testing.T) {
	a := FuseAdmission{Threshold: 0.90}
	if !a.Allow(700, 1000, 100) {
		t.Fatal("70% + 10% should be admitted")
	}
	if a.Allow(800, 1000, 100) {
		t.Fatal("90% should be rejected")
	}
	if a.Allow(0, 0, 0) {
		t.Fatal("unknown limit must fail closed")
	}
}

// TestEvaluateFusePressureSample covers the orchestrator-cluster
// pressure monitor: no pressure → no fire; sustained pressure past the
// window fires once; cooldown suppresses repeat fires; ratio alone
// (low pending) can still trip.
func TestEvaluateFusePressureSample(t *testing.T) {
	th := DefaultFusePressureThresholds()
	state := &FusePressureState{}
	t0 := int64(1_000_000)

	// No pressure: never fires, resets the sustain window.
	fire, reason := EvaluateFusePressureSample(state, 5, 0.5, t0, th)
	if fire || reason != "no pressure" {
		t.Fatalf("no pressure: fire=%v reason=%q", fire, reason)
	}
	fire, _ = EvaluateFusePressureSample(state, 5, 0.5, t0+6*60_000, th)
	if fire {
		t.Fatal("no pressure should not fire")
	}
	if state.PressureSince != 0 {
		t.Fatal("pressureSince must reset on no-pressure sample")
	}

	// Sustained 5 min past threshold → fire exactly once, cooldown blocks.
	state = &FusePressureState{}
	fire, reason = EvaluateFusePressureSample(state, 30, 0.5, t0, th)
	if fire {
		t.Fatalf("first sample must not fire: %q", reason)
	}
	fire, reason = EvaluateFusePressureSample(state, 30, 0.5, t0+3*60_000, th)
	if fire {
		t.Fatalf("3min not sustained: %q", reason)
	}
	fire, reason = EvaluateFusePressureSample(state, 30, 0.5, t0+6*60_000, th)
	if !fire {
		t.Fatalf("sustained pressure must fire: %q", reason)
	}
	// Immediately after: cooldown.
	fire, _ = EvaluateFusePressureSample(state, 31, 0.5, t0+6*60_000+1, th)
	if fire {
		t.Fatal("cooldown must suppress repeat fire")
	}
	// After cooldown with continued pressure: fires again.
	fire, _ = EvaluateFusePressureSample(state, 31, 0.5, t0+6*60_000+th.AlertCooldownMs+1, th)
	if !fire {
		t.Fatal("post-cooldown pressure must fire again")
	}

	// Ratio alone (pending low, cluster 98% saturated) trips.
	state = &FusePressureState{}
	EvaluateFusePressureSample(state, 0, 0.98, t0, th)
	_, reason = EvaluateFusePressureSample(state, 0, 0.98, t0+6*60_000, th)
	if !strings.Contains(reason, "fuseRatio") {
		t.Fatalf("ratio trip reason: %q", reason)
	}
}

// TestStuckPendingReason mirrors agents-orchestrator.test.ts:
// ContainerCreating is NOT stuck; Unschedulable/ImagePullBackOff are.
func TestStuckPendingReason(t *testing.T) {
	if got := StuckPendingReason([]string{"ContainerCreating"}); got != "" {
		t.Fatalf("ContainerCreating reported stuck: %q", got)
	}
	if got := StuckPendingReason([]string{"ContainerCreating", "PodInitializing"}); got != "" {
		t.Fatalf("legit pending reported stuck: %q", got)
	}
	if got := StuckPendingReason([]string{"Unschedulable"}); got != "Unschedulable" {
		t.Fatalf("Unschedulable not stuck: %q", got)
	}
	if got := StuckPendingReason([]string{"ContainerCreating", "ImagePullBackOff"}); got != "ImagePullBackOff" {
		t.Fatalf("ImagePullBackOff not stuck: %q", got)
	}
}

// fakeRunner implements KubectlRunner with scripted results.
type fakeRunner struct {
	applied [][]byte
	deleted []string
}

func (f *fakeRunner) Apply(_ context.Context, m []byte) error {
	f.applied = append(f.applied, m)
	return nil
}
func (f *fakeRunner) Delete(_ context.Context, kind, name string) error {
	f.deleted = append(f.deleted, kind+"/"+name)
	return nil
}

// TestParseClusterFuse pins the pure parser: nodes capacity sums to the
// cap; Running+Pending pods count as used; Succeeded/Failed don't.
func TestParseClusterFuse(t *testing.T) {
	nodes := `{"items":[{"status":{"capacity":{"devic.es/fuse":"400"}}},{"status":{"capacity":{"devic.es/fuse":"400"}}}]}`
	pods := `{"items":[
		{"status":{"phase":"Running"}},
		{"status":{"phase":"Pending"}},
		{"status":{"phase":"Succeeded"}},
		{"status":{"phase":"Failed"}},
		{"status":{"phase":"Running"}}
	]}`
	used, cap := ParseClusterFuse(nodes, pods)
	if cap != 800 {
		t.Fatalf("cap = %d, want 800", cap)
	}
	if used != 3 {
		t.Fatalf("used = %d, want 3 (Running×2 + Pending×1)", used)
	}
	// Malformed → 0/0 (no panic).
	u, c := ParseClusterFuse("not json", "")
	if u != 0 || c != 0 {
		t.Fatalf("malformed: %d/%d", u, c)
	}
}

// TestFuseSamplerCacheBumpAdmission covers the 10s TTL cache, spawn
// bump, and the 0.90 admission threshold.
func TestFuseSamplerCacheBumpAdmission(t *testing.T) {
	nodes := `{"items":[{"status":{"capacity":{"devic.es/fuse":"10"}}}]}`
	pods := `{"items":[{"status":{"phase":"Running"}}]}`
	calls := 0
	s := &FuseSampler{Fetch: func(context.Context) (string, string, error) {
		calls++
		return nodes, pods, nil
	}}
	u := s.Sample(context.Background())
	if u.Cap != 10 || u.Used != 1 || u.Ratio != 0.1 || u.Cached {
		t.Fatalf("sample: %+v", u)
	}
	if calls != 1 {
		t.Fatalf("fetch calls = %d", calls)
	}
	if !s.AdmissionAllowed(u) {
		t.Fatal("10% utilization must be admitted")
	}
	// Second sample within TTL → cached, no fetch.
	u2 := s.Sample(context.Background())
	if !u2.Cached || calls != 1 {
		t.Fatalf("cached sample: %+v calls=%d", u2, calls)
	}
	// Bump after spawn: used 1→9 → ratio 0.9 → still below 0.90
	// threshold? 9/10 = 0.9 is NOT < 0.9 → refused.
	for i := 0; i < 8; i++ {
		s.BumpUsed()
	}
	u3 := s.Sample(context.Background())
	if u3.Used != 9 {
		t.Fatalf("bumped used = %d", u3.Used)
	}
	if s.AdmissionAllowed(u3) {
		t.Fatal("90% utilization must be refused (threshold < 0.90)")
	}
	// Fail open on fetch error.
	bad := &FuseSampler{Fetch: func(context.Context) (string, string, error) {
		return "", "", errors.New("kubectl down")
	}}
	u4 := bad.Sample(context.Background())
	if !s.AdmissionAllowed(u4) {
		t.Fatal("fail-open must admit on fetch error")
	}
}

// TestRunPodGCAndPVCGC verifies terminal-pod reap past the age cutoff
// + idle PVC sweep, with the runner recording deletes.
func TestRunPodGCAndPVCGC(t *testing.T) {
	fr := &fakeRunner{}
	now := time.Now()
	pods := []PodInfo{
		{Name: "p-old-failed", Phase: "Failed", CreatedAt: now.Add(-10 * time.Minute)},
		{Name: "p-fresh-succeeded", Phase: "Succeeded", CreatedAt: now.Add(-1 * time.Minute)},
		{Name: "p-fresh-running", Phase: "Running", CreatedAt: now.Add(-2 * time.Minute)},
		{Name: "p-overmax", Phase: "Running", CreatedAt: now.Add(-25 * time.Hour)},
	}
	res := RunPodGC(context.Background(), fr, pods, PodGCOptions{Now: func() time.Time { return now }})
	if res.Deleted != 2 {
		t.Fatalf("pod gc deleted = %d, want 2 (old-failed + overmax); result %+v", res.Deleted, res)
	}
	want := []string{"pod/p-old-failed", "pod/p-overmax"}
	for i, w := range want {
		if len(fr.deleted) <= i || fr.deleted[i] != w {
			t.Fatalf("deleted[%d] = %q, want %q (all: %v)", i, fr.deleted[i], w, fr.deleted)
		}
	}

	fr2 := &fakeRunner{}
	pvcs := []PVCInfo{
		{Name: "chrome-old", LastUsedAt: now.Add(-31 * 24 * time.Hour)},
		{Name: "chrome-fresh", LastUsedAt: now.Add(-1 * 24 * time.Hour)},
	}
	n := RunPVCGC(context.Background(), fr2, pvcs, 30*24*time.Hour, now)
	if n != 1 || len(fr2.deleted) != 1 || fr2.deleted[0] != "pvc/chrome-old" {
		t.Fatalf("pvc gc: n=%d deleted=%v", n, fr2.deleted)
	}
}

func TestExecKubectlRunnerApply(t *testing.T) {
	// Build a tiny shell script that records its argv + stdin to a file.
	tmp := t.TempDir()
	log := filepath.Join(tmp, "log")
	bin := filepath.Join(tmp, "kubectl")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" >> %q
[ -t 0 ] || cat >> %q
`, log, log)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := NewExecKubectlRunner(KubectlRunnerOptions{Binary: bin, Namespace: "poc"})
	if err := r.Apply(context.Background(), []byte("apiVersion: v1\nkind: ConfigMap\n")); err != nil {
		t.Fatalf("apply: %v", err)
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	want := []string{"apply", "-f", "-", "-n", "poc"}
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("missing arg %q in:\n%s", w, got)
		}
	}
	if !strings.Contains(got, "apiVersion: v1") {
		t.Fatalf("manifest not piped on stdin:\n%s", got)
	}
}

func TestExecKubectlRunnerDelete(t *testing.T) {
	tmp := t.TempDir()
	log := filepath.Join(tmp, "log")
	bin := filepath.Join(tmp, "kubectl")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" >> %q
`, log)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	r := NewExecKubectlRunner(KubectlRunnerOptions{Binary: bin, Context: "minikube"})
	if err := r.Delete(context.Background(), "pod", "agent-123"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got, _ := os.ReadFile(log)
	if !strings.Contains(string(got), "delete") || !strings.Contains(string(got), "pod") ||
		!strings.Contains(string(got), "agent-123") || !strings.Contains(string(got), "--context") {
		t.Fatalf("delete args missing:\n%s", got)
	}
}

func TestExecKubectlRunnerMissingBinary(t *testing.T) {
	r := NewExecKubectlRunner(KubectlRunnerOptions{Binary: "/no/such/binary", Timeout: 100 * time.Millisecond})
	err := r.Apply(context.Background(), []byte("{}"))
	if err == nil {
		t.Fatal("expected error when binary missing")
	}
	if !strings.Contains(err.Error(), "kubectl") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPVCGCParserAndPlanner(t *testing.T) {
	raw := []byte(`{"items":[{"metadata":{"name":"agent-alpha-chrome","creationTimestamp":"2026-01-01T00:00:00Z","annotations":{"cumora.dev/agent-id":"agent-alpha"}}},{"metadata":{"name":"agent-beta-chrome","creationTimestamp":"2026-01-02T00:00:00Z"}}]}`)
	pvcs, err := ParsePVCInfos(raw)
	if err != nil || len(pvcs) != 2 {
		t.Fatalf("parse pvcs: %+v %v", pvcs, err)
	}
	if pvcs[0].AgentID != "agent-alpha" || pvcs[1].AgentID != "beta" {
		t.Fatalf("agent ids: %+v", pvcs)
	}
	now := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	departed := now.Add(-time.Hour)
	old := now.Add(-31 * 24 * time.Hour)
	candidates := PlanPVCGC(pvcs, map[string]PVCRecency{"agent-alpha": {DepartedAt: &departed}, "beta": {LastWakeAt: &old}}, now, 30*24*time.Hour)
	if len(candidates) != 2 {
		t.Fatalf("candidates: %+v", candidates)
	}
}

func TestDefaultAgentManifests(t *testing.T) {
	pvc := map[string]any{}
	if err := json.Unmarshal(ChromeProfilePVCManifest("Agent/One", "500Mi", ""), &pvc); err != nil {
		t.Fatal(err)
	}
	meta := pvc["metadata"].(map[string]any)
	if meta["name"] != "agent-agent-one-chrome" {
		t.Fatalf("pvc name: %#v", meta["name"])
	}
	ann := meta["annotations"].(map[string]any)
	if ann["cumora.dev/agent-id"] != "Agent/One" {
		t.Fatalf("annotation: %#v", ann)
	}
	pod := map[string]any{}
	if err := json.Unmarshal(AgentPodManifest(PodManifestOptions{AgentID: "Agent/One", RuntimeToken: "tok", UsePVC: true}), &pod); err != nil {
		t.Fatal(err)
	}
	podMeta := pod["metadata"].(map[string]any)
	if podMeta["name"] != "agent-agent-one" {
		t.Fatalf("pod name: %#v", podMeta["name"])
	}
}

func TestSafePodNamesMatchDNSLengthRules(t *testing.T) {
	longID := strings.Repeat("X", 100)
	if got := SafePodName(longID); len(got) != 63 {
		t.Fatalf("pod name length=%d, want 63 (%q)", len(got), got)
	}
	if got := ChromeProfilePVCName(longID); len(got) != 63 {
		t.Fatalf("pvc name length=%d, want 63 (%q)", len(got), got)
	}
	if got := SafePodName("Agent/One"); got != "agent-agent-one" {
		t.Fatalf("safe pod name=%q", got)
	}
}

func TestParsePodHealth(t *testing.T) {
	h := ParsePodHealth([]byte(`{"status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable"}],"containerStatuses":[{"state":{"waiting":{"reason":"ImagePullBackOff"}}}]}}`))
	if h.Phase != "Pending" || !h.Unschedulable || stuckPodReason(h) != "ImagePullBackOff" {
		t.Fatalf("health: %+v", h)
	}
	if got := ParsePodHealth([]byte("bad")); got.Phase != "" || len(got.WaitingReasons) != 0 {
		t.Fatalf("malformed health: %+v", got)
	}
}

func TestAgentPodManifestAnthropicEnv(t *testing.T) {
	envOf := func(opts PodManifestOptions) map[string]string {
		pod := map[string]any{}
		if err := json.Unmarshal(AgentPodManifest(opts), &pod); err != nil {
			t.Fatal(err)
		}
		container := pod["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
		out := map[string]string{}
		for _, e := range container["env"].([]any) {
			m := e.(map[string]any)
			out[m["name"].(string)] = m["value"].(string)
		}
		return out
	}

	set := envOf(PodManifestOptions{
		AgentID: "a", RuntimeToken: "tok",
		AnthropicBaseURL: "https://api.minimaxi.com/anthropic", AnthropicToken: "sk-cp-test",
		AnthropicModel: "minimax-m2.5", AnthropicSmallModel: "minimax-m2.5",
	})
	for name, want := range map[string]string{
		"ANTHROPIC_BASE_URL":         "https://api.minimaxi.com/anthropic",
		"ANTHROPIC_AUTH_TOKEN":       "sk-cp-test",
		"ANTHROPIC_MODEL":            "minimax-m2.5",
		"ANTHROPIC_SMALL_FAST_MODEL": "minimax-m2.5",
	} {
		if got := set[name]; got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}

	unset := envOf(PodManifestOptions{AgentID: "a", RuntimeToken: "tok"})
	for _, name := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL"} {
		if v, ok := unset[name]; ok {
			t.Fatalf("%s unexpectedly present = %q", name, v)
		}
	}
}

func TestAgentPodManifestExtraEnv(t *testing.T) {
	opts := PodManifestOptions{AgentID: "my-agent", RuntimeToken: "tok", OpenAIKey: "orig-key", OpenAIBaseURL: "https://orig.example"}
	opts.ExtraEnv = map[string]string{
		"OPENAI_API_KEY":       "override-key",                         // replaces the fixed entry in place
		"ANTHROPIC_BASE_URL":   "https://api.minimaxi.com/anthropic",   // appended (claude channel)
		"ANTHROPIC_MODEL":      "minimax-m2.5",
		"CUMORA_AGENT_SERVICE": "claude",
		"EMPTY_SHOULD_DROP":    "", // empty values never land
	}
	manifest := AgentPodManifest(opts)
	var pod struct {
		Spec struct {
			Containers []struct {
				Env []map[string]string `json:"env"`
			} `json:"containers"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(manifest, &pod); err != nil {
		t.Fatal(err)
	}
	env := pod.Spec.Containers[0].Env
	got := map[string]string{}
	for _, e := range env {
		got[e["name"]] = e["value"]
	}
	if got["OPENAI_API_KEY"] != "override-key" {
		t.Fatalf("OPENAI_API_KEY = %q, want override-key (fixed entry replaced)", got["OPENAI_API_KEY"])
	}
	if got["ANTHROPIC_BASE_URL"] != "https://api.minimaxi.com/anthropic" {
		t.Fatalf("ANTHROPIC_BASE_URL = %q", got["ANTHROPIC_BASE_URL"])
	}
	if got["CUMORA_AGENT_SERVICE"] != "claude" {
		t.Fatalf("CUMORA_AGENT_SERVICE = %q", got["CUMORA_AGENT_SERVICE"])
	}
	if _, ok := got["EMPTY_SHOULD_DROP"]; ok {
		t.Fatal("empty ExtraEnv value must be dropped")
	}
	if len(env) != 11 { // 8 fixed + 3 extras (OPENAI_API_KEY is a replace)
		t.Fatalf("env entries = %d, want 11", len(env))
	}

	// No ExtraEnv → output unchanged (byte-level backward compatibility).
	base := AgentPodManifest(PodManifestOptions{AgentID: "plain", RuntimeToken: "t", OpenAIKey: "k"})
	if len(base) == 0 || !strings.Contains(string(base), `"name":"OPENAI_API_KEY"`) {
		t.Fatalf("base manifest broken")
	}
}
