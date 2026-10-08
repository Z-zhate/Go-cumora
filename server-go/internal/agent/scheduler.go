// Scheduler — the wake scheduler (GO_MIGRATION.md §4.3 / §2.5 数据流②).
// Listens on CH_MESSAGE_NEW, claims each message exactly once across
// replicas, and fans out wakes to every non-muted agent member with
// budget + mute policy parity to scheduler.ts.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
)

// MessageNewEvent is the CH_MESSAGE_NEW payload (redis.ts parity).
type MessageNewEvent struct {
	Type           string `json:"type"`
	ConversationID string `json:"conversationId"`
	CompanyID      string `json:"companyId,omitempty"`
	Message        struct {
		ID              string `json:"id"`
		ConversationID  string `json:"conversationId"`
		AuthorID        string `json:"authorId"`
		Kind            string `json:"kind"`
		Body            string `json:"body"`
		Sequence        int64  `json:"sequence"`
		QuotedMessageID string `json:"quotedMessageId,omitempty"`
		QuotedAuthorID  string `json:"quotedAuthorId,omitempty"`
	} `json:"message"`
}

// SteerWakePayload is the in-turn steer injection (message body + author
// display name) — carried by the wake so a running turn can react.
type SteerWakePayload struct {
	MessageID      string `json:"messageId"`
	ConversationID string `json:"conversationId"`
	AuthorName     string `json:"authorName"`
	Body           string `json:"body"`
	CompanyID      string `json:"companyId"`
}

// WakeSink is the cloud/BYOA split (wakeOne): phase 2 injects a fake;
// the orchestrator (kubectl ensurePod) and BYOA SSE delivery land later.
type WakeSink interface {
	// Wake delivers one agent wake.
	Wake(ctx context.Context, agentID string, reason, convoID string, steer *SteerWakePayload, triageNote string) error
}

// Scheduler consumes the wake bus.
type Scheduler struct {
	Redis *infra.Redis
	Store *Store
	Sink  WakeSink

	// FanoutConcurrency bounds concurrent recipient work (the wake
	// semaphore; defaults to 8).
	FanoutConcurrency int
	// Triage, when set, runs per cloud recipient before the wake (the
	// inbox-triage gate); nil means wake fail-open (BYOA-style or test).
	Triage func(ctx context.Context, agentID string) (note string, ok bool, err error)

	// ClaimTTL mirrors the wake-claim key TTL (60s).
	ClaimTTL time.Duration

	// Ready, when non-nil, is closed once the subscription is confirmed
	// (so tests can publish only after the bus is live).
	Ready chan struct{}
}

const chMessageNew = "cgpool:msg.new"

// Run blocks consuming CH_MESSAGE_NEW until ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	sub := s.Redis.Subscribe(ctx, chMessageNew)
	defer sub.Close()

	// Drain the initial subscribe confirmation.
	if _, err := sub.Receive(ctx); err != nil {
		return fmt.Errorf("scheduler subscribe: %w", err)
	}
	if s.Ready != nil {
		close(s.Ready)
	}
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-ch:
			if !ok {
				return nil
			}
			s.handleRaw(ctx, msg.Payload)
		}
	}
}

// handleRaw parses + claims + wakes (fire-and-forget per message).
func (s *Scheduler) handleRaw(ctx context.Context, raw string) {
	var payload MessageNewEvent
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return
	}
	if payload.Type != "message.new" || payload.Message.ID == "" {
		return
	}
	ttl := s.ClaimTTL
	if ttl == 0 {
		ttl = 60 * time.Second
	}
	if !s.Redis.Claim(ctx, "cgpool:wake-claim:"+payload.Message.ID, ttl) {
		return // another replica owns this wake
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[scheduler] wake panic for %s: %v", payload.Message.ID, r)
			}
		}()
		if err := s.wake(ctx, payload); err != nil {
			log.Printf("[scheduler] wake failed for %s: %v", payload.Message.ID, err)
		}
	}()
}

