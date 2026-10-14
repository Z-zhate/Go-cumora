/**
 * Import the history skill set from server-go/docker/skills-cache into cgpool's
 * `agent_workspace` table so pod agents running the OpenAI/Responses engine
 * (turn.ts → runtime.loadSkillsIndex) can see it. Mirror-side visibility
 * (claude/codex) comes from the pod image; this is the DB-side path.
 *
 * Usage: node scripts/import-history-skill.mjs <agentId> <companyId>
 *   e.g. node scripts/import-history-skill.mjs shijian co-298fc111585c
 *
 * Imports EVERY directory named `history-*` (history-trend-writer, history-topic-tone
 * and history-narrative — the tone/title spec and the narrative/layout spec the former
 * defers to, so all three must ship together). Every file under each skill dir is
 * imported, not
 * just SKILL.md, so scripts and references resolve from the agent's workspace.
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { Client } from 'pg'

const SKILL_PREFIX = 'history-'
const CACHE_DIR = join(import.meta.dirname, '..', 'server-go', 'docker', 'skills-cache')

const [agentId, companyId] = process.argv.slice(2)
if (!agentId || !companyId) {
  console.error('usage: node scripts/import-history-skill.mjs <agentId> <companyId>')
  process.exit(1)
}

const dsn = process.env.MIGRATE_DATABASE_URL
  || 'postgres://postgres:postgres@127.0.0.1:5432/cgpool?sslmode=disable'

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else out.push(full)
  }
  return out
}

const skillNames = readdirSync(CACHE_DIR)
  .filter((n) => n.startsWith(SKILL_PREFIX) && statSync(join(CACHE_DIR, n)).isDirectory())
  .sort()
if (skillNames.length === 0) {
  console.error(`no ${SKILL_PREFIX}* skill dirs under ${CACHE_DIR}`)
  process.exit(1)
}

const client = new Client({ connectionString: dsn })
await client.connect()

let imported = 0
const perSkill = {}
for (const skillName of skillNames) {
  const dir = join(CACHE_DIR, skillName)
  const files = walk(dir).sort()
  // A skill without SKILL.md would be invisible to loadSkillsIndex — fail loud.
  if (!files.some((f) => relative(dir, f) === 'SKILL.md')) {
    console.error(`${skillName}: no SKILL.md — refusing to import a skill the index can't see`)
    process.exit(1)
  }
  perSkill[skillName] = files.length
  for (const file of files) {
    const path = `skills/${skillName}/${relative(dir, file)}`
    const body = readFileSync(file, 'utf8')
    await client.query(
      `INSERT INTO agent_workspace (agent_id, path, body, company_id, updated_at)
       VALUES ($1, $2, $3, $4, NOW())
       ON CONFLICT (agent_id, path) DO UPDATE SET body = EXCLUDED.body, updated_at = NOW()`,
      [agentId, path, body, companyId],
    )
    imported++
  }
}

const { rows } = await client.query(
  `SELECT path FROM agent_workspace
    WHERE agent_id = $1 AND company_id = $2 AND path LIKE $3
    ORDER BY path`,
  [agentId, companyId, `skills/${SKILL_PREFIX}%`],
)
console.log(JSON.stringify({ agentId, companyId, imported, perSkill, rows: rows.map((r) => r.path) }, null, 2))
await client.end()
