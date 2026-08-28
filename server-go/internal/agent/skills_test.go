package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateSkillName(t *testing.T) {
	cases := []struct{ name, want string }{
		{"", "required"},
		{"good-skill", ""},
		{"BadName", "lowercase"},
		{"has space", "lowercase"},
		{"-lead", "hyphen"},
		{"trail-", "hyphen"},
		{"double--dash", "consecutive"},
	}
	for _, c := range cases {
		got := ValidateSkillName(c.name)
		if c.want == "" && got != "" {
			t.Fatalf("name %q should be valid, got %q", c.name, got)
		}
		if c.want != "" && !strings.Contains(got, c.want) {
			t.Fatalf("name %q: got %q, want containing %q", c.name, got, c.want)
		}
	}
}

func TestSkillLifecycle(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, companyID := seedMemoryFixture(t, s, ctx)

	// Create.
	path, err := s.SkillCreate(ctx, agentID, companyID, "extract", "pull structured data")
	if err != nil {
		t.Fatal(err)
	}
	if path != "skills/extract/SKILL.md" {
		t.Fatalf("path: %q", path)
	}
	// Duplicate create rejected.
	if _, err := s.SkillCreate(ctx, agentID, companyID, "extract", "again"); err == nil {
		t.Fatal("duplicate create must fail")
	}
	// Read.
	body, err := s.SkillRead(ctx, agentID, "extract", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "pull structured data") {
		t.Fatalf("read: %q", body)
	}
	// Missing skill → error.
	if _, err := s.SkillRead(ctx, agentID, "nope", ""); err == nil {
		t.Fatal("missing skill read must fail")
	}

	// List: text + JSON with frontmatter parsing.
	out, err := SkillList(ctx, s, agentID, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "extract") || !strings.Contains(out, "pull structured data") {
		t.Fatalf("list: %q", out)
	}
	out, err = SkillList(ctx, s, agentID, true)
	if err != nil {
		t.Fatal(err)
	}
	var parsed []SkillIndexEntry
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 1 {
		t.Fatalf("json: %v %+v", err, parsed)
	}
	if parsed[0].Name != "extract" || parsed[0].Description != "pull structured data" {
		t.Fatalf("entry: %+v", parsed[0])
	}
}

func TestSkillHubInstall(t *testing.T) {
	s, _, ctx := testStack(t)
	agentID, _ := seedMemoryFixture(t, s, ctx)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/skills/remote-skill" {
			t.Fatalf("path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(SkillManifest{Name: "remote-skill", Description: "remote test skill", Files: []SkillManifestFile{{Path: "SKILL.md", Body: "---\nname: remote-skill\ndescription: remote test skill\n---\n"}, {Path: "scripts/run.py", Body: "print('ok')"}}})
	}))
	defer server.Close()
	name, count, err := s.SkillInstall(ctx, agentID, server.URL+"/skills/remote-skill", "")
	if err != nil || name != "remote-skill" || count != 2 {
		t.Fatalf("install: name=%q count=%d err=%v", name, count, err)
	}
	body, err := s.SkillRead(ctx, agentID, name, "scripts/run.py")
	if err != nil || body != "print('ok')" {
		t.Fatalf("installed file: %q %v", body, err)
	}
}