// wake routes one message to its recipients (scheduler.ts wake() parity).
func (s *Scheduler) wake(ctx context.Context, payload MessageNewEvent) error {
	conv, err := s.Store.LoadConversationWakeInfo(ctx, payload.ConversationID)
	if err != nil {
		return fmt.Errorf("load conversation: %w", err)
	}

	// Quoted-author resolution for the muted escape hatch.
	quotedAuthorID := payload.Message.QuotedAuthorID
	if quotedAuthorID == "" && payload.Message.QuotedMessageID != "" && len(conv.MutedAgentIDs) > 0 {
		if author, err := s.Store.MessageAuthor(ctx, payload.Message.QuotedMessageID); err == nil {
			quotedAuthorID = author
		}
	}

	authorID := payload.Message.AuthorID
	mutedSet := make(map[string]bool, len(conv.MutedAgentIDs))
	for _, id := range conv.MutedAgentIDs {
		mutedSet[id] = true
	}
	var recipients []string
	for _, m := range conv.Members {
		if m == authorID {
			continue
		}
		isAgent, err := s.Store.IsActiveAgent(ctx, m)
		if err != nil || !isAgent {
			continue
		}
		if mutedSet[m] && !shouldDeliverToMutedAgent(m, conv.Kind, payload.Message.Body, quotedAuthorID) {
			continue
		}
		recipients = append(recipients, m)
	}

	// Agent-driven wakes pay the per-agent activation budget; human-driven
	// wakes are never throttled (parity with scheduler.ts).
	authorIsAgent, err := s.Store.IsAgent(ctx, authorID)
	if err != nil {
		authorIsAgent = false
	}
	if authorIsAgent {
		var allowed []string
		for _, m := range recipients {
			if s.Redis.ConsumeTurnToken(ctx, m, infra.TurnRatePerMin) {
				allowed = append(allowed, m)
			}
		}
		recipients = allowed
	}

	// Steer payload only for user-visible kinds (system notices are noise).
	var steer *SteerWakePayload
	if payload.Message.Kind != "system" && strings.TrimSpace(payload.Message.Body) != "" {
		authorName := payload.Message.AuthorID
		if s.Store != nil {
			authorName = s.Store.ParticipantName(ctx, payload.Message.AuthorID)
		}
		steer = &SteerWakePayload{
			MessageID: payload.Message.ID, ConversationID: payload.ConversationID,
			AuthorName: authorName, Body: payload.Message.Body,
			CompanyID: payload.CompanyID,
		}
	}

	s.fanOut(ctx, recipients, payload.ConversationID, steer)
	return nil
}

func (s *Scheduler) fanOut(ctx context.Context, recipients []string, convoID string, steer *SteerWakePayload) {
	if s.Sink == nil || len(recipients) == 0 {
		return
	}
	limit := s.FanoutConcurrency
	if limit <= 0 {
		limit = 8
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, agentID := range recipients {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[scheduler] fanOut(%s) panic: %v", id, r)
				}
			}()
			// Cloud recipients pay pre-wake triage when configured; BYOA
			// agents triage locally (nil Triage = wake fail-open).
			var note string
			if s.Triage != nil {
				if n, ok, err := s.Triage(ctx, id); err == nil {
					if !ok {
						return // triage said not relevant
					}
					note = n
				}
			}
			if err := s.Sink.Wake(ctx, id, "message.new", convoID, steer, note); err != nil {
				log.Printf("[scheduler] wakeOne(%s) failed: %v", id, err)
			}
		}(agentID)
	}
	wg.Wait()
}

