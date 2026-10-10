#!/usr/bin/env node
/**
 * Provision 运营公关小组 — the group conversation + the two daily recurring
 * agent_tasks that make the team actually run.
 *
 * Usage: node scripts/provision-pr-team.mjs [companyId]
 *   node scripts/provision-pr-team.mjs                    # co-298fc111585c
 *   node scripts/provision-pr-team.mjs co-xxxxxxxx
 *
 * Idempotent (safe to re-run):
 *   1. group conversation titled 运营公关小组 with owner + luzhiyuan + yanjin + agent-62f6
 *   2. two active recurring calendar_events (agent_task) landing in that group
 *
 * Why a script and not the CLI: `cgpool calendar create` has no `--every`, so a
 * *recurring* event cannot be created from the CLI at all. The Go dispatcher
 * honours recurrence whenever the row carries one, so we write the row directly
 * (same shape as POST /api/calendar/events would produce) and let the dispatcher
 * pick it up.
 *
 * Changing the prompt later: the REST surface only exposes GET/DELETE on a
 * calendar item, so edits go through SQL on calendar_events.agent_prompt.
 */
import { randomBytes } from 'node:crypto'
import pg from 'pg'

const COMPANY = process.argv[2] || 'co-298fc111585c'

const DSN = process.env.MIGRATE_DATABASE_URL
  || 'postgres://postgres:postgres@127.0.0.1:5432/cgpool?sslmode=disable'

const GROUP_TITLE = '运营公关小组'
const GROUP_TOPIC = '每日舆情巡检 · 危机应对 · 合规复核 · 热榜历史映射'
const MEMBERS = ['luzhiyuan', 'yanjin', 'agent-62f6'] // owner is appended at create time

// Recurring daily agent_tasks. `at` is local wall-clock time in the company's
// timezone (+08:00 here); the dispatcher computes the next occurrence from
// start_at + recurrence and stamps last_fired_at.
const SCHEDULE = [
  {
    title: '每日舆情巡检与报告',
    assignee: 'luzhiyuan',
    at: '08:30',
    description: '运营公关小组 · 陆知远每日例行',
    prompt: `每日舆情巡检与报告。步骤：
1) 先跑 bash /workspace/skills/pr-opinion-monitor/scripts/patrol.sh 巡查所有监测任务——auto_tracking 为 false 的任务提示用户去开启（不要自己改）；run-status 里 login_status 是 blocked/error/cookie_expired 的单独点出来。
2) 读已有数据（/monitoring/data、/vector/hybrid-search、/vector/topics）、待处理预警（/alerts?status=pending）与大盘（/dashboard/*），按 pr-opinion-monitor 的 references/opinion-grading.md 落 S1–S4。
3) 高危项（sentiment=negative 且 riskLevel 偏高 且 confidence>=0.7）在群里预警，并开复核卡指派 yanjin。
4) 出当日报告：先查 GET /reports 有没有现成 ready 的；没有才生成；拿到 409 就从 body 的 detail.existing_id 拉已有报告；轮询几次仍 running 就先干别的，failed 或久等不来才走兜底自撰。按三路交付（cgpool 文档 / .docx 附件 / 群内摘要 ≤200 字）。
纪律：默认不要调用 start（任务靠 auto_tracking 自己跑）；写操作前先查 /monitoring/tasks/quota；数据不足就如实说「数据不足，本节留空」，不得编造。`,
  },
  {
    title: '每日热搜与历史映射',
    assignee: 'agent-62f6',
    at: '09:00',
    description: '运营公关小组 · 史鉴每日例行',
    prompt: '执行 history-trend-writer：取最新热搜，映射可写的历史选题，产出当天的发文建议，发到本群。',
  },
]

const hex = (n) => randomBytes(n).toString('hex')

const client = new pg.Client({ connectionString: DSN })
await client.connect()

// 1) group conversation -------------------------------------------------------
const { rows: ownerRows } = await client.query(
  `SELECT owner_user_id FROM companies WHERE id = $1`, [COMPANY],
)
const ownerId = ownerRows[0]?.owner_user_id
if (!ownerId) {
  console.error(`company ${COMPANY} has no owner_user_id`)
  process.exit(1)
}
// The REST create always includes the caller; we do the same so the group is
// never left without a human.
const members = [ownerId, ...MEMBERS]

