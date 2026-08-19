// Command probe verifies connectivity to the project PostgreSQL and Redis
// instances and prepares an isolated PoC database. Non-destructive: it only
// creates `cumora_poc` if absent and never touches other databases/keys.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	pgDSN     = "postgres://root:root@192.168.10.241:5432/postgres?sslmode=disable"
	redisAddr = "192.168.10.241:6379"
	redisPass = "redis6379"
	pocDB     = "cumora_poc"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// --- PostgreSQL ---
	conn, err := pgx.Connect(ctx, pgDSN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "PG connect failed: %v\n", err)
		os.Exit(1)
	}
	var version string
	if err := conn.QueryRow(ctx, "SELECT version()").Scan(&version); err != nil {
		fmt.Fprintf(os.Stderr, "PG version query failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("PG connected:", version[:min(60, len(version))])

	var exists bool
	if err := conn.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, pocDB).Scan(&exists); err != nil {
		fmt.Fprintf(os.Stderr, "PG db-exists query failed: %v\n", err)
		os.Exit(1)
	}
	if !exists {
		// CREATE DATABASE cannot run inside a transaction block in pgx default
		// mode; pgx v5 runs simple queries outside explicit tx, so this is fine.
		if _, err := conn.Exec(ctx, `CREATE DATABASE `+pocDB); err != nil {
			fmt.Fprintf(os.Stderr, "CREATE DATABASE failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Created database:", pocDB)
	} else {
		fmt.Println("Database already exists:", pocDB)
	}
	conn.Close(ctx)

	// --- Redis ---
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: redisPass})
	pong, err := rdb.Ping(ctx).Result()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Redis connect failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Redis PING:", pong)

	// Non-destructive probe on a PoC-prefixed key with short TTL.
	probeKey := "cumora:poc:probe"
	if err := rdb.Set(ctx, probeKey, "ok", 60*time.Second).Err(); err != nil {
		fmt.Fprintf(os.Stderr, "Redis SET failed: %v\n", err)
		os.Exit(1)
	}
	v, err := rdb.Get(ctx, probeKey).Result()
	if err != nil || v != "ok" {
		fmt.Fprintf(os.Stderr, "Redis GET mismatch: v=%q err=%v\n", v, err)
		os.Exit(1)
	}
	fmt.Println("Redis SET/GET roundtrip: ok")

	// Report pub/sub capability (used by the scheduler/doc fanout).
	sub := rdb.Subscribe(ctx, "cumora:poc:probe")
	_, err = sub.Receive(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Redis SUBSCRIBE failed: %v\n", err)
		os.Exit(1)
	}
	_ = sub.Close()
	fmt.Println("Redis pub/sub: ok")
	fmt.Println("PROBE OK")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