// shouldDeliverToMutedAgent — the muted-room escape hatches (pure, ported
// 1:1): direct conversations, replies to this agent's messages, or an
// explicit @agent-id token. The JS lookahead `(?![-\w])` is expressed as
// `(?:[^-\w]|$)` since Go's regexp (RE2) has no lookahead.
func shouldDeliverToMutedAgent(agentID, conversationKind, body string, quotedAuthorID string) bool {
	if conversationKind == "direct" {
		return true
	}
	if quotedAuthorID == agentID {
		return true
	}
	re := regexp.MustCompile(`(?i)(^|[^\w@])@` + regexp.QuoteMeta(agentID) + `(?:[^-\w]|$)`)
	return re.MatchString(body)
}

// WakeBusSink is the production WakeSink: publishes each wake onto
// cgpool:wake:<agent> so the pod's SSE stream (attachWakeStream parity)
// forwards it. When the agent holds a busy lease, the message body is
// ALSO delivered as a steer event (scheduler.ts steering branch) — rate
// limited per-agent, additive to the wake — plus a typing indicator on
// the source conversation so the human sees immediate acknowledgement.
type PodEnsurer interface {
	EnsurePod(ctx context.Context, key string, manifest []byte) error
}

type AgentHostInfo struct {
	Kind      string
	CompanyID string
	Tier      string
}

type WakeBusSink struct {
	Redis *infra.Redis
	// PodEnsurer is invoked when the wake channel has zero subscribers.
	Ensurer PodEnsurer
	// EnsurePodManifest returns the manifest input for the cloud pod.
	EnsurePodManifest func(agentID, companyID string) []byte
	// CompanyResolver supplies the JWT-pinned tenant for ordinary wakes.
	CompanyResolver func(context.Context, string) (string, error)
	// HostResolver avoids managed Pods for BYOA assignments and free tiers.
	HostResolver    func(context.Context, string) (AgentHostInfo, error)
	SteerRatePerMin int64
	SteerEnabled    bool
	// Synthetic-wake replay window (scheduler.ts:410-418 parity): idle /
	// background_scan wakes have no inbox row, so after a pod spawn they
	// are republished every ReplayInterval until the pod's SSE stream
	// attaches or ReplayWindow elapses. Zero → 20s window / 500ms interval.
	ReplayWindow   time.Duration
	ReplayInterval time.Duration
}

// PublishWake writes one event envelope onto the agent's wake channel.
func PublishWake(ctx context.Context, r *infra.Redis, agentID, kind string, payload map[string]any) error {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["kind"] = kind
	payload["id"] = fmt.Sprintf("w-%d", time.Now().UnixNano())
	payload["at"] = time.Now().UnixMilli()
	b, _ := json.Marshal(payload)
	return r.Publish(ctx, "cgpool:wake:"+agentID, string(b))
}

func (w *WakeBusSink) consumeSteerToken(ctx context.Context, agentID string) bool {
	limit := w.SteerRatePerMin
	if limit <= 0 {
		limit = 30
	}
	key := "cgpool:steer-rate:" + agentID
	now := time.Now()
	window := now.Unix() / 60 // rolling 60s bucket key
	bucket := fmt.Sprintf("%s:%d", key, window)
	n, err := w.Redis.Incr(ctx, bucket)
	if err != nil {
		return false
	}
	if n == 1 {
		_ = w.Redis.Expire(ctx, bucket, 2*time.Minute)
	}
	return n <= limit
}

