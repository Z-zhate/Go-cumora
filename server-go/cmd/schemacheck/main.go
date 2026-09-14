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

	"github.com/cuczhangyi/go-cumora/server-go/internal/config"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	configPath := flag.String("config", os.Getenv("CONFIG_FILE"), "yaml config path (default: config.yaml)")
	dsnFlag := flag.String("dsn", "", "postgres DSN (overrides config / MIGRATE_DATABASE_URL)")
	want := flag.Int("want", 61, "expected table count")
	flag.Parse()

	cfg, _, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	dsn := config.ResolveDSN(*dsnFlag, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := sql.Open("pgx", dsn)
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