let groupId
const { rows: existingGroup } = await client.query(
  `SELECT id FROM conversations
    WHERE company_id = $1 AND kind = 'group' AND title = $2
    ORDER BY created_at LIMIT 1`,
  [COMPANY, GROUP_TITLE],
)
if (existingGroup.length > 0) {
  groupId = existingGroup[0].id
  // Add anyone missing rather than recreating the group (a recreate would drop
  // its message history).
  await client.query(
    `UPDATE conversations
        SET members = (
              SELECT jsonb_agg(DISTINCT m) FROM jsonb_array_elements_text(members || $2::jsonb) AS m
            ),
            topic = COALESCE(topic, $3),
            updated_at = NOW()
      WHERE id = $1`,
    [groupId, JSON.stringify(members), GROUP_TOPIC],
  )
} else {
  groupId = `g-${hex(6)}`
  await client.query(
    `INSERT INTO conversations (id, kind, title, topic, members, pinned, tag, company_id)
     VALUES ($1, 'group', $2, $3, $4::jsonb, FALSE, NULL, $5)`,
    [groupId, GROUP_TITLE, GROUP_TOPIC, JSON.stringify(members), COMPANY],
  )
  await client.query(
    `INSERT INTO conversation_counters (conversation_id, next_sequence)
     VALUES ($1, 1) ON CONFLICT (conversation_id) DO NOTHING`,
    [groupId],
  )
}

// 2) recurring agent_tasks ----------------------------------------------------
// start_at is "today at HH:MM +08:00" (or tomorrow if that time already passed,
// so the first fire is in the future and the dispatcher doesn't treat the
// occurrence as overdue catch-up).
const created = []
for (const job of SCHEDULE) {
  const { rows: existing } = await client.query(
    `SELECT id, status, recurrence FROM calendar_events
      WHERE company_id = $1 AND assignee_id = $2 AND title = $3
      ORDER BY created_at LIMIT 1`,
    [COMPANY, job.assignee, job.title],
  )
  if (existing.length > 0) {
    // Keep the row, refresh the parts that must track the repo: prompt, target,
    // recurrence. status is left alone so an operator's cancel sticks.
    await client.query(
      `UPDATE calendar_events
          SET agent_prompt = $2, target_conversation_id = $3, description = $4,
              recurrence = $5::jsonb, updated_at = NOW()
        WHERE id = $1`,
      [existing[0].id, job.prompt, groupId, job.description,
        JSON.stringify({ freq: 'daily', interval: 1 })],
    )
    created.push({ id: existing[0].id, title: job.title, action: 'updated', status: existing[0].status })
    continue
  }
  const id = `ce-${hex(8)}-${hex(2)}`
  await client.query(
    `INSERT INTO calendar_events
       (id, company_id, created_by, kind, title, description, assignee_id,
        target_conversation_id, agent_prompt, start_at, all_day, recurrence,
        status, is_private, updated_at)
     VALUES ($1,$2,$3,'agent_task',$4,$5,$6,$7,$8,$9,FALSE,$10::jsonb,'active',FALSE,NOW())`,
    [id, COMPANY, ownerId, job.title, job.description, job.assignee, groupId,
      job.prompt, startAtFor(job.at), JSON.stringify({ freq: 'daily', interval: 1 })],
  )
  created.push({ id, title: job.title, action: 'created', status: 'active' })
}

/** Today at HH:MM in +08:00; rolls to tomorrow if that moment already passed. */
function startAtFor(hhmm) {
  const now = new Date()
  // Compute "now" as +08:00 wall clock without pulling in a tz library: the
  // company is CN-only (see agent-computer.Dockerfile's TZ=Asia/Shanghai).
  const cn = new Date(now.getTime() + 8 * 3600_000)
  let day = cn.toISOString().slice(0, 10)
  let candidate = new Date(`${day}T${hhmm}:00+08:00`)
  if (candidate.getTime() <= now.getTime()) {
    day = new Date(cn.getTime() + 24 * 3600_000).toISOString().slice(0, 10)
    candidate = new Date(`${day}T${hhmm}:00+08:00`)
  }
  return candidate.toISOString()
}

console.log(JSON.stringify({
  companyId: COMPANY,
  group: { id: groupId, title: GROUP_TITLE, members, topic: GROUP_TOPIC },
  schedule: created,
  nextFires: created.map((c) => ({ title: c.title })),
}, null, 2))

await client.end()
