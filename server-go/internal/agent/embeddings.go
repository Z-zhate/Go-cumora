// Memory embeddings (agents/embeddings.ts parity): text-embedding-3-small
// vectors stored in agent_workspace.embedding (pgvector, best-effort —
// a missing extension or a failed API call degrades to recency-only
// retrieval). Embedder is injectable; the OpenAI HTTP client is wired
// when OPENAI_API_KEY is set, matching the Node single-key path.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	embedModel         = "text-embedding-3-small"
	embedDim           = 1536
	embedMaxChars      = 8000
	embedBackfillN     = 50
	embedBackfillDelay = 80 * time.Millisecond
)

// Embedder produces a pgvector literal ("[0.1,0.2,…]") for one text, or
// "" when embedding failed / is unavailable (embedText parity).
type Embedder interface {
	EmbedText(ctx context.Context, text string) string
}

// OpenAIEmbedder calls the OpenAI embeddings endpoint
// (embeddings.ts embedText parity: trim → 8K cap → 1536-dim check →
// literal string).
type OpenAIEmbedder struct {
	// BaseURL defaults to https://api.openai.com/v1.
	BaseURL string
	// APIKey defaults to OPENAI_API_KEY; empty → embed disabled.
	APIKey string
	Client *http.Client
}

func (e *OpenAIEmbedder) baseURL() string {
	if e.BaseURL != "" {
		return e.BaseURL
	}
	if v := os.Getenv("OPENAI_BASE_URL"); v != "" {
		return v
	}
	return "https://api.openai.com/v1"
}

func (e *OpenAIEmbedder) apiKey() string {
	if e.APIKey != "" {
		return e.APIKey
	}
	return os.Getenv("OPENAI_API_KEY")
}

func (e *OpenAIEmbedder) EmbedText(ctx context.Context, text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	key := e.apiKey()
	if key == "" {
		return ""
	}
	if len(trimmed) > embedMaxChars {
		trimmed = trimmed[:embedMaxChars]
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	payload, _ := json.Marshal(map[string]any{"model": embedModel, "input": trimmed})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		e.baseURL()+"/embeddings", bytes.NewReader(payload))
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		fmt.Printf("[embed] failed: %v\n", err)
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Printf("[embed] http %d\n", resp.StatusCode)
		return ""
	}
	var out struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return ""
	}
	if len(out.Data) == 0 || len(out.Data[0].Embedding) != embedDim {
		return ""
	}
	parts := make([]string, len(out.Data[0].Embedding))
	for i, v := range out.Data[0].Embedding {
		parts[i] = fmt.Sprintf("%g", v)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// pgvectorAvailable caches the extension probe (hasPgVector parity).
var (
	pgvectorOnce     sync.Once
	pgvectorAvailble bool
)

// HasPgVector reports whether the vector extension is installed
// (probed once per process).
func HasPgVector(ctx context.Context, s *Store) bool {
	pgvectorOnce.Do(func() {
		if s == nil || s.Pool == nil {
			return
		}
		err := s.Pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`).
			Scan(&pgvectorAvailble)
		if err != nil {
			pgvectorAvailble = false
		}
	})
	return pgvectorAvailble
}

// EmbedMemoryAtWrite embeds body and returns the (value, has) pair for
// the MemoryNote INSERT — the write-time path in cli.ts cmdMemory note
// (embedding computed BEFORE insert so the row lands with both).
// Returns has=false when the embedder is nil, pgvector is absent, or
// the call failed → the INSERT omits the column (Node fallback).
func (s *Store) EmbedMemoryAtWrite(ctx context.Context, e Embedder, body string) (string, bool) {
	if e == nil || !HasPgVector(ctx, s) {
		return "", false
	}
	vec := e.EmbedText(ctx, body)
	if vec == "" {
		return "", false
	}
	return vec, true
}

// BackfillMemoryEmbeddings walks memory rows missing a vector and fills
// them in, throttled (backfillMemoryEmbeddings parity). Fire-and-forget
// at boot.
func (s *Store) BackfillMemoryEmbeddings(ctx context.Context, e Embedder) (processed, failed int) {
	if e == nil || !HasPgVector(ctx, s) {
		return 0, 0
	}
	for {
		rows, err := s.Pool.Query(ctx, `
			SELECT agent_id, path, body FROM agent_workspace
			 WHERE path LIKE 'memory/%' AND embedding IS NULL AND body <> ''
			 LIMIT $1`, embedBackfillN)
		if err != nil {
			return processed, failed
		}
		type row struct{ AgentID, Path, Body string }
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.AgentID, &r.Path, &r.Body); err == nil {
				batch = append(batch, r)
			}
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}
		for _, r := range batch {
			vec := e.EmbedText(ctx, r.Body)
			if vec == "" {
				failed++
			} else if _, err := s.Pool.Exec(ctx, `
				UPDATE agent_workspace SET embedding = $1::vector
				 WHERE agent_id = $2 AND path = $3`, vec, r.AgentID, r.Path); err != nil {
				failed++
			} else {
				processed++
			}
			select {
			case <-ctx.Done():
				return processed, failed
			case <-time.After(embedBackfillDelay):
			}
		}
		if len(batch) < embedBackfillN {
			break
		}
	}
	if processed+failed > 0 {
		fmt.Printf("[embed:backfill] memory embeddings ready — processed=%d failed=%d\n", processed, failed)
	}
	return processed, failed
}

// MemorySemanticSearch returns up-to-limit unpinned memories ordered by
// cosine distance to the query vector (inproc-client.ts relevant CTE
// parity). Empty queryVec → nil.
type SemanticHit struct {
	Path      string
	Body      string
	Meta      map[string]any
	UpdatedAt time.Time
}

func (s *Store) MemorySemanticSearch(ctx context.Context, agentID, queryVec string, limit int) ([]SemanticHit, error) {
	if queryVec == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT path, body, meta, updated_at FROM agent_workspace
		 WHERE agent_id = $1 AND path LIKE 'memory/%'
		   AND embedding IS NOT NULL
		   AND COALESCE((meta->>'pinned')::boolean, false) = false
		 ORDER BY embedding <=> $2::vector ASC
		 LIMIT $3`, agentID, queryVec, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SemanticHit
	for rows.Next() {
		var h SemanticHit
		var meta []byte
		if err := rows.Scan(&h.Path, &h.Body, &meta, &h.UpdatedAt); err == nil {
			_ = json.Unmarshal(meta, &h.Meta)
			out = append(out, h)
		}
	}
	return out, rows.Err()
}