// Wake implements WakeSink. It first publishes to the agent's SSE
// channel; zero subscribers triggers Node-compatible ensurePod when a
// production pod manifest/ensurer are configured, then retries publish.
func (w *WakeBusSink) Wake(ctx context.Context, agentID, reason, convoID string, steer *SteerWakePayload, triageNote string) error {
	if w.Redis == nil {
		return nil
	}
	payload := map[string]any{"reason": reason, "conversationId": convoID, "kind": "wake", "id": fmt.Sprintf("w-%d", time.Now().UnixNano()), "at": time.Now().UnixMilli()}
	if triageNote != "" {
		payload["triageNote"] = triageNote
	}
	b, _ := json.Marshal(payload)
	subs, err := w.Redis.PublishCount(ctx, "cgpool:wake:"+agentID, string(b))
	if err != nil {
		return err
	}
	if subs == 0 && w.Ensurer != nil && w.EnsurePodManifest != nil {
		companyID := steerCompany(steer)
		if companyID == "" && w.CompanyResolver != nil {
			companyID, _ = w.CompanyResolver(ctx, agentID)
		}
		if w.HostResolver != nil {
			if host, resolveErr := w.HostResolver(ctx, agentID); resolveErr == nil {
				if host.Kind == "local" || host.Kind == "vps" {
					return nil
				}
				if host.CompanyID != "" {
					companyID = host.CompanyID
				}
				if host.Tier == "free" {
					return nil
				}
			}
		}
		manifest := w.EnsurePodManifest(agentID, companyID)
		if len(manifest) > 0 {
			if err := w.Ensurer.EnsurePod(ctx, agentID, manifest); err != nil {
				return err
			}
			if _, err := w.Redis.PublishCount(ctx, "cgpool:wake:"+agentID, string(b)); err != nil {
				return err
			}
			// Synthetic wakes carry no inbox row — replay until the
			// spawned pod's SSE stream attaches (message.new relies on
			// the durable inbox drain instead; BYOA/free tiers returned
			// above).
			if reason != "message.new" {
				w.replayRepliableWake(ctx, agentID, b)
			}
		}
	}
	if !w.SteerEnabled || steer == nil || convoID == "" {
		return nil
	}
	return w.publishSteer(ctx, agentID, convoID, steer)
}

func (w *WakeBusSink) replayWindowValues() (window, interval time.Duration) {
	window, interval = w.ReplayWindow, w.ReplayInterval
	if window <= 0 {
		window = 20 * time.Second
	}
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	return window, interval
}

// replayRepliableWake republishes the wake every interval until a
// subscriber receives it or the window closes (scheduler.ts:410-418).
func (w *WakeBusSink) replayRepliableWake(ctx context.Context, agentID string, payload []byte) {
	window, interval := w.replayWindowValues()
	deadline := time.Now().Add(window)
	for {
		time.Sleep(interval)
		if ctx.Err() != nil {
			return
		}
		n, err := w.Redis.PublishCount(ctx, "cgpool:wake:"+agentID, string(payload))
		if err == nil && n > 0 {
			return
		}
		if !time.Now().Before(deadline) {
			log.Printf("[scheduler] synthetic wake for %s was not delivered after pod start", agentID)
			return
		}
	}
}

func steerCompany(steer *SteerWakePayload) string {
	if steer == nil {
		return ""
	}
	return steer.CompanyID
}

func (w *WakeBusSink) publishSteer(ctx context.Context, agentID, convoID string, steer *SteerWakePayload) error {
	busy, _ := w.Redis.Get(ctx, "cgpool:busy:"+agentID)
	if busy == "" {
		return nil
	}
	if !w.consumeSteerToken(ctx, agentID) {
		log.Printf("[scheduler] steer rate-limited for %s; falling back to wake-only", agentID)
		return nil
	}
	b, _ := json.Marshal(map[string]any{
		"reason": "steer", "conversationId": convoID, "messageId": steer.MessageID,
		"body": steer.Body, "authorName": steer.AuthorName, "companyId": steer.CompanyID,
		"kind": "steer", "id": fmt.Sprintf("w-%d", time.Now().UnixNano()), "at": time.Now().UnixMilli(),
	})
	if err := w.Redis.Publish(ctx, "cgpool:wake:"+agentID, string(b)); err != nil {
		return err
	}
	typing, _ := json.Marshal(map[string]any{
		"type": "typing", "conversationId": convoID, "companyId": steer.CompanyID,
		"agentId": agentID, "done": false, "ts": time.Now().UnixMilli(),
	})
	return w.Redis.Publish(ctx, "cgpool:typing", string(typing))
}
