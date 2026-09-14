package computer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type PodManifestOptions struct {
	AgentID, Image, RuntimeURL, RuntimeToken, OpenAIKey, OpenAIBaseURL string
	IdleMS, NoWorkMS                                                   int64
	UsePVC                                                             bool
	PVCSize, StorageClass                                              string
	// RuntimeSecret is mirrored as AGENT_RUNTIME_SECRET inside the Pod so the
	// agent's env.ts guard (dev default in production) does not trip.
	RuntimeSecret string
	// Optional claude-CLI channel: when set, these land as ANTHROPIC_* env
	// on the agent Pod (pod-agent's OpenAI path ignores them).
	AnthropicBaseURL, AnthropicToken, AnthropicModel, AnthropicSmallModel string
	// ExtraEnv merges after every fixed/conditional entry: an existing key
	// is replaced in place, a new key is appended. Empty values are dropped.
	// Drives the per-user pod service configuration (user_pod_configs).
	ExtraEnv map[string]string
}

func SafePodName(agentID string) string {
	s := strings.ToLower(agentID)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	name := "agent-" + slug
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

func ChromeProfilePVCName(agentID string) string {
	name := SafePodName(agentID) + "-chrome"
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

func ChromeProfilePVCManifest(agentID, size, storageClass string) []byte {
	if size == "" {
		size = "500Mi"
	}
	meta := map[string]any{"name": ChromeProfilePVCName(agentID), "labels": map[string]string{"app": "cgpool-agent", "cgpool.agent": strings.TrimPrefix(SafePodName(agentID), "agent-")}, "annotations": map[string]string{"cgpool.dev/agent-id": agentID}}
	spec := map[string]any{"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": size}}}
	if storageClass != "" {
		spec["storageClassName"] = storageClass
	}
	b, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta, "spec": spec})
	return b
}

