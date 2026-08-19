package computer

import (
	"context"
	"errors"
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
