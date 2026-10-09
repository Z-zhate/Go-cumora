#!/usr/bin/env node
/**
 * Provision 陆知远 — the public-opinion / PR agent.
 *
 * Usage: node scripts/provision-pr-agent.mjs [agentId] [companyId]
 *   node scripts/provision-pr-agent.mjs                          # luzhiyuan @ co-298fc111585c
 *   node scripts/provision-pr-agent.mjs luzhiyuan co-298fc111585c
 *
 * Four idempotent steps (safe to re-run):
 *   1. upsert the participants row (persona / bio / tools / engine=codex)
 *   2. import every pr-* skill from server-go/docker/skills-cache into
 *      agent_workspace (the DB-side visibility path)
 *   3. open the owner ↔ agent direct conversation (if the company has an owner)
 *   4. append the agent to #all-hands + post the system join message + broadcast
 *      over Redis (best-effort: DB is the source of truth)
 *
 * NOTE: mirror-side (codex) skill visibility comes from the pod image, not this
 * table — rebuild the agent image after adding skills:
 *   bash server/docker/build-agent-image.sh
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { randomBytes } from 'node:crypto'
import pg from 'pg'
import Redis from 'ioredis'

const AGENT_ID = process.argv[2] || 'luzhiyuan'
const COMPANY = process.argv[3] || 'co-298fc111585c'

const DSN = process.env.MIGRATE_DATABASE_URL
  || 'postgres://postgres:postgres@127.0.0.1:5432/cgpool?sslmode=disable'
const REDIS_URL = process.env.REDIS_URL || 'redis://localhost:6380'

const REPO = join(import.meta.dirname, '..')
const CACHE_DIR = join(REPO, 'server-go', 'docker', 'skills-cache')
const SKILL_PREFIX = 'pr-'
const PERSONA_FILE = join(import.meta.dirname, 'pr-agent-persona.md')

const NAME = '陆知远'
const ROLE = '舆情与公关顾问'
const BIO = '舆情与公关顾问。先给事件分级，再给能落地的口径与时间表；不写空话，反对"先拖一拖"。'
  + '对老板直说，替团队挡雷。默认走 pr-* 三个技能（舆情监测 / 危机应对 / 宣传与发言），mock 数据通路。'
const TOOLS = ['bash']
const AVATAR_BG = 'linear-gradient(135deg, #2F6F8F, #1B3B54)'
const INITIAL = '陆'

const hex = (bytes) => randomBytes(bytes).toString('hex')

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else out.push(full)
  }
  return out
}

// ---------------------------------------------------------------- step 2 data

const skillNames = readdirSync(CACHE_DIR)
  .filter((n) => n.startsWith(SKILL_PREFIX) && statSync(join(CACHE_DIR, n)).isDirectory())
  .sort()
if (skillNames.length === 0) {
  console.error(`no ${SKILL_PREFIX}* skill dirs under ${CACHE_DIR}`)
  process.exit(1)
}

const skillFiles = []
const perSkill = {}
for (const skillName of skillNames) {
  const dir = join(CACHE_DIR, skillName)
  const files = walk(dir).sort()
  // A skill without SKILL.md is invisible to loadSkillsIndex — fail loud rather
  // than import something the agent can never discover.
  if (!files.some((f) => relative(dir, f) === 'SKILL.md')) {
    console.error(`${skillName}: no SKILL.md — refusing to import a skill the index can't see`)
    process.exit(1)
  }
  perSkill[skillName] = files.length
  for (const file of files) {
    skillFiles.push({
      path: `skills/${skillName}/${relative(dir, file)}`,
      body: readFileSync(file, 'utf8'),
    })
  }
}

const PERSONA = readFileSync(PERSONA_FILE, 'utf8')

// ---------------------------------------------------------------- provision

const client = new pg.Client({ connectionString: DSN })
await client.connect()

// 1) persona upsert -----------------------------------------------------------
await client.query(
  `INSERT INTO participants
     (id, company_id, kind, name, role, initial, avatar_bg, status, bio, tools, system_prompt, engine)
   VALUES ($1,$2,'agent',$3,$4,$5,$6,'avail',$7,$8::jsonb,$9,'codex')
   ON CONFLICT (id, company_id) DO UPDATE SET
     name=EXCLUDED.name, role=EXCLUDED.role, initial=EXCLUDED.initial,
     avatar_bg=EXCLUDED.avatar_bg, bio=EXCLUDED.bio, tools=EXCLUDED.tools,
     system_prompt=EXCLUDED.system_prompt, engine=EXCLUDED.engine, departed_at=NULL`,
  [AGENT_ID, COMPANY, NAME, ROLE, INITIAL, AVATAR_BG, BIO, JSON.stringify(TOOLS), PERSONA],
)

// 2) skill import -------------------------------------------------------------
let imported = 0
for (const f of skillFiles) {
  await client.query(
    `INSERT INTO agent_workspace (agent_id, path, body, company_id, updated_at)
     VALUES ($1, $2, $3, $4, NOW())
     ON CONFLICT (agent_id, path) DO UPDATE SET
       body = EXCLUDED.body, company_id = EXCLUDED.company_id, updated_at = NOW()`,
    [AGENT_ID, f.path, f.body, COMPANY],
  )
  imported++
}

// 3) owner ↔ agent direct -----------------------------------------------------
let directId = null
const { rows: ownerRows } = await client.query(
  `SELECT owner_user_id FROM companies WHERE id = $1`, [COMPANY],
)
const ownerId = ownerRows[0]?.owner_user_id || null

if (!ownerId) {
  console.warn(`[warn] company ${COMPANY} has no owner_user_id — skipping direct conversation`)
} else {
  const { rows: existing } = await client.query(
    `SELECT id FROM conversations
      WHERE company_id = $1 AND kind = 'direct'
        AND members @> to_jsonb(ARRAY[$2::text, $3::text])
        AND jsonb_array_length(members) = 2
      LIMIT 1`,
    [COMPANY, ownerId, AGENT_ID],
  )
  if (existing.length > 0) {
    directId = existing[0].id
  } else {
    directId = `direct-${AGENT_ID}-${hex(3)}`
    const members = JSON.stringify([ownerId, AGENT_ID])
    await client.query(
      `INSERT INTO conversations (id, kind, title, subtitle, members, pinned, tag, company_id)
       VALUES ($1, 'direct', $2, NULL, $3::jsonb, FALSE, NULL, $4)
       ON CONFLICT (id) DO NOTHING`,
      [directId, NAME, members, COMPANY],
    )
    await client.query(
      `INSERT INTO conversation_counters (conversation_id, next_sequence)
       VALUES ($1, 1) ON CONFLICT (conversation_id) DO NOTHING`,
      [directId],
    )
  }
}

// 4) join #all-hands ----------------------------------------------------------
// members is the legacy projection source: the trigger
// conversations_sync_legacy_members_projection maintains conversation_members,
// so we update conversations.members rather than writing that table directly.
let joinedAllHands = false
let convID = null
const { rows: allHands } = await client.query(
  `SELECT all_hands_conversation_id FROM companies WHERE id = $1`, [COMPANY],
)
convID = allHands[0]?.all_hands_conversation_id || null

let redis = null
const publish = async (channel, payload) => {
  if (!redis) return
  try {
    await redis.publish(channel, JSON.stringify(payload))
  } catch (err) {
    console.warn(`[warn] redis publish ${channel} failed: ${err.message}`)
  }
}

if (!convID) {
  console.warn(`[warn] company ${COMPANY} has no all_hands_conversation_id — skipping #all-hands join`)
} else {
  const { rowCount } = await client.query(
    `UPDATE conversations
        SET members = members || to_jsonb(ARRAY[$2::text]), updated_at = NOW()
      WHERE id = $1 AND NOT (members @> to_jsonb(ARRAY[$2::text]))`,
    [convID, AGENT_ID],
  )
  if (rowCount > 0) {
    joinedAllHands = true
    const { rows: seqRows } = await client.query(
      `INSERT INTO conversation_counters (conversation_id, next_sequence)
       VALUES ($1, 2)
       ON CONFLICT (conversation_id)
         DO UPDATE SET next_sequence = conversation_counters.next_sequence + 1
       RETURNING next_sequence - 1 AS seq`,
      [convID],
    )
    const seq = seqRows[0].seq
    const messageId = `m-${hex(6)}`
    const body = JSON.stringify({ kind: 'joined', participantId: AGENT_ID })
    await client.query(
      `INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
       VALUES ($1, $2, $3, 'system', $4, $5, $6)`,
      [messageId, convID, AGENT_ID, body, seq, COMPANY],
    )

    try {
      redis = new Redis(REDIS_URL, { lazyConnect: true, maxRetriesPerRequest: 1 })
      await redis.connect()
    } catch (err) {
      console.warn(`[warn] redis unavailable (${err.message}) — DB state is still correct`)
      redis = null
    }

    await publish('cgpool:msg.new', {
      type: 'message.new', conversationId: convID, companyId: COMPANY,
      message: {
        id: messageId, conversationId: convID, authorId: AGENT_ID,
        kind: 'system', body, sequence: seq,
      },
    })
    await publish('cgpool:status', {
      type: 'participants.added', companyId: COMPANY, conversationId: convID,
      participant: {
        id: AGENT_ID, name: NAME, role: ROLE, initial: INITIAL,
        avatarBg: AVATAR_BG, avatarUrl: null, status: 'avail',
      },
    })
  }
}

const { rows: pathRows } = await client.query(
  `SELECT path FROM agent_workspace
    WHERE agent_id = $1 AND company_id = $2 AND path LIKE $3
    ORDER BY path`,
  [AGENT_ID, COMPANY, `skills/${SKILL_PREFIX}%`],
)

console.log(JSON.stringify({
  agentId: AGENT_ID,
  companyId: COMPANY,
  persona: 'upserted',
  imported,
  perSkill,
  direct: directId,
  joinedAllHands,
  rows: pathRows.map((r) => r.path),
}, null, 2))

if (redis) await redis.quit()
await client.end()