func AgentPodManifest(opts PodManifestOptions) []byte {
	if opts.Image == "" {
		opts.Image = "quay.io/yetoneful/cgpool-agent-computer:dev"
	}
	if opts.RuntimeURL == "" {
		opts.RuntimeURL = "http://host.docker.internal:8787/runtime"
	}
	if opts.PVCSize == "" {
		opts.PVCSize = "500Mi"
	}
	// Defaults keep an agent pod warm across multi-turn conversations
	// (pod-agent runs IdleMS=10min: re-using a pod skips the ~4s claude
	// init + ~1.5s container start, so subsequent replies are ~LLM-only).
	// NoWorkMS=5min prevents pods spawned for a wake that never arrives
	// (e.g. triage-rejected) from sitting idle for the full Idle window.
	if opts.IdleMS == 0 {
		opts.IdleMS = 10 * 60 * 1000
	}
	if opts.NoWorkMS == 0 {
		opts.NoWorkMS = 5 * 60 * 1000
	}
	vol := map[string]any{"name": "chrome-profile"}
	if opts.UsePVC {
		vol["persistentVolumeClaim"] = map[string]string{"claimName": ChromeProfilePVCName(opts.AgentID)}
	} else {
		vol["emptyDir"] = map[string]string{"sizeLimit": opts.PVCSize}
	}
	security := map[string]any{"appArmorProfile": map[string]string{"type": "Unconfined"}, "capabilities": map[string]any{"add": []string{"SYS_ADMIN"}}}
	// orbstack 本地仅 1 个 fuse 设备，限制并发为 1 会导致 all-hands 同时唤醒 4 个 Agent 时 3 个 Pending。
	// 本地开发去掉 fuse 资源申领，FUSE 仍可用（host 的 /dev/fuse 已挂载），仅 GKE 生产保留该申领。
	// 如需恢复，可在 CGPOOL_AGENT_NAMESPACE != "default" 时再加回。
	container := map[string]any{
		"name": "agent-computer", "image": opts.Image, "imagePullPolicy": "IfNotPresent", "securityContext": security,
		"resources":    map[string]any{"requests": map[string]any{"cpu": "50m", "memory": "320Mi"}, "limits": map[string]any{"cpu": "2500m", "memory": "4Gi"}}, // 4Gi: browser-heavy turns accumulate page snapshots in turn history; 1.5Gi OOMKilled atlas mid-loop (exit 137)
		"volumeMounts": []map[string]string{{"name": "chrome-profile", "mountPath": "/opt/chrome-profile"}},
		"env":          []map[string]string{{"name": "CGPOOL_AGENT_ID", "value": opts.AgentID}, {"name": "CGPOOL_AGENT_RUNTIME_URL", "value": opts.RuntimeURL}, {"name": "CGPOOL_AGENT_IDLE_MS", "value": fmt.Sprint(opts.IdleMS)}, {"name": "CGPOOL_AGENT_NO_WORK_MS", "value": fmt.Sprint(opts.NoWorkMS)}, {"name": "CGPOOL_PERSONA_DIR", "value": "/workspace"}, {"name": "CGPOOL_AGENT_RUNTIME_TOKEN", "value": opts.RuntimeToken}, {"name": "AGENT_RUNTIME_SECRET", "value": opts.RuntimeSecret}, {"name": "REDIS_URL", "value": "redis://host.docker.internal:6380"}, {"name": "OPENAI_API_KEY", "value": opts.OpenAIKey}, {"name": "OPENAI_BASE_URL", "value": opts.OpenAIBaseURL}},
	}
	if opts.AnthropicBaseURL != "" {
		container["env"] = append(container["env"].([]map[string]string),
			map[string]string{"name": "ANTHROPIC_BASE_URL", "value": opts.AnthropicBaseURL})
	}
	if opts.AnthropicToken != "" {
		container["env"] = append(container["env"].([]map[string]string),
			map[string]string{"name": "ANTHROPIC_AUTH_TOKEN", "value": opts.AnthropicToken})
	}
	if opts.AnthropicModel != "" {
		container["env"] = append(container["env"].([]map[string]string),
			map[string]string{"name": "ANTHROPIC_MODEL", "value": opts.AnthropicModel})
	}
	if opts.AnthropicSmallModel != "" {
		container["env"] = append(container["env"].([]map[string]string),
			map[string]string{"name": "ANTHROPIC_SMALL_FAST_MODEL", "value": opts.AnthropicSmallModel})
	}
	for k, v := range opts.ExtraEnv {
		if v == "" {
			continue
		}
		env := container["env"].([]map[string]string)
		replaced := false
		for i := range env {
			if env[i]["name"] == k {
				env[i]["value"] = v
				replaced = true
				break
			}
		}
		if !replaced {
			env = append(env, map[string]string{"name": k, "value": v})
		}
		container["env"] = env
	}
	meta := map[string]any{"name": SafePodName(opts.AgentID), "labels": map[string]string{"app": "cgpool-agent", "cgpool.agent": strings.TrimPrefix(SafePodName(opts.AgentID), "agent-")}}
	spec := map[string]any{"restartPolicy": "OnFailure", "containers": []any{container}, "tolerations": []map[string]string{{"key": "cloud.google.com/gke-spot", "operator": "Equal", "value": "true", "effect": "NoSchedule"}}, "volumes": []any{vol}}
	// 本地开发（namespace=default，即上面注释里"host 的 /dev/fuse 已挂载"所指的
	// 环境）实际上并不会自动获得 /dev/fuse——OrbStack/k3s pod 内没有该设备节点，
	// 直接 hostPath 挂入后设备 cgroup 仍会拒绝 open（无 device-plugin 注入的
	// cgroup 放行）。本地 dev 干脆 privileged；生产（其它 namespace）维持
	// 原有的 SYS_ADMIN 路径。
	if ns := os.Getenv("CGPOOL_AGENT_NAMESPACE"); ns == "" || ns == "default" {
		security = map[string]any{"privileged": true}
		container["securityContext"] = security
		container["volumeMounts"] = append(container["volumeMounts"].([]map[string]string),
			map[string]string{"name": "fuse-device", "mountPath": "/dev/fuse"})
		spec["volumes"] = append(spec["volumes"].([]any), map[string]any{"name": "fuse-device", "hostPath": map[string]any{"path": "/dev/fuse", "type": "CharDevice"}})
	}
	b, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta, "spec": spec})
	return b
}

var ErrOrchestratorClosed = errors.New("computer orchestrator closed")

