package document

import (
	"context"
	"fmt"

	"github.com/Deln0r/ygo"
)

// Schema mirrors the exact DDL of migrate.ts for the collaboration
// tables (plus a minimal `documents` row so FK constraints hold).
// The real schema also references conversations(id) — omitted here;
// the PoC database only needs the document-collaboration surface.
const schemaDDL = `
CREATE TABLE IF NOT EXISTS documents (
  id              TEXT PRIMARY KEY,
  company_id      TEXT NOT NULL,
  title           TEXT NOT NULL DEFAULT 'Untitled',
  created_by      TEXT NOT NULL,
  created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
  updated_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS document_updates (
  id            BIGSERIAL PRIMARY KEY,
  document_id   TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
  author_id     TEXT NOT NULL,
  update_bytes  BYTEA NOT NULL,
  created_at    TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_document_updates_doc
  ON document_updates(document_id, id ASC);
CREATE TABLE IF NOT EXISTS document_snapshots (
  document_id          TEXT PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
  state_bytes          BYTEA NOT NULL,
  snapshot_at_update_id BIGINT NOT NULL DEFAULT 0,
  updated_at           TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
`

// EnsureSchema creates the collaboration tables (idempotent, matching
// migrate.ts's IF NOT EXISTS semantics).
func (m *Manager) EnsureSchema(ctx context.Context) error {
	if _, err := m.pool.Exec(ctx, schemaDDL); err != nil {
		return fmt.Errorf("document: ensure schema: %w", err)
	}
	return nil
}

// EnsureDocument inserts the parent row if absent (mirrors the app flow
// where a documents row exists before any update can reference it).
func (m *Manager) EnsureDocument(ctx context.Context, documentID, companyID, createdBy string) error {
	_, err := m.pool.Exec(ctx, `
		INSERT INTO documents (id, company_id, created_by)
		VALUES ($1, $2, $3)
		ON CONFLICT (id) DO NOTHING`,
		documentID, companyID, createdBy)
	if err != nil {
		return fmt.Errorf("document: ensure document: %w", err)
	}
	return nil
}

// hydrate cold-loads a room: snapshot state + tail updates after the
// snapshot boundary, applied with a hydration origin (no persistence,
// no fan-out). Same order as rooms.ts hydrateDoc.
func (m *Manager) hydrate(ctx context.Context, room *Room, doc *ygo.Doc) error {
	snap, err := m.loadSnapshot(ctx, room.DocumentID)
	if err != nil {
		return err
	}
	if snap.state != nil {
		if err := ygo.ApplyUpdate(doc, snap.state); err != nil {
			return fmt.Errorf("document: apply snapshot: %w", err)
		}
	}
	tail, err := m.loadUpdatesAfter(ctx, room.DocumentID, snap.lastIncluded)
	if err != nil {
		return err
	}
	for _, u := range tail {
		if err := ygo.ApplyUpdate(doc, u.bytes); err != nil {
			return fmt.Errorf("document: replay tail update id=%d: %w", u.id, err)
		}
	}
	room.doc = doc
	return nil
}

type snapshotRow struct {
	state       []byte
	lastIncluded uint64
}

func (m *Manager) loadSnapshot(ctx context.Context, documentID string) (snapshotRow, error) {
	var state []byte
	var at uint64
	err := m.pool.QueryRow(ctx,
		`SELECT state_bytes, snapshot_at_update_id FROM document_snapshots WHERE document_id = $1`,
		documentID).Scan(&state, &at)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return snapshotRow{}, nil
		}
		return snapshotRow{}, fmt.Errorf("document: load snapshot: %w", err)
	}
	return snapshotRow{state: state, lastIncluded: at}, nil
}

type updateRow struct {
	id    uint64
	bytes []byte
}

func (m *Manager) loadUpdatesAfter(ctx context.Context, documentID string, afterID uint64) ([]updateRow, error) {
	rows, err := m.pool.Query(ctx,
		`SELECT id, update_bytes FROM document_updates
		  WHERE document_id = $1 AND id > $2 ORDER BY id ASC`,
		documentID, afterID)
	if err != nil {
		return nil, fmt.Errorf("document: load updates: %w", err)
	}
	defer rows.Close()
	var out []updateRow
	for rows.Next() {
		var r updateRow
		if err := rows.Scan(&r.id, &r.bytes); err != nil {
			return nil, fmt.Errorf("document: scan update: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// persistUpdate appends one update event to the log and bumps the parent
// document's updated_at (list ordering, best-effort).
func (m *Manager) persistUpdate(ctx context.Context, room *Room, authorID string, update []byte) error {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`INSERT INTO document_updates (document_id, author_id, update_bytes) VALUES ($1, $2, $3)`,
		room.DocumentID, authorID, update); err != nil {
		return fmt.Errorf("document: insert update: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE documents SET updated_at = NOW() WHERE id = $1`, room.DocumentID); err != nil {
		return fmt.Errorf("document: bump updated_at: %w", err)
	}
	return tx.Commit(ctx)
}

// maybeCompact snapshots the current state and trims the log once
// COMPACT_AFTER_UPDATES updates have accumulated since the last
// snapshot. Snapshot + trim run in one transaction so a crash can never
// leave state ahead of the trim boundary (or vice versa).
func (m *Manager) maybeCompact(ctx context.Context, room *Room) {
	room.mu.Lock()
	room.updatesSinceSnapshot++
	if room.updatesSinceSnapshot < m.compactAfter {
		room.mu.Unlock()
		return
	}
	room.updatesSinceSnapshot = 0
	doc := room.doc
	room.mu.Unlock()

	state := ygo.EncodeStateAsUpdate(doc)
	var maxID uint64
	if err := m.pool.QueryRow(ctx,
		`SELECT COALESCE(MAX(id), 0) FROM document_updates WHERE document_id = $1`,
		room.DocumentID).Scan(&maxID); err != nil {
		return
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO document_snapshots (document_id, state_bytes, snapshot_at_update_id, updated_at)
		VALUES ($1, $2, $3, NOW())
		ON CONFLICT (document_id)
		  DO UPDATE SET state_bytes = EXCLUDED.state_bytes,
		                snapshot_at_update_id = EXCLUDED.snapshot_at_update_id,
		                updated_at = NOW()`,
		room.DocumentID, state, maxID); err != nil {
		return
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM document_updates WHERE document_id = $1 AND id <= $2`,
		room.DocumentID, maxID); err != nil {
		return
	}
	_ = tx.Commit(ctx)
}
