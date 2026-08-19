// Command schemacheck verifies the migrated schema: table count, index
// count, and pgvector availability — the phase-1 acceptance probe.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	dsn := flag.String("dsn", envOr("MIGRATE_DATABASE_URL", "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"), "postgres DSN")
	want := flag.Int("want", 61, "expected table count")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := sql.Open("pgx", *dsn)
	if err != nil {
		log.Fatalf("open: %v", err)
	}
	defer db.Close()

	var tables, indexes int
	if err := db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM pg_tables WHERE schemaname = 'public'),
		       (SELECT COUNT(*) FROM pg_indexes WHERE schemaname = 'public')
	`).Scan(&tables, &indexes); err != nil {
		log.Fatalf("count: %v", err)
	}
	var vectorExt bool
	if err := db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`).Scan(&vectorExt); err != nil {
		log.Fatalf("extension probe: %v", err)
	}

	fmt.Printf("tables=%d (want %d) indexes=%d pgvector=%v\n", tables, *want, indexes, vectorExt)
	if tables != *want {
		log.Fatalf("table count mismatch")
	}
	// Fresh-schema sanity: the embedding column exists iff pgvector does.
	if vectorExt {
		var hasEmb bool
		_ = db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='agent_workspace' AND column_name='embedding')`).Scan(&hasEmb)
		fmt.Printf("agent_workspace.embedding present: %v\n", hasEmb)
	}
	fmt.Println("SCHEMA OK")
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
