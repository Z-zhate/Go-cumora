// Onboard tests (real PG; skipped when unreachable).
package agent

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func onboardTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), testDSN())
	if err != nil {
		t.Skipf("no pg: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func testDSN() string {
	return "postgres://postgres:postgres@127.0.0.1:5432/cgpool?sslmode=disable"
}

// seedOnboardFixture inserts a company + owner user; returns ids.
func seedOnboardFixture(t *testing.T, pool *pgxpool.Pool, ns string) (companyID, userID string) {
	t.Helper()
	ctx := context.Background()
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, display_name, email_verified_at, last_login_at)
		VALUES ($1,$2,'Onboard Owner',NOW(),NOW())`,
		"u-"+ns, ns+"@t.example").Scan(); err != nil && err.Error() != "no rows in result set" {
		// INSERT ... RETURNING absent → use Exec below instead.
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name, email_verified_at, last_login_at)
		VALUES ($1,$2,'Onboard Owner',NOW(),NOW()) ON CONFLICT (id) DO NOTHING`,
		"u-"+ns, ns+"@t.example"); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	companyID = "co-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO companies (id, name, slug, owner_user_id) VALUES ($1,'ob','ob',$2)`,
		companyID, "u-"+ns); err != nil {
		t.Fatalf("seed company: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'owner')`,
		companyID, "u-"+ns); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, kind, name, role, initial, avatar_bg, status, company_id)
		VALUES ($1,'human','Onboard Owner',NULL,'O','#FF8870','avail',$2)
		ON CONFLICT (id, company_id) DO NOTHING`,
		"u-"+ns, companyID); err != nil {
		t.Fatalf("seed participant: %v", err)
	}
	return companyID, "u-" + ns
}

func cleanupOnboard(t *testing.T, pool *pgxpool.Pool, companyID string) {
	t.Helper()
	ctx := context.Background()
	_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE company_id=$1`, companyID)
	_, _ = pool.Exec(ctx, `DELETE FROM conversation_counters WHERE conversation_id IN (SELECT id FROM conversations WHERE company_id=$1)`, companyID)
	_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE company_id=$1`, companyID)
	_, _ = pool.Exec(ctx, `DELETE FROM participants WHERE company_id=$1`, companyID)
	_, _ = pool.Exec(ctx, `DELETE FROM computers WHERE company_id=$1`, companyID)
	_, _ = pool.Exec(ctx, `DELETE FROM company_members WHERE company_id=$1`, companyID)
	_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
}

// TestOnboardStarterAgentsSeedsAllPhases: one call seeds 4 agents, 4
// owner DMs, and the #all-hands group with owner+agents joined.
func TestOnboardStarterAgentsSeedsAllPhases(t *testing.T) {
	pool := onboardTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("ob%d", time.Now().UnixNano())
	companyID, _ := seedOnboardFixture(t, pool, ns)
	defer cleanupOnboard(t, pool, companyID)

	s := &Store{Pool: pool}
	if err := s.OnboardStarterAgents(ctx, nil, companyID, "", ""); err != nil {
		t.Fatalf("onboard: %v", err)
	}

	var n int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM participants WHERE company_id=$1 AND kind='agent'`, companyID).Scan(&n); err != nil || n != 4 {
		t.Fatalf("starter agents = %d (err %v), want 4", n, err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM conversations WHERE company_id=$1 AND kind='direct'`, companyID).Scan(&n); err != nil || n != 4 {
		t.Fatalf("owner DMs = %d (err %v), want 4", n, err)
	}
	var allHands *string
	if err := pool.QueryRow(ctx, `
		SELECT all_hands_conversation_id FROM companies WHERE id=$1`, companyID).Scan(&allHands); err != nil || allHands == nil {
		t.Fatalf("all_hands_conversation_id not stamped: %v %v", allHands, err)
	}
	var members int
	if err := pool.QueryRow(ctx, `
		SELECT jsonb_array_length(members) FROM conversations WHERE id=$1`, *allHands).Scan(&members); err != nil || members != 5 {
		t.Fatalf("all-hands members = %d (err %v), want 5 (owner + 4 agents)", members, err)
	}

	// One-shot: a second call must not duplicate anything.
	if err := s.OnboardStarterAgents(ctx, nil, companyID, "", ""); err != nil {
		t.Fatalf("second onboard: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM participants WHERE company_id=$1 AND kind='agent'`, companyID).Scan(&n); err != nil || n != 4 {
		t.Fatalf("after rerun agents = %d (err %v), want 4", n, err)
	}
}

