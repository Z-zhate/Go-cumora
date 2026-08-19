package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cuczhangyi/go-cumora/server-go/internal/agent"
)

// Node parity table for the mention parser (router.ts parseMentionTargets).
func TestParseMentionTargets(t *testing.T) {
	targets := []MentionTarget{
		{ID: "agent-aurora", Name: "Aurora"},
		{ID: "user-ethan", Name: "Ethan"},
	}
	cases := []struct {
		text string
		want []string
	}{
		{"", []string{}},
		{"no mentions here", []string{}},
		{"@agent-aurora please look", []string{"agent-aurora"}},
		{"@Aurora can you", []string{"agent-aurora"}},
		{"ping @Ethan and @agent-aurora", []string{"user-ethan", "agent-aurora"}},
		// email-like must NOT match (start boundary).
		{"email me at bob@example.com", []string{}},
		// @all is skipped.
		{"@all hands", []string{}},
		// dedupe.
		{"@agent-aurora @Aurora", []string{"agent-aurora"}},
		// fallback raw id token when no known target matches.
		{"@someone-else fix", []string{"someone-else"}},
		// end boundary rejects a candidate followed by a tail char, so the
		// fallback consumes the whole raw token (Node does the same).
		{"@agent-aurora-x", []string{"agent-aurora-x"}},
	}
	for _, c := range cases {
		got := ParseMentionTargets(c.text, targets)
		if len(got) != len(c.want) {
			t.Fatalf("parse(%q) = %v want %v", c.text, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("parse(%q) = %v want %v", c.text, got, c.want)
			}
		}
	}
}

func TestCardCreate(t *testing.T) {
	pool, r, ctx := testStack(t)
	_, companyID, _, token := seedRestFixture(t, pool, ctx)

	srv := &Server{
		Auth:   &Store{Pool: pool},
		Agent:  &agent.Store{Pool: pool},
		Boards: &BoardStore{Pool: pool, Redis: r},
		Redis:  r,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	auth := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("x-company-id", companyID)
	}

	// Board via API → first column id.
	req, _ := http.NewRequest("POST", ts.URL+"/boards", io.NopCloser(strings.NewReader(`{"title":"B"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	var colID string
	if err := pool.QueryRow(ctx,
		`SELECT id FROM board_columns WHERE board_id=$1 ORDER BY position ASC LIMIT 1`, created.ID).Scan(&colID); err != nil {
		t.Fatal(err)
	}

	// Mentioned participant so parseMentions resolves the name.
	agentID := "agent-" + shortHex()
	if _, err := pool.Exec(ctx, `
		INSERT INTO participants (id,company_id,kind,name,initial,avatar_bg,status)
		VALUES ($1,$2,'agent','Aurora','A','#123','avail') ON CONFLICT DO NOTHING`, agentID, companyID); err != nil {
		t.Fatal(err)
	}

	sub := r.Subscribe(ctx, "cumora:boards")
	defer sub.Close()

	// Create card with @Aurora mention.
	req, _ = http.NewRequest("POST", ts.URL+"/boards/"+created.ID+"/cards",
		io.NopCloser(strings.NewReader(`{"title":"Fix @Aurora login","description":"asap","columnId":"`+colID+`"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("create card: %d %s", resp.StatusCode, string(body))
	}
	var card CreatedCard
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatal(err)
	}
	if card.Position != 1000 {
		t.Fatalf("first position: %d", card.Position)
	}
	if len(card.Mentions) != 1 || card.Mentions[0] != agentID {
		t.Fatalf("mentions: %v", card.Mentions)
	}

	// Second card → position 2000.
	req, _ = http.NewRequest("POST", ts.URL+"/boards/"+created.ID+"/cards",
		io.NopCloser(strings.NewReader(`{"title":"Second","columnId":"`+colID+`"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var card2 CreatedCard
	_ = json.NewDecoder(resp.Body).Decode(&card2)
	resp.Body.Close()
	if card2.Position != 2000 {
		t.Fatalf("second position: %d", card2.Position)
	}

	// card.created event carries the mentions.
	msg, err := sub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Payload, `"kind":"card.created"`) || !strings.Contains(msg.Payload, agentID) {
		t.Fatalf("event: %s", msg.Payload)
	}

	// Missing title → 400.
	req, _ = http.NewRequest("POST", ts.URL+"/boards/"+created.ID+"/cards",
		io.NopCloser(strings.NewReader(`{"title":"","columnId":"`+colID+`"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("no title: %d", resp.StatusCode)
	}

	// Foreign column → 404.
	req, _ = http.NewRequest("POST", ts.URL+"/boards/"+created.ID+"/cards",
		io.NopCloser(strings.NewReader(`{"title":"X","columnId":"nope"}`)))
	req.Header.Set("Content-Type", "application/json")
	auth(req)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("foreign column: %d", resp.StatusCode)
	}
}
