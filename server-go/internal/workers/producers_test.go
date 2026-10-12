package workers

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// prodTestPool builds the real PG pool (URL shape guard).
func prodTestPool(t *testing.T) *pgxpool.Pool {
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

// fakeSender records sends; can be scripted to fail.
type fakeSender struct {
	ok    bool
	sents []string
}

func (f *fakeSender) Send(_ context.Context, from, subject, text string, to, cc []string, inReplyTo, references, messageID string) (string, error) {
	f.sents = append(f.sents, subject)
	if !f.ok {
		return "", fmt.Errorf("provider down")
	}
	return "<smtp-" + subject + "@host>", nil
}

// TestEmailRetryWithSenderResendsAndPromotes: a due failed email is
// re-sent through the provider; success promotes to 'sent' + clears
// next_retry_at; a provider failure reschedules with backoff.
func TestEmailRetryWithSenderResendsAndPromotes(t *testing.T) {
	pool := prodTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, convoID := "c-"+ns, "cv-"+ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO companies (id,name,slug) VALUES ($1,'p','p') ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	// Members first: the conversations AFTER INSERT trigger projects `members`
	// into conversation_members, which FKs participants(id, company_id).
	// Ids are per-test unique: participants_agent_id_unique is GLOBAL on id for
	// kind='agent', so a literal 'a' from an earlier test would make this
	// INSERT a silent no-op (ON CONFLICT DO NOTHING) and the conversation would
	// then fail the FK.
	memberA, memberB := "a-"+ns, "b-"+ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','A','A','#0af','resting'),
		        ($3,$2,'agent','B','B','#0f0','resting')`,
		memberA, companyID, memberB); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','p',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, memberA, memberB), companyID); err != nil {
		t.Fatal(err)
	}
	mk := func(id string, due bool) {
		dueAt := "NOW() - INTERVAL '1 minute'"
		if !due {
			dueAt = "NOW() + INTERVAL '5 minutes'"
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
			 VALUES ($1,$2,'sys','text','body',1,$3)`, id, convoID, companyID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO email_messages
			  (message_id,conversation_id,company_id,direction,transport_status,
			   retry_attempts,next_retry_at,from_addr,to_addrs,subject,auto_submitted)
			 VALUES ($1,$2,$3,'out','failed',0,`+dueAt+`,'a@b',$4::jsonb,'subj',false)`,
			id, convoID, companyID, `["c@d"]`); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM email_messages WHERE company_id=$1`, companyID)
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	mk("em-ok-"+ns, true)
	mk("em-bad-"+ns, true)
	// 唯一 smtp_message_id 约束:分别改 subject 避免 fake sender 同 id 冲突
	_, _ = pool.Exec(ctx, `UPDATE email_messages SET subject='ok-subj' WHERE message_id=$1`, "em-ok-"+ns)
	_, _ = pool.Exec(ctx, `UPDATE email_messages SET subject='bad-subj' WHERE message_id=$1`, "em-bad-"+ns)
	mk("em-later-"+ns, false)

	s := &fakeSender{ok: true}
	sent, claimed, err := RunEmailRetryTickWithSender(ctx, pool, s, 10)
	if err != nil {
		t.Fatal(err)
	}
	if claimed != 2 || sent != 2 {
		t.Fatalf("sent=%d claimed=%d, want 2/2", sent, claimed)
	}
	var status string
	var nextRetry *time.Time
	if err := pool.QueryRow(ctx, `SELECT transport_status, next_retry_at FROM email_messages WHERE message_id=$1`, "em-ok-"+ns).Scan(&status, &nextRetry); err != nil {
		t.Fatal(err)
	}
	if status != "sent" || nextRetry != nil {
		t.Fatalf("ok row: status=%q nextRetry=%v", status, nextRetry)
	}
	if err := pool.QueryRow(ctx, `SELECT transport_status FROM email_messages WHERE message_id=$1`, "em-later-"+ns).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("not-due row touched: %q", status)
	}

	// Provider failure: reschedules with backoff (attempt 0→1, ~60s).
	s2 := &fakeSender{ok: false}
	if _, err := pool.Exec(ctx, `
		UPDATE email_messages SET transport_status='failed', next_retry_at=NOW()-INTERVAL '1 minute', retry_attempts=0
		 WHERE message_id=$1`, "em-bad-"+ns); err != nil {
		t.Fatal(err)
	}
	sent2, claimed2, err := RunEmailRetryTickWithSender(ctx, pool, s2, 10)
	if err != nil {
		t.Fatal(err)
	}
	if claimed2 != 1 || sent2 != 0 {
		t.Fatalf("failed provider: sent=%d claimed=%d, want 0/1", sent2, claimed2)
	}
	var attempts int
	if err := pool.QueryRow(ctx, `SELECT retry_attempts, transport_status FROM email_messages WHERE message_id=$1`, "em-bad-"+ns).Scan(&attempts, &status); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || status != "failed" {
		t.Fatalf("failed row: attempts=%d status=%q", attempts, status)
	}
	t.Log("email retry with sender OK: promote + backoff reschedule")
}

