package computer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrOrchestratorClosed = errors.New("computer orchestrator closed")

// KubectlRunner is deliberately small so tests can inject a fake and
// production can wrap exec.Command("kubectl") or client-go later.
type KubectlRunner interface {
	Apply(ctx context.Context, manifest []byte) error
}

type orchestrationCall struct {
	done chan struct{}
	err  error
}

// Orchestrator keeps ensurePod idempotent under concurrent wakes. A single
// key has one in-flight apply; different keys are bounded by MaxConcurrent and
// every apply has a hard timeout.
type Orchestrator struct {
	runner        KubectlRunner
	maxConcurrent int
	timeout       time.Duration
	sem           *Semaphore
	mu            sync.Mutex
	inFlight      map[string]*orchestrationCall
	closed        bool
}

func NewOrchestrator(runner KubectlRunner, maxConcurrent int, timeout time.Duration) *Orchestrator {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Orchestrator{
		runner:        runner,
		maxConcurrent: maxConcurrent,
		timeout:       timeout,
		sem:           NewSemaphore(maxConcurrent),
		inFlight:      make(map[string]*orchestrationCall),
	}
}

func (o *Orchestrator) EnsurePod(ctx context.Context, key string, manifest []byte) error {
	if key == "" {
		return errors.New("pod key required")
	}
	if o.runner == nil {
		return errors.New("kubectl runner not configured")
	}
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return ErrOrchestratorClosed
	}
	if call := o.inFlight[key]; call != nil {
		o.mu.Unlock()
		select {
		case <-call.done:
			return call.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &orchestrationCall{done: make(chan struct{})}
	o.inFlight[key] = call
	o.mu.Unlock()

	call.err = o.apply(ctx, manifest)
	o.mu.Lock()
	delete(o.inFlight, key)
	close(call.done)
	o.mu.Unlock()
	return call.err
}

func (o *Orchestrator) apply(ctx context.Context, manifest []byte) error {
	if err := o.sem.Acquire(ctx); err != nil {
		return err
	}
	defer o.sem.Release()
	applyCtx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	return o.runner.Apply(applyCtx, manifest)
}

func (o *Orchestrator) Close() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
}

func (o *Orchestrator) InFlight() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.inFlight)
}

// FuseAdmission preserves the 90% memory admission rule used before spawning
// a pod. Bump is the estimated post-spawn working-set increase.
type FuseAdmission struct {
	Threshold float64
}

func (a FuseAdmission) Allow(usedBytes, limitBytes, bumpBytes uint64) bool {
	threshold := a.Threshold
	if threshold <= 0 || threshold > 1 {
		threshold = 0.90
	}
	if limitBytes == 0 {
		return false
	}
	return float64(usedBytes+bumpBytes)/float64(limitBytes) < threshold
}

// --- FUSE cluster-pressure monitor (orchestrator.ts parity) ------------

// FusePressureThresholds mirrors orchestrator-cluster.test.ts:
// pending ≥ 20 OR fuse ratio ≥ 0.95 sustained 5 min → alert, with a
// 30 min cooldown between fires.
type FusePressureThresholds struct {
	PendingMin     int
	RatioMin       float64
	SustainedMs    int64
	AlertCooldownMs int64
}

// DefaultFusePressureThresholds returns the production values.
func DefaultFusePressureThresholds() FusePressureThresholds {
	return FusePressureThresholds{
		PendingMin: 20, RatioMin: 0.95,
		SustainedMs: 5 * 60_000, AlertCooldownMs: 30 * 60_000,
	}
}

// FusePressureState is the sampler's rolling state.
type FusePressureState struct {
	LastSampleAt  int64
	PressureSince int64
	LastAlertAt   int64
}

// EvaluateFusePressureSample runs one decision: pressed when pending
// ≥ pendingMin OR ratio ≥ ratioMin; fires the alert once the pressure
// has been sustained ≥ sustainedMs and the cooldown has elapsed.
// Returns fire=true + reason on alert, false otherwise. Mirrors
// orchestrator.ts evaluateFusePressureSample.
func EvaluateFusePressureSample(state *FusePressureState, pending int, fuseRatio float64, now int64, t FusePressureThresholds) (fire bool, reason string) {
	state.LastSampleAt = now
	pressed := pending >= t.PendingMin || fuseRatio >= t.RatioMin
	if !pressed {
		state.PressureSince = 0
		return false, "no pressure"
	}
	if state.PressureSince == 0 {
		state.PressureSince = now
		return false, "pressure started"
	}
	if now-state.PressureSince < t.SustainedMs {
		return false, "pressure building"
	}
	if state.LastAlertAt != 0 && now-state.LastAlertAt < t.AlertCooldownMs {
		return false, "cooldown"
	}
	state.LastAlertAt = now
	return true, fmt.Sprintf("pending=%d fuseRatio=%.0f%%", pending, fuseRatio*100)
}

// StuckWaitingReasons is the set of K8s waiting reasons that indicate a
// Pod stuck in Pending (orchestrator.ts STUCK_WAITING_REASONS).
var StuckWaitingReasons = map[string]bool{
	"Unschedulable": true,
	"ImagePullBackOff": true,
	"ErrImagePull": true,
	"CreateContainerConfigError": true,
	"CrashLoopBackOff": true,
	"CreateContainerError": true,
}

// StuckPendingReason returns a diagnostic string when the Pending pod
// is stuck (one of the bad waiting reasons), or "" when it is still
// legitimately pending (e.g. ContainerCreating).
func StuckPendingReason(waitingReasons []string) string {
	for _, r := range waitingReasons {
		if StuckWaitingReasons[r] {
			return r
		}
	}
	return ""
}
