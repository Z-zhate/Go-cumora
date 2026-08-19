// Command dbcheck reports the document-collaboration persistence state
// for the PoC database — used by the integration script to assert that
// updates landed in document_updates and snapshots trimmed correctly.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	var (
		dbURL = flag.String("db", "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable", "postgres DSN")
		docID = flag.String("doc", "", "document id (optional; if empty, report totals)")
	)
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, *dbURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer pool.Close()

	if *docID != "" {
		var updates int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM document_updates WHERE document_id = $1`, *docID).Scan(&updates); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var snap bool
		var snapAt int64
		err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM document_snapshots WHERE document_id = $1)`, *docID).Scan(&snap)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if snap {
			_ = pool.QueryRow(ctx,
				`SELECT snapshot_at_update_id FROM document_snapshots WHERE document_id = $1`, *docID).Scan(&snapAt)
		}
		fmt.Printf("doc=%s updates=%d snapshot=%v snapshot_at=%d\n", *docID, updates, snap, snapAt)
		return
	}

	var docs, updates, snaps int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM documents`).Scan(&docs); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM document_updates`).Scan(&updates); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM document_snapshots`).Scan(&snaps); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("totals: documents=%d document_updates=%d document_snapshots=%d\n", docs, updates, snaps)
}
