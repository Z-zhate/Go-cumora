package computer

import (
	"context"
	"sync"
	"time"
)

const (
	DefaultWakeDebounce      = 2500 * time.Millisecond
	DefaultBigBrainParallel  = 6
	DefaultTriageParallel    = 8
	DefaultMinSpawnInterval  = 500 * time.Millisecond
	DefaultMaxSpawnInterval  = 8 * time.Second
	DefaultEngineCooldown    = 60 * time.Second
	DefaultInboxPollInterval = 20 * time.Second
	adaptiveOKBeforeHalve    = 5
)

// Wake is one server wake notification. Events arriving during the debounce
// window are intentionally content-blind and are folded into one turn.
type Wake struct {
	AgentID        string
	ConversationID string
	Reason         string
	Direct         bool
}

// CoordinatorConfig contains the coordination defenses from COORDINATION.md.
type CoordinatorConfig struct {
	Debounce         time.Duration
	BigBrainParallel int
	TriageParallel   int
	MinSpawnInterval time.Duration
	MaxSpawnInterval time.Duration
	EngineCooldown   time.Duration
}

func DefaultCoordinatorConfig() CoordinatorConfig {
	return CoordinatorConfig{
		Debounce:         DefaultWakeDebounce,
		BigBrainParallel: DefaultBigBrainParallel,
		TriageParallel:   DefaultTriageParallel,
		MinSpawnInterval: DefaultMinSpawnInterval,
		MaxSpawnInterval: DefaultMaxSpawnInterval,
		EngineCooldown:   DefaultEngineCooldown,
	}
}

// Semaphore is a FIFO-ish bounded concurrency gate for local engine calls.
type Semaphore struct {
	mu       sync.Mutex
	limit    int
	inFlight int
	waiters  []chan struct{}
}

func NewSemaphore(limit int) *Semaphore {
	if limit < 1 {
		limit = 1
	}
	return &Semaphore{limit: limit}
}

func (s *Semaphore) Acquire(ctx context.Context) error {
	s.mu.Lock()
	if s.inFlight < s.limit {
		s.inFlight++
		s.mu.Unlock()
		return nil
	}
	ready := make(chan struct{})
	s.waiters = append(s.waiters, ready)
	s.mu.Unlock()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for i := range s.waiters {
			if s.waiters[i] == ready {
				s.waiters = append(s.waiters[:i], s.waiters[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *Semaphore) Release() {
	s.mu.Lock()
	if s.inFlight > 0 {
		s.inFlight--
	}
	if len(s.waiters) > 0 {
		next := s.waiters[0]
		s.waiters = s.waiters[1:]
		s.inFlight++
		close(next)
	}
	s.mu.Unlock()
}

func (s *Semaphore) InFlight() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inFlight
}

// AdaptivePacer spaces all local CLI starts and adapts to provider throttling.
type AdaptivePacer struct {
	mu            sync.Mutex
	base          time.Duration
	current       time.Duration
	max           time.Duration
	next          time.Time
	consecutiveOK int
}

func NewAdaptivePacer(base, max time.Duration) *AdaptivePacer {
	if base < 0 {
		base = 0
	}
	if max < base {
		max = base
	}
	return &AdaptivePacer{base: base, current: base, max: max}
}

func (p *AdaptivePacer) Gate(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	earliest := now
	if p.next.After(earliest) {
		earliest = p.next
	}
	p.next = earliest.Add(p.current)
	wait := earliest.Sub(now)
	p.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *AdaptivePacer) OnRateLimited() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current == 0 {
		return
	}
	next := p.current * 2
	if next > p.max {
		next = p.max
	}
	if next < p.base {
		next = p.base
	}
	p.current = next
	p.consecutiveOK = 0
}

func (p *AdaptivePacer) OnOK() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current == p.base {
		return
	}
	p.consecutiveOK++
	if p.consecutiveOK < adaptiveOKBeforeHalve {
		return
	}
	p.current /= 2
	if p.current < p.base {
		p.current = p.base
	}
	p.consecutiveOK = 0
}

func (p *AdaptivePacer) Interval() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.current
}

type agentWakeState struct {
	mu           sync.Mutex
	pending      []Wake
	busy         bool
	pendingRerun bool
	timer        *time.Timer
	cooldownEnd  time.Time
}

