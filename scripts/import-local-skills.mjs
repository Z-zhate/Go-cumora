/**
 * Import the local Claude skills (~/.claude/skills/<name>/SKILL.md) into the
 * cgpool agent_workspace table so pod agents running the OpenAI/codex engine
 * (turn.ts → runtime.loadSkillsIndex) can see them.
 *
 * Usage: node scripts/import-local-skills.mjs [agentId ...]
 * Default agents: the four zy-workspace agents.
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { Client } from 'pg'

const COMPANY = 'co-298fc111585c'
const AGENTS = process.argv.slice(2).length > 0
  ? process.argv.slice(2)
  : ['atlas-f62e', 'bram-bcfb', 'iris-1720', 'nova-d19a']

const skillsDir = join(process.env.HOME, '.claude', 'skills')
const dirs = readdirSync(skillsDir)
  .filter((name) => {
    try { return statSync(join(skillsDir, name)).isDirectory() } catch { return false }
  })

const client = new Client({ connectionString: 'postgres://postgres:postgres@127.0.0.1:5432/cgpool' })
await client.connect()

let imported = 0
let skipped = 0
for (const dir of dirs) {
  const file = join(skillsDir, dir, 'SKILL.md')
  let body
  try {
    body = readFileSync(file, 'utf8')
  } catch {
    skipped++
    continue
  }
  const path = `skills/${dir}/SKILL.md`
  for (const agentId of AGENTS) {
    await client.query(
      `INSERT INTO agent_workspace (agent_id, path, body, company_id, updated_at)
       VALUES ($1, $2, $3, $4, NOW())
       ON CONFLICT (agent_id, path) DO UPDATE SET body = EXCLUDED.body, updated_at = NOW()`,
      [agentId, path, body, COMPANY],
    )
    imported++
  }
}

const { rows } = await client.query(
  `SELECT agent_id, count(*) FROM agent_workspace WHERE path LIKE 'skills/%/SKILL.md' GROUP BY agent_id`,
)
console.log(JSON.stringify({ dirs: dirs.length, imported, skipped, perAgent: rows }, null, 2))
await client.end()