// TestPollExpiryTickClosesExpired: an open poll past expiresAt gets
// closedAt + closedReason=expired; a future one is untouched.
func TestPollExpiryTickClosesExpired(t *testing.T) {
	pool := prodTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, convoID := "c-"+ns, "cv-"+ns
	if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug) VALUES ($1,'p','p') ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	// Members first: the conversations AFTER INSERT trigger projects `members`
	// into conversation_members, which FKs participants(id, company_id).
	// Ids are per-test unique: participants_agent_id_unique is GLOBAL on id for
	// kind='agent', so a literal 'a' from an earlier test would make this
	// INSERT a silent no-op (ON CONFLICT DO NOTHING) and the conversation would
	// then fail the FK.
	memberA, memberB := "a-"+ns, "b-"+ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','A','A','#0af','resting'),
		        ($3,$2,'agent','B','B','#0f0','resting')`,
		memberA, companyID, memberB); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','p',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, memberA, memberB), companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	expired := `{"question":"q","mode":"single","options":[{"id":"o1","text":"a"}],"expiresAt":"` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) + `"}`
	future := `{"question":"q","mode":"single","options":[{"id":"o1","text":"a"}],"expiresAt":"` + time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339) + `"}`
	mk := func(id, poll string) {
		if _, err := pool.Exec(ctx, `
			INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id,poll)
			 VALUES ($1,$2,'a','poll','',1,$3,$4::jsonb)`, id, convoID, companyID, poll); err != nil {
			t.Fatal(err)
		}
	}
	mk("poll-exp-"+ns, expired)
	mk("poll-fut-"+ns, future)

	closed, err := RunPollExpiryTick(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if closed != 1 {
		t.Fatalf("closed = %d, want 1", closed)
	}
	var closedAt string
	if err := pool.QueryRow(ctx, `SELECT poll->>'closedAt' FROM messages WHERE id=$1`, "poll-exp-"+ns).Scan(&closedAt); err != nil {
		t.Fatal(err)
	}
	if closedAt == "" {
		t.Fatal("expired poll not closed")
	}
	var futClosed string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(poll->>'closedAt','') FROM messages WHERE id=$1`, "poll-fut-"+ns).Scan(&futClosed); err != nil {
		t.Fatal(err)
	}
	if futClosed != "" {
		t.Fatalf("future poll closed: %q", futClosed)
	}
	t.Log("poll expiry OK")
}

