package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("MIGRATE_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://root:root@192.168.10.241:5432/cumora_poc?sslmode=disable"
	}
	if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
		t.Fatalf("refusing non-postgres URL shape: %q", dsn)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func seedAuthFixture(t *testing.T, pool *pgxpool.Pool, ctx context.Context) (userID, companyID, token string) {
	t.Helper()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID = "c-" + ns
	userID = "user-" + ns
	var b [8]byte
	_, _ = rand.Read(b[:])
	token = "tok-" + hex.EncodeToString(b[:])
	if _, err := pool.Exec(ctx, `
		INSERT INTO companies (id,name,slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		companyID, "Poc", companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`,
		userID, userID+"@poc.test", "Poc User"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'owner') ON CONFLICT DO NOTHING`,
		companyID, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`,
		HashToken(token), userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	return userID, companyID, token
}

func TestResolveSession(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	userID, _, token := seedAuthFixture(t, pool, ctx)

	s := &Store{Pool: pool}
	got, err := s.ResolveSession(ctx, token)
	if err != nil || got != userID {
		t.Fatalf("resolve: %q %v", got, err)
	}
	// Wrong token → unauthorized.
	if _, err := s.ResolveSession(ctx, "wrong-token"); err != ErrUnauthorized {
		t.Fatalf("wrong token: %v", err)
	}
	// HashToken determinism + shape.
	if len(HashToken("x")) != 43 { // sha256 → 32 bytes → base64url 43 chars
		t.Fatalf("hash shape: %d", len(HashToken("x")))
	}
}

func TestCompanyAndRole(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	userID, companyID, _ := seedAuthFixture(t, pool, ctx)
	s := &Store{Pool: pool}

	// Member resolves.
	got, err := s.ResolveCompany(ctx, userID, companyID)
	if err != nil || got != companyID {
		t.Fatalf("company: %q %v", got, err)
	}
	// Non-member rejected.
	if _, err := s.ResolveCompany(ctx, "ghost-user", companyID); err == nil {
		t.Fatal("non-member must be rejected")
	}
	// Owner role passes the privileged gate.
	role, err := s.MemberRole(ctx, companyID, userID)
	if err != nil || role != "owner" {
		t.Fatalf("role: %q %v", role, err)
	}
	if err := RequirePrivileged(role); err != nil {
		t.Fatalf("owner gate: %v", err)
	}
	// Member role fails it.
	if err := RequirePrivileged("member"); err == nil {
		t.Fatal("member must fail the privileged gate")
	}
}

func shortHex() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