// WakeCoordinator coalesces wakes per agent and invokes one turn callback for
// each debounced batch. A busy agent gets one rerun marker instead of an
// unbounded goroutine queue.
type WakeCoordinator struct {
	cfg      CoordinatorConfig
	bigBrain *Semaphore
	triage   *Semaphore
	pacer    *AdaptivePacer
	mu       sync.Mutex
	agents   map[string]*agentWakeState
	onTurn   func(context.Context, string, []Wake) error
	closed   bool
}

func NewWakeCoordinator(cfg CoordinatorConfig, onTurn func(context.Context, string, []Wake) error) *WakeCoordinator {
	if cfg.Debounce <= 0 {
		cfg.Debounce = DefaultWakeDebounce
	}
	if cfg.EngineCooldown <= 0 {
		cfg.EngineCooldown = DefaultEngineCooldown
	}
	return &WakeCoordinator{
		cfg:      cfg,
		bigBrain: NewSemaphore(cfg.BigBrainParallel),
		triage:   NewSemaphore(cfg.TriageParallel),
		pacer:    NewAdaptivePacer(cfg.MinSpawnInterval, cfg.MaxSpawnInterval),
		agents:   make(map[string]*agentWakeState),
		onTurn:   onTurn,
	}
}

func (c *WakeCoordinator) state(agentID string) *agentWakeState {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.agents[agentID]
	if state == nil {
		state = &agentWakeState{}
		c.agents[agentID] = state
	}
	return state
}

func (c *WakeCoordinator) Submit(ctx context.Context, wake Wake) error {
	if wake.AgentID == "" {
		return nil
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return context.Canceled
	}
	state := c.state(wake.AgentID)
	state.mu.Lock()
	if !state.cooldownEnd.IsZero() && time.Now().Before(state.cooldownEnd) {
		state.mu.Unlock()
		return nil
	}
	state.pending = append(state.pending, wake)
	if state.busy {
		state.pendingRerun = true
		state.mu.Unlock()
		return nil
	}
	if state.timer == nil {
		state.timer = time.AfterFunc(c.cfg.Debounce, func() { c.startTurn(context.Background(), wake.AgentID) })
	}
	state.mu.Unlock()
	return nil
}

func (c *WakeCoordinator) startTurn(ctx context.Context, agentID string) {
	state := c.state(agentID)
	state.mu.Lock()
	batch := append([]Wake(nil), state.pending...)
	state.pending = nil
	state.timer = nil
	if len(batch) == 0 || state.busy {
		state.mu.Unlock()
		return
	}
	state.busy = true
	state.mu.Unlock()

	go func() {
		err := error(nil)
		if c.onTurn != nil {
			err = c.onTurn(ctx, agentID, batch)
		}
		state.mu.Lock()
		if err != nil {
			// The caller marks provider throttling separately through
			// RateLimited; ordinary errors only finish this coalesced turn.
		}
		state.busy = false
		runAgain := state.pendingRerun && len(state.pending) > 0
		state.pendingRerun = false
		state.mu.Unlock()
		if runAgain {
			_ = c.Submit(context.Background(), Wake{AgentID: agentID, Reason: "rerun (coalesced wake)"})
		}
	}()
}

func (c *WakeCoordinator) RateLimited(agentID string) {
	state := c.state(agentID)
	state.mu.Lock()
	state.cooldownEnd = time.Now().Add(c.cfg.EngineCooldown)
	state.pendingRerun = false
	state.mu.Unlock()
	c.pacer.OnRateLimited()
}

func (c *WakeCoordinator) TurnOK()               { c.pacer.OnOK() }
func (c *WakeCoordinator) Pacer() *AdaptivePacer { return c.pacer }
func (c *WakeCoordinator) BigBrain() *Semaphore  { return c.bigBrain }
func (c *WakeCoordinator) Triage() *Semaphore    { return c.triage }

func (c *WakeCoordinator) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	states := make([]*agentWakeState, 0, len(c.agents))
	for _, state := range c.agents {
		states = append(states, state)
	}
	c.mu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		if state.timer != nil {
			state.timer.Stop()
			state.timer = nil
		}
		state.pending = nil
		state.pendingRerun = false
		state.mu.Unlock()
	}
}
