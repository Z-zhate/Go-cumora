// Embeddings tests: OpenAI wire shape via httptest + write-time insert +
// semantic search ordering (real PG with pgvector, skipped otherwise).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// staticEmbedder returns a fixed 1536-dim vector literal for any
// non-empty text.
type staticEmbedder struct{ calls int }

func (s *staticEmbedder) EmbedText(_ context.Context, text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	s.calls++
	return "[" + strings.TrimSuffix(strings.Repeat("0.5,", 1536), ",") + "]"
}

// TestOpenAIEmbedderWireShape: correct endpoint, auth header, model,
// input trimming; 1536 floats → literal; non-1536 → empty.
func TestOpenAIEmbedderWireShape(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		gotBody = string(buf)
		// Two floats only — dimension mismatch path.
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.5,0.25]}]}`))
	}))
	defer srv.Close()
	e := &OpenAIEmbedder{BaseURL: srv.URL, APIKey: "k-test"}
	if got := e.EmbedText(context.Background(), "hello"); got != "" {
		t.Fatalf("non-1536 vector should yield empty, got %q", got)
	}
	if gotAuth != "Bearer k-test" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"model":"text-embedding-3-small"`) || !strings.Contains(gotBody, `"input":"hello"`) {
		t.Fatalf("body = %q", gotBody)
	}

	// Full-dimension success path.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vec := make([]string, 1536)
		for i := range vec {
			vec[i] = "0.5"
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[` + strings.Trim(strings.Join(vec, ","), ",") + `]}]}`))
	}))
	defer srv2.Close()
	e2 := &OpenAIEmbedder{BaseURL: srv2.URL, APIKey: "k"}
	got := e2.EmbedText(context.Background(), "hello")
	if !strings.HasPrefix(got, "[") || !strings.HasSuffix(got, "]") || strings.Count(got, ",") != 1535 {
		t.Fatalf("literal shape wrong: %.40s…", got)
	}
	// Empty input short-circuits (no HTTP).
	if e2.EmbedText(context.Background(), "   ") != "" {
		t.Fatal("blank input should embed to empty")
	}
	// No API key → disabled.
	if (&OpenAIEmbedder{BaseURL: srv2.URL}).EmbedText(context.Background(), "x") != "" {
		t.Fatal("missing key should yield empty")
	}
}

// TestMemoryNoteEmbedsAtWrite (PG+pgvector): a wired embedder lands the
// vector in the row; nil embedder leaves it NULL.
func TestMemoryNoteEmbedsAtWrite(t *testing.T) {
	pool := onboardTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("em%d", time.Now().UnixNano())
	s := &Store{Pool: pool}
	if !HasPgVector(ctx, s) {
		t.Skip("pgvector not installed")
	}
	emb := &staticEmbedder{}
	id, err := s.MemoryNote(ctx, emb, "ag-"+ns, "co-"+ns, "remember the semantic thing", "", "fact", "")
	_ = id
	if err != nil {
		t.Fatalf("note: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agent_workspace WHERE agent_id=$1`, "ag-"+ns)
		_, _ = pool.Exec(ctx, `DELETE FROM agent_log WHERE agent_id=$1`, "ag-"+ns)
		_, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, "co-"+ns)
	})
	var hasVec bool
	if err := pool.QueryRow(ctx, `
		SELECT embedding IS NOT NULL FROM agent_workspace WHERE agent_id=$1 AND path LIKE 'memory/%'`,
		"ag-"+ns).Scan(&hasVec); err != nil || !hasVec {
		t.Fatalf("embedding present = %v err=%v", hasVec, err)
	}
	// Nil embedder → NULL vector (fallback path).
	id2, err := s.MemoryNote(ctx, nil, "ag-"+ns, "co-"+ns, "no vector for me", "", "fact", "")
	if err != nil {
		t.Fatalf("note2: %v", err)
	}
	_ = id2
	var nulls int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM agent_workspace WHERE agent_id=$1 AND embedding IS NULL`,
		"ag-"+ns).Scan(&nulls); err != nil || nulls != 1 {
		t.Fatalf("NULL-vector rows = %d err=%v, want 1", nulls, err)
	}

	// Semantic search returns only the embedded row.
	hits, err := s.MemorySemanticSearch(ctx, "ag-"+ns, "["+strings.TrimSuffix(strings.Repeat("0.5,", 1536), ",")+"]", 5)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Body, "semantic thing") {
		t.Fatalf("hits = %+v", hits)
	}
}

// TestBackfillMemoryEmbeddings (PG+pgvector): NULL-vector rows get
// filled by the throttled sweep.
func TestBackfillMemoryEmbeddings(t *testing.T) {
	pool := onboardTestPool(t)
	ctx := context.Background()
	ns := fmt.Sprintf("bf%d", time.Now().UnixNano())
	s := &Store{Pool: pool}
	if !HasPgVector(ctx, s) {
		t.Skip("pgvector not installed")
	}
	_, _ = pool.Exec(ctx, `INSERT INTO companies (id,name,slug) VALUES ($1,'bf','bf') ON CONFLICT DO NOTHING`, "co-"+ns)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM companies WHERE id=$1`, "co-"+ns) })
	for range 2 {
		if _, err := s.MemoryNote(ctx, nil, "ag-"+ns, "co-"+ns, "backfill me "+ns, "", "fact", ""); err != nil {
			t.Fatalf("note: %v", err)
		}
	}
	processed, failed := s.BackfillMemoryEmbeddings(ctx, &staticEmbedder{})
	if processed < 2 || failed != 0 {
		t.Fatalf("backfill processed=%d failed=%d, want ≥2/0", processed, failed)
	}
	var remaining int
	_ = pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM agent_workspace WHERE agent_id=$1 AND embedding IS NULL`, "ag-"+ns).Scan(&remaining)
	if remaining != 0 {
		t.Fatalf("remaining NULL vectors = %d", remaining)
	}
	_ = json.Marshal
}