// TestDbGCTickSweepsExpired: expired ws_tickets are deleted; fresh
// ones survive; the per-table bounds hold.
func TestDbGCTickSweepsExpired(t *testing.T) {
	pool := prodTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	// ws_tickets retention = 3 days.
	expired := "gc-exp-" + ns
	fresh := "gc-fresh-" + ns
	userID := "u-gc-" + ns
	if _, err := pool.Exec(ctx, `INSERT INTO users (id,email,display_name) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, userID, userID+"@p.test", "gc"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID) })
	for _, tk := range []string{expired, fresh} {
		exp := "NOW() - INTERVAL '4 days'"
		if tk == fresh {
			exp = "NOW() + INTERVAL '1 day'"
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO ws_tickets (token_hash,user_id,expires_at,used_at) VALUES ($1,$2,`+exp+`,NULL)
			ON CONFLICT DO NOTHING`, HashTokenTest(tk), userID); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM ws_tickets WHERE token_hash IN ($1,$2)`, HashTokenTest(expired), HashTokenTest(fresh))
	})
	del, err := RunDbGCTick(ctx, pool, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	if del["ws_tickets"] < 1 {
		t.Fatalf("ws_tickets deleted = %d, want >= 1", del["ws_tickets"])
	}
	var one int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM ws_tickets WHERE token_hash=$1`, HashTokenTest(fresh)).Scan(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("fresh ticket deleted: %d", one)
	}
	t.Log("db-gc OK")
}

// TestEmailGCTickDeletesOrphans: attachment rows whose message is gone
// are swept.
func TestEmailGCTickDeletesOrphans(t *testing.T) {
	pool := prodTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, convoID := "c-"+ns, "cv-"+ns
	if _, err := pool.Exec(ctx, `INSERT INTO companies (id,name,slug) VALUES ($1,'p','p') ON CONFLICT DO NOTHING`, companyID); err != nil {
		t.Fatal(err)
	}
	// Members first: the conversations AFTER INSERT trigger projects `members`
	// into conversation_members, which FKs participants(id, company_id).
	// Ids are per-test unique: participants_agent_id_unique is GLOBAL on id for
	// kind='agent', so a literal 'a' from an earlier test would make this
	// INSERT a silent no-op (ON CONFLICT DO NOTHING) and the conversation would
	// then fail the FK.
	memberA, memberB := "a-"+ns, "b-"+ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		 VALUES ($1,$2,'agent','A','A','#0af','resting'),
		        ($3,$2,'agent','B','B','#0f0','resting')`,
		memberA, companyID, memberB); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO conversations (id,kind,title,members,company_id) VALUES ($1,'group','p',$2::jsonb,$3)`,
		convoID, fmt.Sprintf(`["%s","%s"]`, memberA, memberB), companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM email_attachments WHERE message_id LIKE '%`+ns+`%'`)
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversations WHERE id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, companyID)
	})
	// Orphan: the message exists (FK) but has no email_messages row —
	// the GC's NOT EXISTS clause should sweep it.
	orphan := "orphan-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		 VALUES ($1,$2,'a','text','x',1,$3)`, orphan, convoID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO email_attachments (id,message_id,conversation_id,company_id,filename,mime_type,size_bytes,truncated)
		 VALUES ($1,$2,$3,$4,'f.txt','text/plain',10,false)`, "att-"+ns, orphan, convoID, companyID); err != nil {
		t.Fatal(err)
	}
	// A live one: message exists but no email_messages → also orphan per
	// the NOT EXISTS clause (email_messages only).
	liveMsg := "live-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO messages (id,conversation_id,author_id,kind,body,sequence,company_id)
		 VALUES ($1,$2,'a','text','x',1,$3)`, liveMsg, convoID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO email_messages (message_id,conversation_id,company_id,direction,transport_status,
		  from_addr,to_addrs,subject,auto_submitted)
		 VALUES ($1,$2,$3,'out','sent','a@b','["c@d"]','s',false)`, liveMsg, convoID, companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO email_attachments (id,message_id,conversation_id,company_id,filename,mime_type,size_bytes,truncated)
		 VALUES ($1,$2,$3,$4,'live.txt','text/plain',10,false)`, "att-live-"+ns, liveMsg, convoID, companyID); err != nil {
		t.Fatal(err)
	}
	n, err := RunEmailGCTick(ctx, pool, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Fatalf("orphan deleted = %d, want >= 1", n)
	}
	var live int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM email_attachments WHERE message_id=$1`, liveMsg).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 1 {
		t.Fatalf("live attachment deleted: %d", live)
	}
	t.Log("email-gc OK")
}

// HashTokenTest mirrors api.HashToken for the ws_tickets test seed.
func HashTokenTest(tok string) string {
	return tok + "-hashed"
}
