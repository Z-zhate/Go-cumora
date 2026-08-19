// Command migrate applies the goose SQL migrations (server-go/migrations)
// to the configured PostgreSQL database. Mirrors migrate.ts's role as the
// schema initializer; goose owns versioning and cross-instance locking.
//
// Usage: go run ./cmd/migrate [-dsn <postgres URL>] [-dir <migrations>]
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

const defaultDSN = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	var (
		dsn   = flag.String("dsn", envOr("MIGRATE_DATABASE_URL", defaultDSN), "postgres DSN")
		dir   = flag.String("dir", "migrations", "goose migrations directory")
		fresh = flag.Bool("fresh", false, "drop all tables first (dev/CI reset; destructive)")
	)
	flag.Parse()

	db, err := sql.Open("pgx", *dsn)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if *fresh {
		// Drop every table in the schema, then let goose re-create. This
		// is the reset path for dev/CI (the PoC database is disposable);
		// production cutover never uses it.
		if _, err := db.Exec(`
			DROP SCHEMA public CASCADE;
			CREATE SCHEMA public;
		`); err != nil {
			log.Fatalf("fresh reset: %v", err)
		}
		fmt.Println("schema reset")
	}

	if err := goose.SetDialect("postgres"); err != nil {
		log.Fatalf("dialect: %v", err)
	}
	if err := goose.Up(db, *dir); err != nil {
		log.Fatalf("goose up: %v", err)
	}
	fmt.Println("migrations applied")
}
