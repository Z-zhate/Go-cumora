// extract-migrate.mjs — surgical extraction of the schema DDL from
// server/src/db/migrate.ts into a goose migration, fully processed:
//
//   1. the main DDL const (61 tables + indexes)
//   2. the pgvector conditional DO block (best-effort)
//   3. the participants agent-id unique index
//   4. the three CONCURRENTLY indexes (need NO TRANSACTION)
//
// The output is goose-ready: `-- +goose NO TRANSACTION`, `-- +goose Up`,
// and every DO $$ block wrapped in StatementBegin/StatementEnd (goose's
// statement splitter cannot parse dollar-quoting otherwise).
//
// Explicitly NOT extracted (manual port items for existing-DB cutover,
// all no-ops on a fresh database): renameAgentIdCollisions (procedural
// data migration), schemaAlreadyCurrent probe, advisory lock wrapper.
//
// Usage: node extract-migrate.mjs <migrate.ts> <out.sql>
import { readFileSync, writeFileSync } from 'node:fs'

const [, , inFile, outFile] = process.argv
if (!inFile || !outFile) {
  console.error('usage: node extract-migrate.mjs <migrate.ts> <out.sql>')
  process.exit(1)
}
const src = readFileSync(inFile, 'utf8')

/** Returns text BETWEEN the anchors (anchors excluded). */
function between(from, to, start = 0) {
  const i = src.indexOf(from, start)
  if (i < 0) throw new Error(`anchor not found: ${from.slice(0, 40)}`)
  const j = src.indexOf(to, i + from.length)
  if (j < 0) throw new Error(`closing anchor not found: ${to.slice(0, 40)}`)
  return src.slice(i + from.length, j)
}

// 1. Main DDL const.
const ddl = between('const DDL = `', '\n`').trim()

// 2. pgvector conditional block (anchor is the statement start).
const pgv = 'DO $migrate$' + between('DO $migrate$', '$migrate$;') + '$migrate$;'

// 3. participants agent-id unique index (anchor is the statement start).
const uniq = 'CREATE UNIQUE INDEX IF NOT EXISTS participants_agent_id_unique' +
  between('CREATE UNIQUE INDEX IF NOT EXISTS participants_agent_id_unique', '`').trimEnd() + ';'

// 4. Three CONCURRENTLY indexes.
const concIdx = []
for (const name of ['idx_conversations_members_gin', 'idx_messages_author_created', 'idx_llm_calls_created_brin']) {
  const idx = src.indexOf(`name: '${name}'`)
  const createStart = src.indexOf('create: `', idx)
  const createEnd = src.indexOf('`', createStart + 'create: `'.length)
  concIdx.push(src.slice(createStart + 'create: `'.length, createEnd).trim())
}

const vectorBlock = `-- pgvector: best-effort, matching migrate.ts (the embedding column +
-- HNSW index are gated on the extension existing; a missing extension
-- must not fail the migration).
DO $$
BEGIN
  CREATE EXTENSION IF NOT EXISTS vector;
EXCEPTION WHEN OTHERS THEN
  RAISE NOTICE 'pgvector unavailable, embedding features degraded: %', SQLERRM;
END $$;`

const header = `-- Extracted from server/src/db/migrate.ts (idempotent boot DDL).
-- Goose owns versioning + cross-instance serialization; the source's
-- advisory lock / lock_timeout / retry wrapper is not needed here.
-- CONCURRENTLY index builds require running OUTSIDE a transaction, so
-- this file must use the NO TRANSACTION directive.
-- +goose NO TRANSACTION
-- +goose Up

`

// Wrap every DO $$ / DO $tag$ block in StatementBegin/End so goose's
// statement splitter handles dollar-quoting.
function wrapDollarBlocks(sql) {
  const out = []
  let rest = sql
  const re = /(DO\s+\$[^$]*\$)/g
  let last = 0
  let m
  while ((m = re.exec(rest))) {
    const open = m[1]
    const delim = open.slice(3) // "$$" or "$migrate$"
    // Search the slice AFTER the open delimiter: a non-global exec always
    // starts at 0, so scanning the full buffer would re-find an earlier
    // block's closing delimiter and loop forever.
    const closeRe = new RegExp(delim.replace(/\$/g, '\\$') + ';')
    const start = m.index + open.length
    const e = closeRe.exec(rest.slice(start))
    if (!e) {
      last = start
      continue
    }
    const closeEnd = start + e.index + e[0].length
    out.push(rest.slice(last, m.index))
    out.push('-- +goose StatementBegin\n' + rest.slice(m.index, closeEnd) + '\n-- +goose StatementEnd')
    last = closeEnd
    re.lastIndex = last
  }
  out.push(rest.slice(last))
  return out.join('')
}

const body = wrapDollarBlocks([vectorBlock, ddl, pgv, uniq, ...concIdx.map((c) => c + ';')].join('\n\n'))
writeFileSync(outFile, header + body + '\n')
console.log(`wrote ${Buffer.byteLength(body)} bytes of SQL to ${outFile}`)
