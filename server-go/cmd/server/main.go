// cmd/server — the Go server entry point (index.ts parity for the
// cutover path). Boots the REST/WS surface, wires the runtime
// /runtime sub-server, starts the background workers with graceful
// shutdown, and resets stale human presence (ws.ts
// resetHumanPresenceOnBoot parity).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/api"
	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
	"github.com/cuczhangyi/go-cumora/server-go/internal/config"
	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/cuczhangyi/go-cumora/server-go/internal/objectstore"
	"github.com/cuczhangyi/go-cumora/server-go/internal/presence"
	iruntime "github.com/cuczhangyi/go-cumora/server-go/internal/runtime"
	"github.com/cuczhangyi/go-cumora/server-go/internal/workers"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// staleRunWatchdog is how long a 'running'/'thinking' agent_runs row may go
// without a heartbeat before the watchdog reaps it. A crash that lands while
// no server restart happens to notice (see ReconcileInFlightRuns) is caught
// here, so this is the upper bound on how long a zombie row can survive.
const staleRunWatchdog = 18 * time.Minute

func main() {
	var configPath, addr, dsn, redisURL, runtimeSecret string
	flag.StringVar(&configPath, "config", os.Getenv("CONFIG_FILE"), "yaml config path (default: config.yaml in cwd / server-go/)")
	flag.StringVar(&addr, "addr", "", "listen address (overrides config / ADDR)")
	flag.StringVar(&dsn, "dsn", "", "postgres DSN (overrides config / MIGRATE_DATABASE_URL)")
	flag.StringVar(&redisURL, "redis", "", "redis URL (overrides config / REDIS_URL)")
	flag.StringVar(&runtimeSecret, "runtime-secret", os.Getenv("RUNTIME_JWT_SECRET"), "agent runtime JWT secret")
	flag.Parse()

	cfg, cfgUsed, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	addr = config.ResolveListen(addr, cfg)
	dsn = config.ResolveDSN(dsn, cfg)
	redisURL = config.ResolveRedisURL(redisURL, cfg)
	if runtimeSecret == "" {
		runtimeSecret = "dev-agent-runtime-secret-do-not-use-in-prod"
	}
	if cfgUsed != "" {
		log.Printf("[boot] config file %s", cfgUsed)
	} else {
		log.Printf("[boot] no config.yaml found, using built-in defaults")
	}
	log.Printf("[boot] postgres %s", config.RedactURL(dsn))
	log.Printf("[boot] redis %s", config.RedactURL(redisURL))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatalf("pg pool: %v", err)
	}
	defer pool.Close()
	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		log.Fatalf("redis url: %v", err)
	}
	rdb := infra.New(ropts)
	defer rdb.Close()

	// Process alerting (alerting.ts parity): shared-window deduper on the
	// bus Redis + webhook sink from env; then wire the model-policy
	// violation hook (model-policy.ts:59 parity).
	agent.WireAlerts(rdb)
	agent.SetViolationsAlerter()

	// In-flight reconciliation: this process is the only one that can start
	// a run, so every 'running'/'thinking' row here belongs to the previous
	// process, whose pods died with it (an interrupted turn never reaches
	// /runtime/runs/:id/finish, and a replacement pod never adopts its
	// predecessor's run). Close them NOW instead of waiting out the
	// watchdog, which otherwise leaves phantom "still working" rows.
	if n, err := workers.ReconcileInFlightRuns(ctx, pool, "", workers.DefaultReconcileGrace); err != nil {
		log.Printf("[runs] boot reconcile: %v", err)
	} else if n > 0 {
		log.Printf("[runs] reconciled %d in-flight runs left by the previous process", n)
	}

	// Workers (context-driven, graceful shutdown).
	go workers.StartLlmRollupRefresher(ctx, pool, 5*time.Minute)
	go workers.StartEmailRetry(ctx, pool, agent.EmailSenderFromEnv(), 60*time.Second)
	go workers.StartPollExpiry(ctx, pool, 2*time.Minute)
	go workers.StartDbGC(ctx, pool, 10*time.Minute)
	go workers.StartEmailGC(ctx, pool, 30*time.Minute)
	go workers.StartTrialSweep(ctx, pool, time.Hour)
	go workers.StartStaleAgentRunSweep(ctx, pool, 5*time.Minute, staleRunWatchdog)
	// Calendar dispatcher (calendar.ts startCalendarScheduler): scans
	// active events every minute, fires agent_task prompts into the
	// target conversation, and stamps the dispatch history.
	go workers.StartCalendarDispatcher(ctx, pool, rdb, time.Minute)
	if os.Getenv("ENABLE_AGENT_POD_GC") != "false" {
		kubectl := computer.NewExecKubectlRunner(computer.KubectlRunnerOptions{})
		go computer.StartPodGCLoop(ctx, kubectl, time.Minute)
	}
	if os.Getenv("ENABLE_CLUSTER_MONITOR") != "false" {
		kubectlContext := os.Getenv("CGPOOL_KUBECTL_CONTEXT")
		if kubectlContext == "" && os.Getenv("NODE_ENV") != "production" {
			kubectlContext = "orbstack"
		}
		kubectl := computer.NewExecKubectlRunner(computer.KubectlRunnerOptions{Context: kubectlContext, Namespace: envOr("CGPOOL_AGENT_NAMESPACE", "default")})
		go computer.StartClusterFuseMonitor(ctx, kubectl, envDurationMS("CLUSTER_MONITOR_INTERVAL_MS", time.Minute), func(reason string) { log.Printf("[fuse-monitor] sustained pressure: %s", reason) })
	}
	if os.Getenv("ENABLE_CHROME_PVC_GC") != "false" {
		kubectlContext := os.Getenv("CGPOOL_KUBECTL_CONTEXT")
		if kubectlContext == "" && os.Getenv("NODE_ENV") != "production" {
			kubectlContext = "orbstack"
		}
		kubectl := computer.NewExecKubectlRunner(computer.KubectlRunnerOptions{Context: kubectlContext, Namespace: envOr("CGPOOL_AGENT_NAMESPACE", "default")})
		interval, idle := time.Hour, 30*24*time.Hour
		if raw := os.Getenv("CHROME_PVC_GC_INTERVAL_MS"); raw != "" {
			if n, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && n > 0 {
				interval = time.Duration(n) * time.Millisecond
			}
		}
		if raw := os.Getenv("CHROME_PVC_GC_IDLE_DAYS"); raw != "" {
			if n, parseErr := strconv.Atoi(raw); parseErr == nil && n > 0 {
				idle = time.Duration(n) * 24 * time.Hour
			}
		}
		go computer.StartChromePVCGCLoop(ctx, pool, kubectl, interval, idle)
	}

	// Managed agent pods mirror Node: an unsubscribed wake persists in Redis,
	// ensures the per-agent PVC and Pod, then republishes the wake.
	sink := &agent.WakeBusSink{Redis: rdb, SteerEnabled: envOr("STEER_ENABLED", "true") == "true"}
	sink.HostResolver = func(ctx context.Context, agentID string) (agent.AgentHostInfo, error) {
		var info agent.AgentHostInfo
		err := pool.QueryRow(ctx, `
			SELECT COALESCE(c.kind, ''), p.company_id,
			       COALESCE(owner_user.tier, owner_member.tier, 'free')
			  FROM participants p
			  LEFT JOIN computers c ON c.id=p.computer_id
			  JOIN companies co ON co.id=p.company_id
			  LEFT JOIN users owner_user ON owner_user.id=co.owner_user_id
			  LEFT JOIN LATERAL (
				SELECT u.tier FROM company_members cm JOIN users u ON u.id=cm.user_id
				 WHERE cm.company_id=co.id AND cm.role='owner'
				 ORDER BY cm.joined_at ASC LIMIT 1
			  ) owner_member ON TRUE
			 WHERE p.id=$1 AND p.kind='agent' LIMIT 1`, agentID).
			Scan(&info.Kind, &info.CompanyID, &info.Tier)
		return info, err
	}
	if os.Getenv("ENABLE_AGENT_PODS") != "false" {
		kubectlContext := os.Getenv("CGPOOL_KUBECTL_CONTEXT")
		if kubectlContext == "" && os.Getenv("NODE_ENV") != "production" {
			kubectlContext = "orbstack"
		}
		kubectl := computer.NewExecKubectlRunner(computer.KubectlRunnerOptions{Context: kubectlContext, Namespace: envOr("CGPOOL_AGENT_NAMESPACE", "default")})
		podOrch := computer.NewOrchestrator(kubectl, 8, 30*time.Second)
		podOrch.BeforeApply = func(ctx context.Context, agentID string) error {
			if os.Getenv("CGPOOL_CHROME_PROFILE_PVC") == "false" {
				return nil
			}
			if err := kubectl.Apply(ctx, computer.ChromeProfilePVCManifest(agentID, envOr("CGPOOL_CHROME_PVC_SIZE", "500Mi"), os.Getenv("CGPOOL_CHROME_PVC_STORAGECLASS"))); err != nil {
				log.Printf("[orchestrator] chrome PVC apply failed for %s: %v", agentID, err)
			}
			return nil
		}
		sink.Ensurer = podOrch
		sink.CompanyResolver = func(ctx context.Context, agentID string) (string, error) {
			var companyID string
			err := pool.QueryRow(ctx, `SELECT company_id FROM participants WHERE id=$1 AND kind='agent'`, agentID).Scan(&companyID)
			return companyID, err
		}
		template := os.Getenv("AGENT_POD_MANIFEST")
		sink.EnsurePodManifest = func(agentID, companyID string) []byte {
			if template != "" {
				return []byte(strings.NewReplacer("${AGENT_ID}", agentID, "${COMPANY_ID}", companyID).Replace(template))
			}
			token, err := iruntime.SignAgentToken(runtimeSecret, agentID, companyID, 24*time.Hour)
			if err != nil {
				return nil
			}
			openaiKey, openaiBase := os.Getenv("OPENAI_API_KEY"), os.Getenv("OPENAI_BASE_URL")
			if agent.Sub2apiConfigured() {
				var userKey *string
				if err := pool.QueryRow(context.Background(), `SELECT u.sub2api_api_key FROM companies c JOIN users u ON u.id=c.owner_user_id WHERE c.id=$1`, companyID).Scan(&userKey); err == nil && userKey != nil && *userKey != "" {
					openaiKey, openaiBase = *userKey, agent.Sub2apiOpenAIBaseURL()
				}
			}
			anthropicBase := os.Getenv("ANTHROPIC_BASE_URL")
			anthropicToken := os.Getenv("ANTHROPIC_AUTH_TOKEN")
			if anthropicToken == "" {
				anthropicToken = os.Getenv("ANTHROPIC_API_KEY")
			}
			opts := computer.PodManifestOptions{
				AgentID: agentID, RuntimeToken: token,
				RuntimeSecret: runtimeSecret,
				Image:         envOr("CGPOOL_AGENT_COMPUTER_IMAGE", "quay.io/yetoneful/cgpool-agent-computer:dev"),
				RuntimeURL:    envOr("CGPOOL_AGENT_RUNTIME_SERVER_URL", "http://host.docker.internal:8787/runtime"),
				OpenAIKey:     openaiKey, OpenAIBaseURL: openaiBase,
				IdleMS:   envInt64("CGPOOL_AGENT_IDLE_MS_DEFAULT", 10*60*1000),
				NoWorkMS: envInt64("CGPOOL_AGENT_NO_WORK_MS_DEFAULT", 5*60*1000),
				UsePVC:   os.Getenv("CGPOOL_CHROME_PROFILE_PVC") != "false", PVCSize: envOr("CGPOOL_CHROME_PVC_SIZE", "500Mi"),
				AnthropicBaseURL: anthropicBase, AnthropicToken: anthropicToken,
				AnthropicModel: os.Getenv("ANTHROPIC_MODEL"), AnthropicSmallModel: os.Getenv("ANTHROPIC_SMALL_FAST_MODEL"),
			}
			// Per-user pod service config: the agent's company owner user's
			// user_pod_configs row decides the injected env + image. No row →
			if extra, img := podUserConfig(context.Background(), pool, companyID, anthropicBase, anthropicToken); extra != nil {
				opts.ExtraEnv = extra
				if img != "" {
					opts.Image = img
				}
				// Per-user lifetime overrides: env values already in ExtraEnv
				// (set via user_pod_configs.env) win over the orchestrator
				// defaults below; the k8s manifest emits them last so the
				// container's CGPOOL_AGENT_IDLE_MS reflects the override.
				if idle, noWork := podLifetime(extra); idle > 0 || noWork > 0 {
					if idle > 0 {
						opts.IdleMS = idle
					}
					if noWork > 0 {
						opts.NoWorkMS = noWork
					}
				}
			}
			var m, e string
			_ = pool.QueryRow(context.Background(), `SELECT COALESCE(model,''), COALESCE(engine,'') FROM participants WHERE id=$1`, agentID).Scan(&m, &e)
			if opts.ExtraEnv == nil {
				opts.ExtraEnv = map[string]string{}
			}
			// Externalized routing: pod-agent ONLY speaks OpenAI (Responses API), so
			// minimax-* agents route OPENAI_* to MiniMax's OpenAI-compatible endpoint.
			// claude CLI / ANTHROPIC_* / MINIMAX_* stay injected for the MCP + skills surface.
			//
			// Gateway-aware: when sub2api is configured, OPENAI_* keep the
			// per-user gateway values resolved above and ANTHROPIC_* keep the
			// global env (which points at the gateway with a per-user key) —
			// the minimax-direct hardcode below is the legacy fallback only.
			// MINIMAX_* stays injected either way: the in-pod minimax MCP
			// (entrypoint seeds it into /root/.claude.json +
			// /root/.codex/config.toml) talks to minimax directly, not via the
			// model gateway — injected for EVERY managed pod regardless of
			// engine/model.
			if m == "minimax-m2.5" || m == "MiniMax-M2.5" || e == "claude" {
				opts.ExtraEnv["CGPOOL_AGENT_SERVICE"] = "managed"
				if !agent.Sub2apiConfigured() {
					opts.OpenAIKey = anthropicToken
					opts.OpenAIBaseURL = "https://api.minimaxi.com/v1"
					opts.AnthropicBaseURL = anthropicBase
					opts.AnthropicToken = anthropicToken
				}
			} else {
				opts.ExtraEnv["CGPOOL_AGENT_SERVICE"] = "managed"
			}
			if v := os.Getenv("MINIMAX_API_HOST"); v != "" {
				opts.ExtraEnv["MINIMAX_API_HOST"] = v
			} else {
				opts.ExtraEnv["MINIMAX_API_HOST"] = "https://api.minimaxi.com"
			}
			if v := os.Getenv("MINIMAX_API_KEY"); v != "" {
				opts.ExtraEnv["MINIMAX_API_KEY"] = v
			} else {
				opts.ExtraEnv["MINIMAX_API_KEY"] = anthropicToken
			}
			// Hot-search APIs (v2.xxapi.cn) are probed by skill scripts inside
			// the pod, so the key has to ride the pod env. Unlike the mock URLs
			// (per-user, in user_pod_configs) this one is deployment-wide: the
			// server's own env is the single source of truth, and an existing
			// per-user override still wins.
			if v := os.Getenv("XXAPI_KEY"); v != "" {
				if _, set := opts.ExtraEnv["XXAPI_KEY"]; !set {
					opts.ExtraEnv["XXAPI_KEY"] = v
				}
			}
			// Engine wiring: participants.engine='claude' runs turns through the
			// persistent Claude Code session inside the pod (pod-agent.ts →
			// claude-engine.ts) instead of the OpenAI-Responses loop.
			// podUserConfig may have pre-set the env from user_pod_configs.service
			// — participants.engine wins.
			if e == "claude" {
				opts.ExtraEnv["CGPOOL_AGENT_ENGINE"] = "claude"
				// ANTHROPIC_AUTH_TOKEN (Bearer) rides via opts.AnthropicToken;
				// gateways that only read x-api-key need this one too.
				if anthropicToken != "" {
					opts.ExtraEnv["ANTHROPIC_API_KEY"] = anthropicToken
				} else {
					log.Printf("[agent-pod] agent %s: engine=claude but server env has no ANTHROPIC_AUTH_TOKEN/ANTHROPIC_API_KEY — claude turns will fail auth", agentID)
				}
			} else {
				delete(opts.ExtraEnv, "CGPOOL_AGENT_ENGINE")
			}
			return computer.AgentPodManifest(opts)
		}
		go func() {
			// CGPOOL_AGENT_EAGER_RECENT_MS (default 0): when non-zero, skip
			// agents whose last wake is older than this. Saves resource when
			// the user has many idle cloud agents — those will still spin up
			// the first time a message arrives.
			recent := envInt64("CGPOOL_AGENT_EAGER_RECENT_MS", 0)
			q := `
				SELECT p.id, p.company_id FROM participants p
				 JOIN companies c ON c.id = p.company_id
				 JOIN users u ON u.id = c.owner_user_id
				 LEFT JOIN LATERAL (
				   SELECT MAX(created_at) AS last_wake
				     FROM messages m
				    WHERE m.author_id = p.id
				 ) lw ON TRUE
				 WHERE p.kind = 'agent' AND p.computer_id LIKE 'cloud-%' AND p.departed_at IS NULL
				   AND COALESCE(u.tier, 'free') <> 'free'`
			args := []any{}
			if recent > 0 {
				q += ` AND (lw.last_wake IS NULL OR lw.last_wake > now() - ($1::bigint || ' milliseconds')::interval)`
				args = append(args, recent)
			}
			rows, err := pool.Query(ctx, q, args...)
			if err != nil {
				log.Printf("[eager-pods] query failed: %v", err)
				return
			}
			defer rows.Close()
			type ensureJob struct{ agentID, companyID string }
			jobs := make(chan ensureJob, 16)
			var wg sync.WaitGroup
			workerCount := 4
			var count int64
			var mu sync.Mutex
			for i := 0; i < workerCount; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for job := range jobs {
						manifest := sink.EnsurePodManifest(job.agentID, job.companyID)
						if len(manifest) == 0 {
							continue
						}
						if err := podOrch.EnsurePod(ctx, job.agentID, manifest); err != nil {
							log.Printf("[eager-pods] ensure %s: %v", job.agentID, err)
							continue
						}
						mu.Lock()
						count++
						mu.Unlock()
					}
				}()
			}
			for rows.Next() {
				var agentID, companyID string
				if err := rows.Scan(&agentID, &companyID); err != nil {
					continue
				}
				jobs <- ensureJob{agentID, companyID}
			}
			close(jobs)
			wg.Wait()
			if count > 0 {
				log.Printf("[eager-pods] ensured %d cloud agent pods (recent=%dms)", count, recent)
			}
		}()
		defer podOrch.Close()
	}
	if os.Getenv("ENABLE_IDLE") != "false" {
		if interval := envDurationMS("IDLE_INTERVAL_MS", 15*time.Minute); interval > 0 {
			go agent.StartIdleScheduler(ctx, pool, rdb, sink, interval)
		}
	}
	if os.Getenv("ENABLE_SCANNER") != "false" {
		go agent.StartScanner(ctx, pool, rdb, sink, envDurationMS("SCANNER_INTERVAL_MS", 90*time.Second))
	}
	store := &agent.Store{Pool: pool}
	// Object-storage seam for agent attachment materialization
	// (--attach/--attach-text/--attach-bytes): env-selected local disk
	// or R2, same config the api upload endpoints read.
	store.SetAttachmentUploader(objectstore.New())
	ledger := &agent.Ledger{Pool: pool}
	presStore := &presence.Store{Pool: pool, Redis: rdb}
	presTracker := presence.NewTracker(presStore)

	// Reset stale human presence from a previous run (ws.ts parity).
	if n, err := presStore.ResetOnBoot(ctx); err == nil && n > 0 {
		log.Printf("[boot] demoted %d stale human presence rows", n)
	}

	// Create the shared Responses model once. Runtime agenda triage and
	// convene use the same provider/model policy as the main turn path.
	var (
		agendaModel  agent.TurnModel
		conveneModel agent.ConveneModel
	)
	supportModelName := os.Getenv("OPENAI_MODEL_SUPPORT")
	if supportModelName == "" {
		supportModelName = "gpt-5.4-mini"
	}
	if model, modelErr := agent.NewEinoTurnModel(ctx, os.Getenv("OPENAI_API_KEY"), os.Getenv("OPENAI_BASE_URL"), supportModelName, 60*time.Second); modelErr == nil {
		agendaModel = model
		conveneModel = agent.TurnConveneAdapter{Model: model}
	}

	// Agent runtime /runtime sub-server (BYOA + pods).
	docRooms := document.NewManager(pool)
	rtsrv := &iruntime.Server{
		Secret:      runtimeSecret,
		Store:       &iruntime.StoreAdapter{Store: store, Redis: rdb},
		Ledger:      &iruntime.LedgerAdapter{Ledger: ledger},
		CLI:         &iruntime.StoreAdapter{Store: store, Redis: rdb, DocRooms: docRooms},
		Work:        &iruntime.StoreAdapter{Store: store, Redis: rdb},
		Triage:      &iruntime.StoreAdapter{Store: store},
		AgendaModel: agendaModel,
		Redis:       rdb,
	}
	runtimeMux := rtsrv.Handler()

	// Main REST + WS server. Every domain store is wired here; leaving one
	// nil makes the corresponding handler return 500 "not configured".
	compReg := &computer.Registry{Store: store, Redis: rdb}
	srv := &api.Server{
		Auth:             &api.Store{Pool: pool},
		Agent:            store,
		Convos:           &api.ConversationStore{Pool: pool},
		Messages:         &api.MessageStore{Pool: pool},
		Participants:     &api.ParticipantStore{Pool: pool},
		Documents:        &api.DocumentStore{Pool: pool},
		Boards:           &api.BoardStore{Pool: pool, Redis: rdb},
		Calendar:         &api.CalendarStore{Pool: pool, Redis: rdb},
		Reactions:        &api.ReactionStore{Pool: pool, Redis: rdb},
		Presence:         presStore,
		PresenceTracker:  presTracker,
		Computers:        compReg,
		DocRooms:         docRooms,
		Redis:            rdb,
		RuntimeJWTSecret: runtimeSecret,
		ConveneLedger:    ledger,
		PushSender:       api.NewPushSender(),
		WakeSink:         sink,
	}
	srv.ConveneModel = conveneModel
	go srv.StartShippingMaintenance(ctx, 5*time.Minute)
	// Message scheduler (Node index.ts scheduler boot parity): consumes
	// msg.new, claims once across replicas, and fans out agent wakes.
	sch := &agent.Scheduler{Redis: rdb, Store: store, Sink: sink, FanoutConcurrency: 8, Ready: make(chan struct{})}
	go sch.StartWakeRetryWorker(ctx, 5*time.Second)
	go func() {
		if err := sch.Run(ctx); err != nil {
			log.Printf("[scheduler] stopped: %v", err)
		}
	}()
	// Membership system-message publisher (agents/membership.ts parity):
	// join/leave audit rows fan out on the wake bus so the scheduler
	// wakes members at message-creation time.
	api.SetMembershipPublisher(func(ctx context.Context, companyID, convoID, messageID, authorID, body string, seq int64) {
		b, _ := json.Marshal(map[string]any{
			"type": "message.new", "companyId": companyID, "conversationId": convoID,
			"message": map[string]any{
				"id": messageID, "conversationId": convoID, "authorId": authorID,
				"kind": "system", "body": body, "sequence": seq,
			},
		})
		_ = rdb.Publish(ctx, "cgpool:msg.new", string(b))
	})
	mainMux := srv.Handler()

	// Route /runtime/* to the runtime server, everything else to REST/WS.
	mux := http.NewServeMux()
	mux.Handle("/runtime/", runtimeMux)
	mux.Handle("/", mainMux)

	httpServer := &http.Server{Addr: addr, Handler: mux}
	go func() {
		log.Printf("[boot] go server listening on %s", addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("[boot] shutting down…")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	log.Println("[boot] bye")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envDurationMS(key string, fallback time.Duration) time.Duration {
	if raw := os.Getenv(key); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return time.Duration(n) * time.Millisecond
		}
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	if raw := os.Getenv(key); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

// podUserConfig resolves the company owner user's user_pod_configs row
// into pod env overrides and an optional image override. Returns
// (nil, "") when no row exists so callers keep global defaults.
//
// service-specific defaults:
//   - claude → ANTHROPIC_* filled from global env when the config row
//     doesn't pin them; model/fast_model columns map to
//     ANTHROPIC_MODEL / ANTHROPIC_SMALL_FAST_MODEL
//   - openai|codex → model/fast_model columns map to OPENAI_MODEL /
//     OPENAI_MODEL_SUPPORT (the pod-agent's OpenAI path)
//
// env values from the config row always win over the column mapping.
func podUserConfig(ctx context.Context, pool *pgxpool.Pool, companyID, globalAnthropicBase, globalAnthropicToken string) (map[string]string, string) {
	var ownerID string
	if err := pool.QueryRow(ctx, `
		SELECT u.id FROM companies c JOIN users u ON u.id=c.owner_user_id WHERE c.id=$1`,
		companyID).Scan(&ownerID); err != nil || ownerID == "" {
		return nil, ""
	}
	var service string
	var model, fastModel, image *string
	var envRaw []byte
	if err := pool.QueryRow(ctx, `
		SELECT service, model, fast_model, image, env FROM user_pod_configs WHERE user_id=$1`,
		ownerID).Scan(&service, &model, &fastModel, &image, &envRaw); err != nil {
		return nil, ""
	}
	extra := map[string]string{}
	_ = json.Unmarshal(envRaw, &extra)
	if service == "claude" {
		// Route this user's pod agents through the in-pod Claude Code engine
		// (the managed-pod branch re-decides per agent from participants.engine).
		extra["CGPOOL_AGENT_ENGINE"] = "claude"
		if extra["ANTHROPIC_BASE_URL"] == "" {
			extra["ANTHROPIC_BASE_URL"] = globalAnthropicBase
		}
		if extra["ANTHROPIC_AUTH_TOKEN"] == "" {
			extra["ANTHROPIC_AUTH_TOKEN"] = globalAnthropicToken
		}
		if extra["ANTHROPIC_MODEL"] == "" && model != nil {
			extra["ANTHROPIC_MODEL"] = *model
		}
		if extra["ANTHROPIC_SMALL_FAST_MODEL"] == "" && fastModel != nil {
			extra["ANTHROPIC_SMALL_FAST_MODEL"] = *fastModel
		}
	} else {
		if extra["OPENAI_MODEL"] == "" && model != nil {
			extra["OPENAI_MODEL"] = *model
		}
		if extra["OPENAI_MODEL_SUPPORT"] == "" && fastModel != nil {
			extra["OPENAI_MODEL_SUPPORT"] = *fastModel
		}
	}
	extra["CGPOOL_AGENT_SERVICE"] = service
	img := ""
	if image != nil {
		img = *image
	}
	return extra, img
}

// podLifetime reads CGPOOL_AGENT_IDLE_MS / CGPOOL_AGENT_NO_WORK_MS from
// a pod env-override map (set via user_pod_configs.env). Returns nil
// when neither is present — callers fall back to the orchestrator defaults.
// Values are milliseconds (matching the env contract pod-agent.ts reads).
func podLifetime(extra map[string]string) (idleMS, noWorkMS int64) {
	if v, err := strconv.ParseInt(extra["CGPOOL_AGENT_IDLE_MS"], 10, 64); err == nil && v > 0 {
		idleMS = v
	}
	if v, err := strconv.ParseInt(extra["CGPOOL_AGENT_NO_WORK_MS"], 10, 64); err == nil && v > 0 {
		noWorkMS = v
	}
	return
}
