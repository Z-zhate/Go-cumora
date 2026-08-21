// cmd/server — the Go server entry point (index.ts parity for the
// cutover path). Boots the REST/WS surface, wires the runtime
// /runtime sub-server, starts the background workers with graceful
// shutdown, and resets stale human presence (ws.ts
// resetHumanPresenceOnBoot parity).
package main

import (
	"encoding/json"
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/api"
	"github.com/cuczhangyi/go-cumora/server-go/internal/computer"
	"github.com/cuczhangyi/go-cumora/server-go/internal/document"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/cuczhangyi/go-cumora/server-go/internal/presence"
	iruntime "github.com/cuczhangyi/go-cumora/server-go/internal/runtime"
	"github.com/cuczhangyi/go-cumora/server-go/internal/workers"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func main() {
	var addr string
	var dsn, redisURL string
	var runtimeSecret string
	flag.StringVar(&addr, "addr", envOr("ADDR", ":8787"), "listen address")
	flag.StringVar(&dsn, "dsn", envOr("MIGRATE_DATABASE_URL", "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"), "postgres DSN")
	flag.StringVar(&redisURL, "redis", envOr("REDIS_URL", "redis://:redis6379@192.168.10.241:6379/0"), "redis URL")
	flag.StringVar(&runtimeSecret, "runtime-secret", os.Getenv("RUNTIME_JWT_SECRET"), "agent runtime JWT secret")
	flag.Parse()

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

	// Workers (context-driven, graceful shutdown).
	go workers.StartLlmRollupRefresher(ctx, pool, 5*time.Minute)
	go workers.StartEmailRetry(ctx, pool, &agent.MockEmailSender{}, 60*time.Second)
	go workers.StartPollExpiry(ctx, pool, 2*time.Minute)
	go workers.StartDbGC(ctx, pool, 10*time.Minute)
	go workers.StartEmailGC(ctx, pool, 30*time.Minute)
	go workers.StartTrialSweep(ctx, pool, time.Hour)
	go workers.StartStaleAgentRunSweep(ctx, pool, 5*time.Minute, 30*time.Minute)
	// Calendar dispatcher (calendar.ts startCalendarScheduler): scans
	// active events every minute, fires agent_task prompts into the
	// target conversation, and stamps the dispatch history.
	go workers.StartCalendarDispatcher(ctx, pool, rdb, time.Minute)

	// Agent schedulers (index.ts boot parity): wake bus sink + idle
	// heartbeat + background scanner. STEER_ENABLED gates the steer
	// branch of the sink (incident kill-switch, no redeploy needed).
	sink := &agent.WakeBusSink{Redis: rdb, SteerEnabled: envOr("STEER_ENABLED", "true") == "true"}
	go agent.StartIdleScheduler(ctx, pool, rdb, sink, time.Minute)
	go agent.StartScanner(ctx, pool, rdb, sink, 8*time.Minute)
	store := &agent.Store{Pool: pool}
	ledger := &agent.Ledger{Pool: pool}
	presStore := &presence.Store{Pool: pool, Redis: rdb}
	presTracker := presence.NewTracker(presStore)

	// Reset stale human presence from a previous run (ws.ts parity).
	if n, err := presStore.ResetOnBoot(ctx); err == nil && n > 0 {
		log.Printf("[boot] demoted %d stale human presence rows", n)
	}

	// Agent runtime /runtime sub-server (BYOA + pods).
	rtsrv := &iruntime.Server{
		Secret: runtimeSecret,
		Store:  &iruntime.StoreAdapter{Store: store, Redis: rdb},
		Ledger: &iruntime.LedgerAdapter{Ledger: ledger},
		CLI:    &iruntime.StoreAdapter{Store: store, Redis: rdb},
		Work:   &iruntime.StoreAdapter{Store: store, Redis: rdb},
		Triage: &iruntime.StoreAdapter{Store: store},
		Redis:  rdb,
	}
	runtimeMux := rtsrv.Handler()

	// Main REST + WS server.
	compReg := &computer.Registry{Store: store, Redis: rdb}
	srv := &api.Server{
		Auth:             &api.Store{Pool: pool},
		Agent:            store,
		Presence:         presStore,
		PresenceTracker:  presTracker,
		Computers:        compReg,
		DocRooms:         document.NewManager(pool),
		Redis:            rdb,
		RuntimeJWTSecret: runtimeSecret,
	}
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
		_ = rdb.Publish(ctx, "cumora:msg.new", string(b))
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
