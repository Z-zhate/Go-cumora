package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

func TestCalendarEvents(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, convoID, token := seedRestFixture(t, pool, ctx)

	srv := &Server{
		Auth:     &Store{Pool: pool},
		Agent:    &agent.Store{Pool: pool},
		Calendar: &CalendarStore{Pool: pool, Redis: r},
		Redis:    r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}
	do := func(method, path, body string) (*http.Response, string) {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rd)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		auth(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	// Subscribe BEFORE the write so the publish is observed.
	sub := r.Subscribe(ctx, "cumora:calendar.events")
	defer sub.Close()

	start := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	end := time.Now().Add(25 * time.Hour).UTC().Format(time.RFC3339)

	// Create a full event with recurrence + reminder.
	resp, body := do("POST", "/calendar/events", fmt.Sprintf(
		`{"title":"Standup","kind":"personal","startAt":%q,"endAt":%q,`+
			`"recurrence":{"freq":"weekly","interval":1,"byweekday":[1,3]},`+
			`"reminderMinutesBefore":10,"reminderChannel":"toast"}`, start, end))
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	var created struct {
		Event CalendarEventPayload `json:"event"`
	}
	_ = json.Unmarshal([]byte(body), &created)
	ev := created.Event
	if ev.Title != "Standup" || ev.Kind != "personal" || ev.Status != "active" {
		t.Fatalf("event: %s", body)
	}
	if ev.Recurrence == nil || !strings.Contains(string(ev.Recurrence), `"weekly"`) {
		t.Fatalf("recurrence: %s", string(ev.Recurrence))
	}
	if ev.ReminderMinutesBefore == nil || *ev.ReminderMinutesBefore != 10 {
		t.Fatalf("reminder: %+v", ev.ReminderMinutesBefore)
	}

	// calendar.changed published.
	msg, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Payload, `"kind":"event.created"`) {
		t.Fatalf("event: %s", msg.Payload)
	}

	// List contains it.
	resp, body = do("GET", "/calendar/events", "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"Standup"`) {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}

	// Single get.
	resp, body = do("GET", "/calendar/events/"+ev.ID, "")
	if resp.StatusCode != 200 || !strings.Contains(body, ev.ID) {
		t.Fatalf("get: %d %s", resp.StatusCode, body)
	}

	// agent_task without assignee → 400.
	resp, body = do("POST", "/calendar/events", `{"title":"T","kind":"agent_task","startAt":`+fmt.Sprintf("%q", start)+`}`)
	if resp.StatusCode != 400 || !strings.Contains(body, "assigneeId") {
		t.Fatalf("agent_task: %d %s", resp.StatusCode, body)
	}

	// Reminders must be co-set.
	resp, body = do("POST", "/calendar/events", `{"title":"T","startAt":`+fmt.Sprintf("%q", start)+`,"reminderMinutesBefore":5}`)
	if resp.StatusCode != 400 || !strings.Contains(body, "both") {
		t.Fatalf("reminder pair: %d %s", resp.StatusCode, body)
	}

	// Bad startAt → 400.
	resp, _ = do("POST", "/calendar/events", `{"title":"T","startAt":"nope"}`)
	if resp.StatusCode != 400 {
		t.Fatalf("bad startAt: %d", resp.StatusCode)
	}

	// Foreign assignee → 400.
	resp, body = do("POST", "/calendar/events", `{"title":"T","startAt":`+fmt.Sprintf("%q", start)+`,"assigneeId":"ghost"}`)
	if resp.StatusCode != 400 || !strings.Contains(body, "workspace") {
		t.Fatalf("foreign assignee: %d %s", resp.StatusCode, body)
	}

	// targetConversationId in-tenant passes.
	resp, _ = do("POST", "/calendar/events", `{"title":"With convo","startAt":`+fmt.Sprintf("%q", start)+`,"targetConversationId":"`+convoID+`"}`)
	if resp.StatusCode != 201 {
		resp2, b2 := do("POST", "/calendar/events", `{"title":"With convo","startAt":`+fmt.Sprintf("%q", start)+`,"targetConversationId":"`+convoID+`"}`)
		t.Fatalf("convo pin: %d %s", resp2.StatusCode, b2)
	}

	// Privacy: private event invisible to another member, visible to creator.
	resp, body = do("POST", "/calendar/events", `{"title":"Secret","startAt":`+fmt.Sprintf("%q", start)+`,"isPrivate":true}`)
	if resp.StatusCode != 201 {
		t.Fatalf("private create: %d %s", resp.StatusCode, body)
	}
	var priv struct {
		Event CalendarEventPayload `json:"event"`
	}
	_ = json.Unmarshal([]byte(body), &priv)

	// Second member in the same company.
	other := "user-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name) VALUES ($1,$2,'Other')`,
		other, other+"@poc.test"); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, other)
	if _, err := pool.Exec(ctx, `
		INSERT INTO company_members (company_id, user_id, role) VALUES ($1,$2,'member') ON CONFLICT DO NOTHING`,
		companyID, other); err != nil {
		t.Fatal(err)
	}
	tok2 := "tok3-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, last_used_at)
		VALUES ($1,$2,NOW() + INTERVAL '7 days',NOW())`, HashToken(tok2), other); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, other)

	req2, _ := http.NewRequest("GET", ts.URL+"/calendar/events/"+priv.Event.ID, nil)
	req2.Header.Set("Authorization", "Bearer "+tok2)
	req2.Header.Set("x-company-id", companyID)
	resp2, _ := http.DefaultClient.Do(req2)
	resp2.Body.Close()
	if resp2.StatusCode != 404 {
		t.Fatalf("privacy get: %d (want opaque 404)", resp2.StatusCode)
	}
	// The other member's list excludes the private row.
	req2, _ = http.NewRequest("GET", ts.URL+"/calendar/events", nil)
	req2.Header.Set("Authorization", "Bearer "+tok2)
	req2.Header.Set("x-company-id", companyID)
	resp2, err = http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	var list2 struct {
		Events []CalendarEventPayload `json:"events"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&list2)
	resp2.Body.Close()
	for _, e := range list2.Events {
		if e.ID == priv.Event.ID {
			t.Fatalf("private row leaked into other member's list")
		}
	}

	// Delete: creator succeeds, second delete 404.
	resp, body = do("DELETE", "/calendar/events/"+priv.Event.ID, "")
	if resp.StatusCode != 200 {
		t.Fatalf("delete: %d %s", resp.StatusCode, body)
	}
	resp, _ = do("DELETE", "/calendar/events/"+priv.Event.ID, "")
	if resp.StatusCode != 404 {
		t.Fatalf("double delete: %d", resp.StatusCode)
	}
}
