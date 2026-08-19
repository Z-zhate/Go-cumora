package presence

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func testEnv(t *testing.T) (*pgxpool.Pool, *infra.Redis, context.Context) {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://:redis6379@192.168.10.241:6379/0"
	}
	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	r := infra.New(ropts)
	t.Cleanup(func() { r.Close() })
	return pool, r, ctx
}

func seedHuman(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (humanID, companyID string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	humanID = "human-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		companyID, "Poc", companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'human','Human','H','#00f','resting') ON CONFLICT DO NOTHING`,
		humanID, companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return humanID, companyID
}

func TestPresenceLifecycle(t *testing.T) {
	pool, r, ctx := testEnv(t)
	humanID, _ := seedHuman(t, pool, ctx)
	store := &Store{Pool: pool, Redis: r}
	tracker := NewTracker(store)

	// 0→1 avail.
	if !tracker.Connect(humanID) {
		t.Fatal("first connect must be the 0→1 transition")
	}
	if err := store.SetStatus(ctx, humanID, "avail"); err != nil {
		t.Fatal(err)
	}
	var status string
	_ = pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1`, humanID).Scan(&status)
	if status != "avail" {
		t.Fatalf("status after connect: %s", status)
	}

	// Second tab: count 2, no transition.
	if tracker.Connect(humanID) {
		t.Fatal("second connect must not transition")
	}
	if tracker.Count(humanID) != 2 {
		t.Fatalf("count = %d, want 2", tracker.Count(humanID))
	}

	// One disconnect: still avail (count 1).
	if tracker.Disconnect(humanID) {
		t.Fatal("disconnect from 2 must not transition")
	}
	// Last disconnect: resting.
	if !tracker.Disconnect(humanID) {
		t.Fatal("last disconnect must be the 1→0 transition")
	}
	if err := store.SetStatus(ctx, humanID, "resting"); err != nil {
		t.Fatal(err)
	}
	_ = pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1`, humanID).Scan(&status)
	if status != "resting" {
		t.Fatalf("status after disconnect: %s", status)
	}
}

func TestResetOnBoot(t *testing.T) {
	pool, r, ctx := testEnv(t)
	humanID, _ := seedHuman(t, pool, ctx)
	store := &Store{Pool: pool, Redis: r}

	// Stale avail from a "previous run".
	if _, err := pool.Exec(ctx,
		`UPDATE participants SET status='avail' WHERE id=$1`, humanID); err != nil {
		t.Fatal(err)
	}
	n, err := store.ResetOnBoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Fatalf("demoted = %d, want >= 1", n)
	}
	var status string
	_ = pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1`, humanID).Scan(&status)
	if status != "resting" {
		t.Fatalf("post-reset status: %s", status)
	}
}
