package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
	"github.com/cuczhangyi/go-cumora/server-go/internal/infra"
	"github.com/redis/go-redis/v9"
)

// TestRuntimeFullSurface exercises the /runtime endpoints added for
// BYOA/agent-runner parity: status, typing, busy heartbeat, thinking
// claims, worklog claims, events, run finish, notices, persona,
// roster, memory query, context, triage. It runs against the real
// PG/Redis test stack.
func TestRuntimeFullSurface(t *testing.T) {
	pool := testPool(t)
	r := testRedis(t)
	ctx := context.Background()
	ns := fmt.Sprintf("poc-test-%d", time.Now().UnixNano())
	companyID, agentID, convoID := "c-"+ns, "agent-"+ns, "convo-"+ns

	seeds := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO companies (id, name, slug) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, []any{companyID, "Poc", companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'agent','Poc Agent','P','#f00','avail') ON CONFLICT DO NOTHING`, []any{agentID, companyID}},
		{`INSERT INTO participants (id, company_id, kind, name, initial, avatar_bg, status)
		  VALUES ($1,$2,'human','Human','H','#0ff','resting') ON CONFLICT DO NOTHING`, []any{"human-" + ns, companyID}},
		{`INSERT INTO conversations (id, kind, title, members, company_id) VALUES ($1,'direct','poc',$2::jsonb,$3)`,
			[]any{convoID, fmt.Sprintf(`["%s","%s"]`, agentID, "human-"+ns), companyID}},
		{`INSERT INTO conversation_counters (conversation_id, next_sequence) VALUES ($1, 2)`, []any{convoID}},
		{`INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
		  VALUES ($1,$2,$3,'text','hello',1,$4)`, []any{"m-" + ns, convoID, "human-" + ns, companyID}},
		{`INSERT INTO agent_workspace (agent_id, path, body, company_id, meta, updated_at)
		  VALUES ($1,$2,$3,$4,$5::jsonb,NOW())`, []any{agentID, "memory/note/poc.md", "remember this", companyID, `{"about":"poc","kind":"note"}`}},
		{`INSERT INTO agent_climate (agent_id, about_id, company_id, affinity, trust, last_note, updated_at)
		  VALUES ($1,$2,$3,0.8,0.9,'good',NOW())`, []any{agentID, "human-" + ns, companyID}},
	}
	for _, s := range seeds {
		if _, err := pool.Exec(ctx, s.q, s.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agent_runs WHERE company_id=$1`,
			`DELETE FROM llm_calls WHERE company_id=$1`,
			`DELETE FROM agent_triages WHERE company_id=$1`,
			`DELETE FROM agent_events WHERE company_id=$1`,
			`DELETE FROM agent_memory WHERE company_id=$1`,
			`DELETE FROM agent_workspace WHERE company_id=$1`,
			`DELETE FROM agent_climate WHERE company_id=$1`,
			`DELETE FROM conversation_reads WHERE user_id=$1`,
			`DELETE FROM conversations WHERE company_id=$1`,
			`DELETE FROM participants WHERE company_id=$1`,
			`DELETE FROM companies WHERE id=$1`,
		} {
			_, _ = pool.Exec(ctx, q, companyID)
		}
		_, _ = pool.Exec(ctx, `DELETE FROM messages WHERE conversation_id=$1`, convoID)
		_, _ = pool.Exec(ctx, `DELETE FROM conversation_counters WHERE conversation_id=$1`, convoID)
	})

	store := &agent.Store{Pool: pool}
	ledger := &agent.Ledger{Pool: pool}
	srv := &Server{
		Secret: "poc-test-secret",
		Store:  &StoreAdapter{Store: store, Redis: r},
		Ledger: &LedgerAdapter{Ledger: ledger},
		CLI:    &StoreAdapter{Store: store, Redis: r},
		Work:   &StoreAdapter{Store: store, Redis: r},
		Triage: &StoreAdapter{Store: store},
		Redis:  r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	tok, _ := SignAgentToken("poc-test-secret", agentID, companyID, time.Hour)
	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest("POST", ts.URL+path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		if resp.StatusCode >= 400 {
			t.Fatalf("POST %s = %d: %s", path, resp.StatusCode, raw)
		}
		return resp.StatusCode, out
	}
	get := func(path string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		if resp.StatusCode >= 400 {
			t.Fatalf("GET %s = %d: %s", path, resp.StatusCode, raw)
		}
		return resp.StatusCode, out
	}

	// persona + roster.
	_, p := get("/runtime/persona")
	if p["persona"].(map[string]any)["id"] != agentID {
		t.Fatalf("persona: %#v", p["persona"])
	}
	_, roster := get("/runtime/roster")
	rosterText, ok := roster["roster"].(string)
	if !ok || !strings.Contains(rosterText, "YOUR TEAMMATES") || !strings.Contains(rosterText, "human-") {
		t.Fatalf("roster: %#v", roster)
	}

	// memory/query.
	_, mem := post("/runtime/memory/query", `{"queryText":"poc","limits":{"total":5}}`)
	if len(mem["rows"].([]any)) != 1 {
		t.Fatalf("memory rows: %#v", mem)
	}

	// context (recent messages, one flat Node-compatible row per message).
	_, cctx := post("/runtime/context", fmt.Sprintf(`{"conversationIds":["%s"]}`, convoID))
	rows, ok := cctx["rows"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("context: %#v", cctx)
	}
	row, ok := rows[0].(map[string]any)
	if !ok || row["conversation_id"] != convoID || row["author_id"] == nil {
		t.Fatalf("context row: %#v", row)
	}

	// climate.
	_, clim := get("/runtime/climate")
	if len(clim["rows"].([]any)) != 1 {
		t.Fatalf("climate: %#v", clim)
	}

	// status + status/heartbeat flip the participants column.
	post("/runtime/status", `{"status":"working"}`)
	var dbStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1`, agentID).Scan(&dbStatus); err != nil {
		t.Fatal(err)
	}
	if dbStatus != "working" {
		t.Fatalf("status after /runtime/status = %q, want working", dbStatus)
	}
	post("/runtime/status/heartbeat", `{"status":"thinking"}`)
	if err := pool.QueryRow(ctx, `SELECT status FROM participants WHERE id=$1`, agentID).Scan(&dbStatus); err != nil {
		t.Fatal(err)
	}
	if dbStatus != "thinking" {
		t.Fatalf("status after heartbeat = %q, want thinking", dbStatus)
	}

	// typing publish (CH_TYPING consumed via a subscriber).
	//
	// cgpool:typing is a SHARED channel and `go test ./...` runs packages in
	// parallel, so other tests' typing events can arrive on this subscription.
	// Read until OUR agentId shows up (bounded) instead of asserting on
	// whichever message happened to land first.
	typingSub := r.Subscribe(ctx, "cgpool:typing")
	defer typingSub.Close()
	post("/runtime/typing", fmt.Sprintf(`{"conversationId":"%s","done":false}`, convoID))
	want := `"agentId":"` + agentID + `"`
	seen := false
	typingDeadline := time.Now().Add(10 * time.Second)
	for !seen && time.Now().Before(typingDeadline) {
		rcvCtx, cancel := context.WithTimeout(ctx, time.Until(typingDeadline))
		msg, err := typingSub.ReceiveMessage(rcvCtx)
		cancel()
		if err != nil {
			break
		}
		seen = strings.Contains(msg.Payload, want)
	}
	if !seen {
		t.Fatalf("no typing payload for %s on cgpool:typing", agentID)
	}

	// busy heartbeat + clear.
	post("/runtime/busy/heartbeat", `{"ttlSec":5}`)
	if v, err := r.Get(ctx, "cgpool:busy:"+agentID); err != nil || v == "" {
		t.Fatalf("busy key: %q err=%v", v, err)
	}
	post("/runtime/busy/clear", `{}`)
	if v, err := r.Get(ctx, "cgpool:busy:"+agentID); err == nil && v != "" {
		t.Fatalf("busy key not cleared: %q", v)
	}

	// thinking mark + peek (peer agent composes) + unmark.
	post("/runtime/thinking/mark", fmt.Sprintf(`{"conversationIds":["%s"],"ttlSec":60}`, convoID))
	_, peek := get("/runtime/thinking/peek?conversationId=" + convoID)
	agents := peek["agents"].([]any)
	if len(agents) != 1 || agents[0].(map[string]any)["agentId"] != agentID {
		t.Fatalf("thinking peek: %#v", peek)
	}
	// Compose anchor stamped at turn start.
	if anchor := r.GetComposeAnchor(ctx, agentID, convoID); anchor <= 0 {
		t.Fatalf("compose anchor not stamped: %d", anchor)
	}
	post("/runtime/thinking/unmark", fmt.Sprintf(`{"conversationIds":["%s"]}`, convoID))
	_, peek2 := get("/runtime/thinking/peek?conversationId=" + convoID)
	if len(peek2["agents"].([]any)) != 0 {
		t.Fatalf("thinking not cleared: %#v", peek2)
	}

	// worklog claim → second claim rejected → release → claim ok.
	_, claim1 := post("/runtime/worklog/claim", `{"scopeKey":"tenant:`+companyID+`","taskType":"web-search","subject":"cgpool docs"}`)
	if !claim1["accepted"].(bool) {
		t.Fatalf("first worklog claim rejected: %#v", claim1)
	}
	_, claim2 := post("/runtime/worklog/claim", `{"scopeKey":"tenant:`+companyID+`","taskType":"web-search","subject":"cgpool docs"}`)
	if claim2["accepted"].(bool) {
		t.Fatalf("second worklog claim accepted: %#v", claim2)
	}
	_, wpeek := get("/runtime/worklog/peek?scopeKey=tenant:" + companyID)
	if len(wpeek["entries"].([]any)) != 1 {
		t.Fatalf("worklog peek: %#v", wpeek)
	}
	post("/runtime/worklog/release", `{"scopeKey":"tenant:`+companyID+`","taskType":"web-search","subject":"cgpool docs"}`)
	_, claim3 := post("/runtime/worklog/claim", `{"scopeKey":"tenant:`+companyID+`","taskType":"web-search","subject":"cgpool docs"}`)
	if !claim3["accepted"].(bool) {
		t.Fatalf("post-release claim rejected: %#v", claim3)
	}

	// events (agent_events row).
	runID := "rn-" + ns
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_runs (id, agent_id, company_id, status, stage, started_at, updated_at)
		 VALUES ($1,$2,$3,'running','thinking',NOW(),NOW())`,
		runID, agentID, companyID); err != nil {
		t.Fatal(err)
	}
	post("/runtime/events", fmt.Sprintf(`{"runId":"%s","kind":"turn.completed","title":"done","level":"info"}`, runID))
	var evKind string
	if err := pool.QueryRow(ctx, `SELECT kind FROM agent_events WHERE run_id=$1 AND company_id=$2`, runID, companyID).Scan(&evKind); err != nil {
		t.Fatal(err)
	}
	if evKind != "turn.completed" {
		t.Fatalf("event kind = %q", evKind)
	}

	// runs/:runId/heartbeat refreshes updated_at.
	post("/runtime/runs/"+runID+"/heartbeat", `{}`)
	// runs/:runId/finish.
	post("/runtime/runs/"+runID+"/finish", `{"status":"completed","summary":"ok","toolCallCount":3,"tokenCount":120}`)
	var runStatus string
	var toolCount int
	if err := pool.QueryRow(ctx, `SELECT status, tool_call_count FROM agent_runs WHERE id=$1`, runID).Scan(&runStatus, &toolCount); err != nil {
		t.Fatal(err)
	}
	if runStatus != "completed" || toolCount != 3 {
		t.Fatalf("finish run: status=%q tools=%d", runStatus, toolCount)
	}

	// triage (agent_triages + llm_calls mirror).
	post("/runtime/triage", `{"source":"byoa-claude","model":"claude-opus-4-7","actionable":true,"reason":"asked","usage":{"inputTokens":50,"outputTokens":10}}`)
	var tgCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM agent_triages WHERE company_id=$1 AND source='byoa-claude'`, companyID).Scan(&tgCount); err != nil {
		t.Fatal(err)
	}
	if tgCount != 1 {
		t.Fatalf("triage rows = %d", tgCount)
	}
	var tgPurpose string
	if err := pool.QueryRow(ctx, `SELECT purpose FROM llm_calls WHERE company_id=$1 AND purpose='inbox-triage'`, companyID).Scan(&tgPurpose); err != nil {
		t.Fatalf("triage mirror llm_calls: %v", err)
	}

	// notices: member → posted; second post same key → deduped.
	post("/runtime/notices", fmt.Sprintf(`{"conversationId":"%s","noticeKind":"engine_failure","text":"engine crashed","dedupeKey":"n1-%s"}`, convoID, ns))
	var noticeCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE conversation_id=$1 AND kind='system'`, convoID).Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 1 {
		t.Fatalf("notice messages = %d", noticeCount)
	}
	post("/runtime/notices", fmt.Sprintf(`{"conversationId":"%s","noticeKind":"engine_failure","text":"engine crashed again","dedupeKey":"n1-%s"}`, convoID, ns))
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE conversation_id=$1 AND kind='system'`, convoID).Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 1 {
		t.Fatalf("notice dedupe failed: %d messages", noticeCount)
	}

	// conversation/company-id.
	_, cc := post("/runtime/conversation/company-id", fmt.Sprintf(`{"conversationId":"%s"}`, convoID))
	if cc["companyId"] != companyID {
		t.Fatalf("company-id = %#v", cc)
	}

	// Node short-circuits a human unread message to a verdict; the BYOA daemon
	// then loads /runtime/inbox separately before invoking its local engine.
	_, tp := get("/runtime/inbox-triage/payload")
	verdict, ok := tp["verdict"].(map[string]any)
	if !ok || verdict["actionable"] != true {
		t.Fatalf("triage payload verdict = %#v", tp)
	}

	// conversation/mark-read upserts the cursor.
	post("/runtime/conversation/mark-read", fmt.Sprintf(`{"conversationId":"%s","upToMessageId":"m-%s"}`, convoID, ns))
	var readID string
	if err := pool.QueryRow(ctx, `SELECT last_read_message_id FROM conversation_reads WHERE user_id=$1 AND conversation_id=$2`, agentID, convoID).Scan(&readID); err != nil {
		t.Fatal(err)
	}
	if readID != "m-"+ns {
		t.Fatalf("mark-read id = %q", readID)
	}

	// agenda: minimal actionable:false surface (classifier is a P0 gap).
	_, agenda := get("/runtime/agenda")
	if agenda["actionable"] != false {
		t.Fatalf("agenda: %#v", agenda)
	}

	// cli: reply via --as pinned identity (strips any client --as).
	// The pod's turn flow calls /runtime/inbox first (which advances the
	// seen baseline) before replying — mirror that here so the reply
	// preflight doesn't HELD on the unseen human message.
	_, _ = get("/runtime/inbox?conversationId=" + convoID)
	_, cliResp := post("/runtime/cli", fmt.Sprintf(`{"argv":["--as","evil","reply","%s","hello from cli"]}`, convoID))
	t.Logf("cli response: %#v", cliResp)
	var cliMsg string
	if err := pool.QueryRow(ctx, `
		SELECT body FROM messages
		 WHERE conversation_id=$1 AND kind='text' AND author_id=$2
		 ORDER BY sequence DESC LIMIT 1`, convoID, agentID).Scan(&cliMsg); err != nil {
		t.Fatalf("cli reply row: %v", err)
	}
	if cliMsg != "hello from cli" {
		t.Fatalf("cli reply body = %q", cliMsg)
	}

	// wake-stream SSE: publish a wake and read the frame.
	sseCtx, sseCancel := context.WithTimeout(ctx, 5*time.Second)
	defer sseCancel()
	req, _ := http.NewRequestWithContext(sseCtx, "GET", ts.URL+"/runtime/wake-stream", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("wake-stream headers: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	// Drain the ": connected" comment frame.
	buf := make([]byte, 128)
	_, _ = resp.Body.Read(buf)
	// Give the server's Redis SUBSCRIBE a moment to install before we
	// publish (pub/sub has no replay).
	time.Sleep(300 * time.Millisecond)
	payload := `{"kind":"wake","id":"w-1","reason":"message.new","conversationId":"` + convoID + `","at":123}`
	_ = r.Publish(ctx, "cgpool:wake:"+agentID, payload)
	deadline := time.Now().Add(3 * time.Second)
	var sse string
	for time.Now().Before(deadline) {
		n, err := resp.Body.Read(buf)
		sse += string(buf[:n])
		if strings.Contains(sse, `"at":123}`) {
			break
		}
		if err != nil {
			break
		}
	}
	if !strings.Contains(sse, "event: wake") || !strings.Contains(sse, payload) {
		t.Fatalf("wake-stream frame: %q", sse)
	}

	t.Log("runtime full surface OK: status/typing/busy/thinking/worklog/events/runs/triage/notices/read/cli/wake")
}

// testRedis builds the infra Redis client for the runtime tests.
func testRedis(t *testing.T) *infra.Redis {
	t.Helper()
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
	return r
}
