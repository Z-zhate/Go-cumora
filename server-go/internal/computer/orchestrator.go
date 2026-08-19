package computer

import (
	"context"
	"errors"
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