// KubectlRunner is deliberately small so tests can inject a fake and
// production can wrap exec.Command("kubectl") or client-go later.
type KubectlRunner interface {
	Apply(ctx context.Context, manifest []byte) error
	// Delete removes a resource (kind: pod|pvc; name).
	Delete(ctx context.Context, kind, name string) error
}

type orchestrationCall struct {
	done chan struct{}
	err  error
}

// Orchestrator keeps ensurePod idempotent under concurrent wakes. A single
type Orchestrator struct {
	runner        KubectlRunner
	maxConcurrent int
	timeout       time.Duration
	sem           *Semaphore
	mu            sync.Mutex
	inFlight      map[string]*orchestrationCall
	closed        bool
	// BeforeApply mirrors Node's PVC-before-Pod sequence.
	BeforeApply func(context.Context, string) error
	Fuse        *FuseSampler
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

	// Existing healthy Pods return before admission, matching Node.
	if healthReader, ok := o.runner.(podHealthReader); ok {
		if raw, err := healthReader.GetPod(ctx, SafePodName(key)); err == nil {
			h := ParsePodHealth(raw)
			if h.Phase == "Running" || (h.Phase == "Pending" && stuckPodReason(h) == "") {
				call.err = nil
				o.mu.Lock()
				delete(o.inFlight, key)
				close(call.done)
				o.mu.Unlock()
				return nil
			}
			if h.Phase == "Pending" || h.Phase == "Succeeded" || h.Phase == "Failed" || h.Phase == "Unknown" {
				if err := o.runner.Delete(ctx, "pod", SafePodName(key)); err != nil && h.Phase == "Pending" && stuckPodReason(h) != "" {
					call.err = fmt.Errorf("pod reap failed: %w", err)
					o.mu.Lock()
					delete(o.inFlight, key)
					close(call.done)
					o.mu.Unlock()
					return call.err
				}
			}
		}
	}

	// FUSE admission gate: refuse new pods at the Node 90% threshold.
	if o.Fuse != nil {
		u := o.Fuse.Sample(ctx)
		if !o.Fuse.AdmissionAllowed(u) {
			call.err = fmt.Errorf("fuse admission refused (used=%d cap=%d ratio=%.0f%%)", u.Used, u.Cap, u.Ratio*100)
			o.mu.Lock()
			delete(o.inFlight, key)
			close(call.done)
			o.mu.Unlock()
			return call.err
		}
	}
	if o.BeforeApply != nil {
		if call.err = o.BeforeApply(ctx, key); call.err != nil {
			o.mu.Lock()
			delete(o.inFlight, key)
			close(call.done)
			o.mu.Unlock()
			return call.err
		}
	}
	call.err = o.apply(ctx, manifest)
	if call.err == nil && o.Fuse != nil {
		o.Fuse.BumpUsed()
	}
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

type PodHealth struct {
	Phase          string
	WaitingReasons []string
	Unschedulable  bool
}

type podHealthReader interface {
	GetPod(ctx context.Context, name string) ([]byte, error)
}

func ParsePodHealth(raw []byte) PodHealth {
	type condition struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	type waiting struct {
		Reason string `json:"reason"`
	}
	type state struct {
		Waiting waiting `json:"waiting"`
	}
	type container struct {
		State state `json:"state"`
	}
	var pod struct {
		Status struct {
			Phase                 string      `json:"phase"`
			Conditions            []condition `json:"conditions"`
			ContainerStatuses     []container `json:"containerStatuses"`
			InitContainerStatuses []container `json:"initContainerStatuses"`
		} `json:"status"`
	}
	if json.Unmarshal(raw, &pod) != nil {
		return PodHealth{}
	}
	h := PodHealth{Phase: pod.Status.Phase}
	for _, c := range append(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses...) {
		if c.State.Waiting.Reason != "" {
			h.WaitingReasons = append(h.WaitingReasons, c.State.Waiting.Reason)
		}
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == "PodScheduled" && c.Status == "False" && c.Reason == "Unschedulable" {
			h.Unschedulable = true
		}
	}
	return h
}

func stuckPodReason(h PodHealth) string {
	for _, reason := range h.WaitingReasons {
		switch reason {
		case "ImagePullBackOff", "ErrImagePull", "CrashLoopBackOff", "CreateContainerConfigError", "CreateContainerError", "InvalidImageName", "RunContainerError":
			return reason
		}
	}
	if h.Unschedulable {
		return "Unschedulable"
	}
	return ""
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
	PendingMin      int
	RatioMin        float64
	SustainedMs     int64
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
	"Unschedulable":              true,
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"CreateContainerConfigError": true,
	"CrashLoopBackOff":           true,
	"CreateContainerError":       true,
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

// --- FUSE cluster utilization (orchestrator.ts parity) ------------------

// ClusterFuseUtilization is the cluster's cgpool-agent fuse usage.
type ClusterFuseUtilization struct {
	Used   int
	Cap    int
	Ratio  float64
	Cached bool
}

// FuseCacheTTL mirrors FUSE_CACHE_TTL_MS (10s).
const FuseCacheTTL = 10 * time.Second

// ParseClusterFuse extracts used/cap from `kubectl get nodes -o json`
// + `kubectl get pods -l app=cgpool-agent -o json` (pure parser;
// malformed input → 0).
func ParseClusterFuse(nodesJSON, podsJSON string) (used, cap int) {
	var nodes struct {
		Items []struct {
			Status struct {
				Capacity map[string]string `json:"capacity"`
			} `json:"status"`
		} `json:"items"`
	}
	if jsonUnmarshal([]byte(nodesJSON), &nodes) == nil {
		for _, n := range nodes.Items {
			if v := n.Status.Capacity["devic.es/fuse"]; v != "" {
				if slots := atoiSafe(v); slots > 0 {
					cap += slots
				}
			}
		}
	}
	var pods struct {
		Items []struct {
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if jsonUnmarshal([]byte(podsJSON), &pods) == nil {
		for _, p := range pods.Items {
			// Pending pods represent demand the scheduler is trying to
			// fulfill — count them; Succeeded/Failed released their slot.
			if p.Status.Phase == "Running" || p.Status.Phase == "Pending" {
				used++
			}
		}
	}
	return used, cap
}

// FuseSampler holds the TTL cache + optional kubectl hooks for tests.
type FuseSampler struct {
	mu   sync.Mutex
	ts   time.Time
	used int
	cap  int
	// Fetch returns nodes/pods JSON (or error → fail open).
	Fetch func(ctx context.Context) (nodes, pods string, err error)
	// AppCap is AGENT_POD_ADMISSION_MAX (0 = cluster cap only).
	AppCap int
}

// Sample returns the current utilization; refresh on cache miss, bump
// on spawn (BumpUsed). Fails open (cap=1, ratio=0) on fetch errors so
// wakes never block on cluster-state read failures.
func (s *FuseSampler) Sample(ctx context.Context) ClusterFuseUtilization {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fetch == nil {
		return ClusterFuseUtilization{Cached: true, Cap: 1, Ratio: 0, Used: s.used}
	}
	now := time.Now()
	if !s.ts.IsZero() && now.Sub(s.ts) < FuseCacheTTL {
		ratio := 0.0
		if s.cap > 0 {
			ratio = float64(s.used) / float64(s.cap)
		}
		return ClusterFuseUtilization{Used: s.used, Cap: s.cap, Ratio: ratio, Cached: true}
	}
	nodes, pods, err := s.Fetch(ctx)
	if err != nil {
		// Fail open.
		return ClusterFuseUtilization{Used: 0, Cap: 1, Ratio: 0, Cached: false}
	}
	used, cap := ParseClusterFuse(nodes, pods)
	if s.AppCap > 0 && cap > s.AppCap {
		cap = s.AppCap
	}
	s.ts = now
	s.used, s.cap = used, cap
	ratio := 0.0
	if cap > 0 {
		ratio = float64(used) / float64(cap)
	}
	return ClusterFuseUtilization{Used: used, Cap: cap, Ratio: ratio, Cached: false}
}

// BumpUsed increments the cached used after a successful spawn so
// back-to-back ensurePod calls within the TTL see the increment
// without waiting for the next refresh.
func (s *FuseSampler) BumpUsed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used++
}

// AdmissionAllowed applies the 0.90 threshold with the in-flight bump.
func (s *FuseSampler) AdmissionAllowed(u ClusterFuseUtilization) bool {
	if u.Cap <= 0 {
		return true // fail open on no data
	}
	return float64(u.Used)/float64(u.Cap) < 0.90
}

// --- Pod / PVC GC (orchestrator.ts + index.ts parity) -------------------

// PodGCOptions mirrors the agent-pod GC cadence: reap pods in terminal
// phases older than the threshold.
type PodGCOptions struct {
	// OlderThan is the terminal-age cutoff (default 5 min).
	OlderThan time.Duration
	// MaxAge is the hard cap for any agent pod (default 24h).
	MaxAge time.Duration
	// Now is injectable for tests.
	Now func() time.Time
}

// DefaultPodGCOptions returns the production values.
func DefaultPodGCOptions() PodGCOptions {
	return PodGCOptions{OlderThan: 5 * time.Minute, MaxAge: 24 * time.Hour, Now: time.Now}
}

// PodGCResult is one GC pass summary.
type PodGCResult struct {
	Deleted int
	Scanned int
}

// RunPodGC sweeps terminal-phase agent pods (Succeeded/Failed/Unknown)
// past the age cutoff + any pod past MaxAge, deleting each via the
// runner. Mirrors startAgentPodGc's per-replica advisory behavior.
func RunPodGC(ctx context.Context, runner KubectlRunner, pods []PodInfo, opts PodGCOptions) PodGCResult {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.OlderThan <= 0 {
		opts.OlderThan = 5 * time.Minute
	}
	if opts.MaxAge <= 0 {
		opts.MaxAge = 24 * time.Hour
	}
	res := PodGCResult{Scanned: len(pods)}
	now := opts.Now()
	for _, p := range pods {
		terminal := p.Phase == "Succeeded" || p.Phase == "Failed" || p.Phase == "Unknown"
		age := now.Sub(p.CreatedAt)
		if (terminal && age > opts.OlderThan) || age > opts.MaxAge {
			if err := runner.Delete(ctx, "pod", p.Name); err == nil {
				res.Deleted++
			}
		}
	}
	return res
}

// PodInfo is one agent pod snapshot (from the GC listing query).
type PodInfo struct {
	Name      string
	Phase     string
	CreatedAt time.Time
}

// RunPVCGC sweeps Chrome-profile PVCs idle past the threshold (default
// 30 days; index.ts CHROME_PVC_GC_IDLE_DAYS).
func RunPVCGC(ctx context.Context, runner KubectlRunner, pvcs []PVCInfo, idleThreshold time.Duration, now time.Time) int {
	if idleThreshold <= 0 {
		idleThreshold = 30 * 24 * time.Hour
	}
	deleted := 0
	for _, p := range pvcs {
		if now.Sub(p.LastUsedAt) > idleThreshold {
			if err := runner.Delete(ctx, "pvc", p.Name); err == nil {
				deleted++
			}
		}
	}
	return deleted
}

// PVCInfo is one Chrome profile PVC snapshot.
type PVCInfo struct {
	Name       string
	AgentID    string
	CreatedAt  time.Time
	LastUsedAt time.Time
}

func jsonUnmarshal(b []byte, v any) error {
	return json.Unmarshal(b, v)
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// --- real kubectl runner (exec.Command("kubectl", ...)) --------------
//
// ExecKubectlRunner is the production implementation of KubectlRunner:
// it shells out to the `kubectl` binary on the host. The cluster
// context / namespace / kubeconfig live in KubectlRunnerOptions so
// callers don't have to thread kubectl flags through every Apply call.
//
// Production wiring lives in cmd/server (when the real BYOA plane is
// enabled); tests inject a fake runner instead.

// KubectlRunnerOptions configures ExecKubectlRunner.
type KubectlRunnerOptions struct {
	// Binary defaults to "kubectl". Tests may point at a mock binary.
	Binary string
	// Namespace is passed as `-n <ns>` on every call.
	Namespace string
	// KubeConfig optionally points at a specific kubeconfig file.
	KubeConfig string
	// Context optionally selects a cluster context.
	Context string
	// Timeout caps each underlying kubectl invocation (default 30s).
	Timeout time.Duration
}

// ExecKubectlRunner shells out to a real (or fake) kubectl binary.
type ExecKubectlRunner struct {
	opts KubectlRunnerOptions
}

// NewExecKubectlRunner builds the default runner with `kubectl` on PATH.
func NewExecKubectlRunner(opts KubectlRunnerOptions) *ExecKubectlRunner {
	if opts.Binary == "" {
		opts.Binary = "kubectl"
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	return &ExecKubectlRunner{opts: opts}
}

// baseArgs returns the kubectl flags that should precede every call
// (kubeconfig / context / namespace).
func (r *ExecKubectlRunner) baseArgs() []string {
	out := make([]string, 0, 6)
	if r.opts.KubeConfig != "" {
		out = append(out, "--kubeconfig", r.opts.KubeConfig)
	}
	if r.opts.Context != "" {
		out = append(out, "--context", r.opts.Context)
	}
	if r.opts.Namespace != "" {
		out = append(out, "-n", r.opts.Namespace)
	}
	return out
}

func (r *ExecKubectlRunner) GetPod(ctx context.Context, name string) ([]byte, error) {
	args := append([]string{"get", "pod", name, "-o", "json"}, r.baseArgs()...)
	cmd := exec.CommandContext(ctx, r.opts.Binary, args...)
	return cmd.Output()
}

// Apply pipes the manifest on stdin (`kubectl apply -f -`).
func (r *ExecKubectlRunner) Apply(ctx context.Context, manifest []byte) error {
	args := append([]string{"apply", "-f", "-"}, r.baseArgs()...)
	cmd := exec.CommandContext(ctx, r.opts.Binary, args...)
	cmd.Stdin = bytes.NewReader(manifest)
	return r.run(ctx, cmd, manifest)
}

// Delete removes a resource by name (`kubectl delete <kind> <name>`).
func (r *ExecKubectlRunner) Delete(ctx context.Context, kind, name string) error {
	args := append([]string{"delete", kind, name}, r.baseArgs()...)
	cmd := exec.CommandContext(ctx, r.opts.Binary, args...)
	return r.run(ctx, cmd, nil)
}

func (r *ExecKubectlRunner) ListNodes(ctx context.Context) ([]byte, error) {
	args := append([]string{"get", "nodes", "-o", "json"}, r.baseArgs()...)
	cmd := exec.CommandContext(ctx, r.opts.Binary, args...)
	return cmd.Output()
}

// ListPods returns the cluster's cgpool-agent pods in JSON form
// (`kubectl get pods -o json`). Used by the GC sweep.

// ListPods returns the cluster's cgpool-agent pods in JSON form
// (`kubectl get pods -l app=cgpool-agent -o json`). Used by the GC sweep.
func (r *ExecKubectlRunner) ListPods(ctx context.Context) ([]byte, error) {
	args := append([]string{"get", "pods", "-l", "app=cgpool-agent", "-o", "json"}, r.baseArgs()...)
	cmd := exec.CommandContext(ctx, r.opts.Binary, args...)
	return cmd.Output()
}

func (r *ExecKubectlRunner) ListPVCs(ctx context.Context) ([]byte, error) {
	args := append([]string{"get", "pvc", "-l", "app=cgpool-agent", "-o", "json"}, r.baseArgs()...)
	cmd := exec.CommandContext(ctx, r.opts.Binary, args...)
	return cmd.Output()
}

// run builds the kubectl invocation, attaches the timeout context, and
// runs the command. The caller has already set cmd.Stdin (only Apply
// does, via bytes.NewReader(manifest)); everything else is just args.
func (r *ExecKubectlRunner) run(ctx context.Context, cmd *exec.Cmd, manifest []byte) error {
	tctx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
	defer cancel()
	// Rebuild the command against the timeout-scoped context. Preserve
	// the manifest bytes from the original cmd's stdin reader.
	newCmd := exec.CommandContext(tctx, cmd.Path, cmd.Args[1:]...)
	if len(manifest) > 0 {
		newCmd.Stdin = bytes.NewReader(manifest)
	}
	var stderr bytes.Buffer
	newCmd.Stderr = &stderr
	if err := newCmd.Run(); err != nil {
		if stderr.Len() > 0 {
			return fmt.Errorf("kubectl %v: %w: %s", newCmd.Args[1:], err, stderr.String())
		}
		return fmt.Errorf("kubectl %v: %w", newCmd.Args[1:], err)
	}
	return nil
}