// TestJoinAllHandsSystemMessage: joining a fresh participant appends the
// member, posts one system row, and is idempotent on rejoin.
func TestJoinAllHandsSystemMessage(t *testing.T) {
	pool := onboardTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("jh%d", time.Now().UnixNano())
	companyID, _ := seedOnboardFixture(t, pool, ns)
	defer cleanupOnboard(t, pool, companyID)

	s := &Store{Pool: pool}
	if err := s.OnboardStarterAgents(ctx, nil, companyID, "", ""); err != nil {
		t.Fatalf("onboard: %v", err)
	}
	var convID string
	if err := pool.QueryRow(ctx, `
		SELECT all_hands_conversation_id FROM companies WHERE id=$1`, companyID).Scan(&convID); err != nil {
		t.Fatalf("all-hands id: %v", err)
	}
	newbie := "u-" + ns + "-x"
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, kind, name, role, initial, avatar_bg, status, company_id)
		VALUES ($1,'human','Newbie',NULL,'N','#123','avail',$2)`,
		newbie, companyID); err != nil {
		t.Fatalf("seed newbie: %v", err)
	}
	if err := s.JoinAllHands(ctx, nil, companyID, newbie); err != nil {
		t.Fatalf("join: %v", err)
	}
	var members int
	if err := pool.QueryRow(ctx, `
		SELECT jsonb_array_length(members) FROM conversations WHERE id=$1`, convID).Scan(&members); err != nil || members != 6 {
		t.Fatalf("members = %d (err %v), want 6", members, err)
	}
	var msgs int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM messages WHERE conversation_id=$1 AND kind='system'`, convID).Scan(&msgs); err != nil || msgs != 1 {
		t.Fatalf("system msgs = %d (err %v), want 1", msgs, err)
	}
	// Idempotent rejoin: no double member, no double system row.
	if err := s.JoinAllHands(ctx, nil, companyID, newbie); err != nil {
		t.Fatalf("rejoin: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT jsonb_array_length(members) FROM conversations WHERE id=$1`, convID).Scan(&members); err != nil || members != 6 {
		t.Fatalf("after rejoin members = %d, want 6", members)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM messages WHERE conversation_id=$1 AND kind='system'`, convID).Scan(&msgs); err != nil || msgs != 1 {
		t.Fatalf("after rejoin system msgs = %d, want 1", msgs)
	}
}

// TestSeedMemberDmsIdempotent: pairs are created once; a second sweep
// adds nothing.
func TestSeedMemberDmsIdempotent(t *testing.T) {
	pool := onboardTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("dm%d", time.Now().UnixNano())
	companyID, _ := seedOnboardFixture(t, pool, ns)
	defer cleanupOnboard(t, pool, companyID)

	s := &Store{Pool: pool}
	if err := s.OnboardStarterAgents(ctx, nil, companyID, "", ""); err != nil {
		t.Fatalf("onboard: %v", err)
	}
	joiner := "u-" + ns + "-j"
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id, kind, name, role, initial, avatar_bg, status, company_id)
		VALUES ($1,'human','Joiner',NULL,'J','#123','avail',$2)`,
		joiner, companyID); err != nil {
		t.Fatalf("seed joiner: %v", err)
	}
	if err := s.SeedMemberDms(ctx, companyID, joiner); err != nil {
		t.Fatalf("seed dms: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM conversations c
		 WHERE c.company_id=$1 AND c.kind='direct' AND c.members @> to_jsonb(ARRAY[$2::text])`,
		companyID, joiner).Scan(&n); err != nil || n != 5 {
		t.Fatalf("joiner DMs = %d (err %v), want 5 (owner + 4 agents)", n, err)
	}
	if err := s.SeedMemberDms(ctx, companyID, joiner); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM conversations WHERE company_id=$1 AND kind='direct'`, companyID).Scan(&n); err != nil || n != 9 {
		t.Fatalf("total directs = %d (err %v), want 9 (4 owner + 5 joiner)", n, err)
	}
}
