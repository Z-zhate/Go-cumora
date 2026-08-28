// Documents REST surface (router.ts /documents parity): list + create
// with optional tenant-verified conversation pin. Payloads carry
// ISO-8601 timestamps (string) — the frontend contract.
package api

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DocumentPayload is one document row in API shape.
type DocumentPayload struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	CreatedBy      string  `json:"createdBy"`
	ConversationID *string `json:"conversationId"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
}

// DocumentStore is the DB surface.
type DocumentStore struct {
	Pool *pgxpool.Pool
}

// ErrConversationNotFound maps to the 404 on a cross-tenant pin.
var ErrConversationNotFound = fmt.Errorf("conversation not found")

// shortHex is a compact random id suffix (doc_<hex16> parity).
func shortHex() string {
	return fmt.Sprintf("%x", time.Now().UnixNano()) + fmt.Sprintf("%x", rand.Uint64())
}

// List returns the tenant's documents, newest-updated first (≤200).
func (s *DocumentStore) List(ctx context.Context, companyID string) ([]DocumentPayload, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, company_id, title, created_by, conversation_id, created_at, updated_at
		  FROM documents
		 WHERE company_id = $1
		 ORDER BY updated_at DESC
		 LIMIT 200`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DocumentPayload, 0)
	for rows.Next() {
		var p DocumentPayload
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&p.ID, new(string), &p.Title, &p.CreatedBy, &p.ConversationID, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		p.CreatedAt = createdAt.Format(time.RFC3339)
		p.UpdatedAt = updatedAt.Format(time.RFC3339)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Create inserts a new document; conversationId (optional) must belong
// to the tenant or ErrConversationNotFound. Returns the payload.
func (s *DocumentStore) Create(ctx context.Context, companyID, userID, title string, conversationID *string) (*DocumentPayload, error) {
	if strings.TrimSpace(title) == "" {
		title = "Untitled"
	}
	title = strings.TrimSpace(title)
	if len(title) > 200 {
		title = title[:200]
	}
	var convID *string
	if conversationID != nil && *conversationID != "" {
		var one int
		if err := s.Pool.QueryRow(ctx,
			`SELECT 1 FROM conversations WHERE id = $1 AND company_id = $2 LIMIT 1`,
			*conversationID, companyID).Scan(&one); err != nil {
			return nil, ErrConversationNotFound
		}
		convID = conversationID
	}
	id := fmt.Sprintf("doc_%s", shortHex())
	if _, err := s.Pool.Exec(ctx, `
		INSERT INTO documents (id, company_id, title, created_by, conversation_id)
		VALUES ($1, $2, $3, $4, $5)`,
		id, companyID, title, userID, convID); err != nil {
		return nil, err
	}
	var createdAt, updatedAt time.Time
	if err := s.Pool.QueryRow(ctx,
		`SELECT created_at, updated_at FROM documents WHERE id = $1`, id).Scan(&createdAt, &updatedAt); err != nil {
		return nil, err
	}
	return &DocumentPayload{
		ID: id, Title: title, CreatedBy: userID, ConversationID: convID,
		CreatedAt: createdAt.Format(time.RFC3339), UpdatedAt: updatedAt.Format(time.RFC3339),
	}, nil
}

// ErrDocumentNotFound is intentionally opaque for missing/cross-tenant rows.
var ErrDocumentNotFound = fmt.Errorf("not found")

// Get returns one tenant-scoped document.
func (s *DocumentStore) Get(ctx context.Context, companyID, id string) (*DocumentPayload, error) {
	var p DocumentPayload
	var createdAt, updatedAt time.Time
	if err := s.Pool.QueryRow(ctx, `
		SELECT id, title, created_by, conversation_id, created_at, updated_at
		  FROM documents WHERE id = $1 AND company_id = $2`, id, companyID).
		Scan(&p.ID, &p.Title, &p.CreatedBy, &p.ConversationID, &createdAt, &updatedAt); err != nil {
		return nil, ErrDocumentNotFound
	}
	p.CreatedAt = createdAt.Format(time.RFC3339)
	p.UpdatedAt = updatedAt.Format(time.RFC3339)
	return &p, nil
}

// UpdateTitle changes a document title (≤200, non-empty).
func (s *DocumentStore) UpdateTitle(ctx context.Context, companyID, id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return fmt.Errorf("title required")
	}
	if len(title) > 200 {
		title = title[:200]
	}
	ct, err := s.Pool.Exec(ctx, `
		UPDATE documents SET title = $1, updated_at = NOW()
		 WHERE id = $2 AND company_id = $3`, title, id, companyID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrDocumentNotFound
	}
	return nil
}

// Delete removes a document after caller authorization has been checked.
func (s *DocumentStore) Delete(ctx context.Context, companyID, id string) error {
	ct, err := s.Pool.Exec(ctx, `DELETE FROM documents WHERE id = $1 AND company_id = $2`, id, companyID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrDocumentNotFound
	}
	return nil
}
