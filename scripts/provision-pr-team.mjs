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
 *   3. the 运营公关 board's terminal column renamed to the literal 'Done' (the
 *      platform's only "card finished" signal — agenda.go LoadAgendaCards)
 *   4. the group's static charter written to convening_info (right pane +
 *      `cgpool convening`); the live ledger is the board in step 3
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
    description: '运营公关小组 · 陆知远每日例行（步进：本事件只做第 1 步）',
    prompt: `每日舆情巡检 —— **只做第 1 步：巡查**。

执行 bash /workspace/skills/pr-opinion-monitor/scripts/patrol.sh，并对有异常的任务看 run-status 的 platform_status[].login_status，再查一次 GET /monitoring/tasks/quota。

然后**发一条 ≤200 字的群消息就结束本轮**，内容只有三件：
1) 停止自动追踪的任务（auto_tracking=false）——**提示用户去开启，不要自己改**；没有就说"全部正常在跑"；
2) 平台登录态异常（blocked / error / cookie_expired）——单独点出来，说明那是平台侧要补 Cookie；没有就说没有；
3) 剩余额度。

结尾**必须**问一句：「要现在进第 2 步（取数 + 落级）吗？」

**本轮不要做**：不要取数、不要落级、不要出报告、不要交付、不要开卡。那些是第 2–4 步，等用户说继续再做。
这是硬纪律：一步一个 turn，用户要在中间插话改方向。`,
  },
  {
    title: '每日热搜与历史映射',
    assignee: 'agent-62f6',
    at: '09:00',
    description: '运营公关小组 · 史鉴每日例行（步进：本事件只做第 1 步）',
    prompt: `执行 history-trend-writer —— **只做第 1 步：取热搜**。

取最新热搜，把候选列出来（来源 + 标题 + 排名即可），然后**发一条群消息就结束本轮**，结尾问一句「要现在进第 2 步（映射历史选题）吗？」

**本轮不要做**：不要映射历史选题、不要写提案、不要出文档——那些等用户说继续。一步一个 turn。`,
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

// 3) board completion signal --------------------------------------------------
// The platform's *only* "card is finished" predicate is the literal column
// title 'Done' (agenda.go LoadAgendaCards: `col.title <> 'Done'`). This board
// was built with Chinese column names, so any card assigned to an agent stayed
// in that agent's agenda forever (rendered as "unfinished", capped at 10).
// Rename the terminal column back to 'Done' and document the convention.
// Only 'Done' is special-cased in the tree; 待预警 / 待合规复核 are free-form.
const BOARD_TITLE = '运营公关'
const BOARD_DONE_ALIASES = ['已放行'] // any older name for the terminal column
const BOARD_DESCRIPTION =
  '运营公关看板。列名 Done 是平台约定：agenda 用它判定卡片已完成，勿改名。Done = 已放行 / 已处理。'
const { rows: boards } = await client.query(
  `SELECT id FROM boards WHERE company_id = $1 AND title = $2 ORDER BY created_at LIMIT 1`,
  [COMPANY, BOARD_TITLE],
)
let boardId = null
if (boards.length > 0) {
  boardId = boards[0].id
  // Idempotent: skip if a 'Done' column already exists, so a replay (or an
  // operator who renamed it) can't produce two.
  await client.query(
    `UPDATE board_columns SET title = 'Done'
      WHERE board_id = $1
        AND title = ANY($2::text[])
        AND NOT EXISTS (
          SELECT 1 FROM board_columns c2 WHERE c2.board_id = $1 AND c2.title = 'Done'
        )`,
    [boardId, BOARD_DONE_ALIASES],
  )
  await client.query(
    `UPDATE boards SET description = $2, updated_at = NOW() WHERE id = $1`,
    [boardId, BOARD_DESCRIPTION],
  )
}

// 4) group charter (convening_info) -------------------------------------------
// convening_info is INSERT-only in the platform (the sole writer is
// climisc.go cliPullGroup, which hard-codes asks=[]); it backs the group's
// "why this group" right pane and `cgpool convening <convo_id>`. So it holds the
// group's *static* charter (who / why / trigger), NOT a live ledger — the live
// ledger is the board above (待预警 / 待合规复核 / Done + card ls/move/comment).
// Upsert on the conversation_id PK keeps the replay idempotent.
const CHARTER = {
  headline_lead: '运营公关小组',
  subhead: '每日舆情巡检 → 分级研判 → 对外口径 → 合规复核 的固定流水线；取舍在群里定调后再执行',
  who_and_why: [
    { pid: ownerId, reason: 'owner：最终定调与放行' },
    { pid: 'yanjin', reason: '对外文本合规判定 + 协调（轮次上限、分歧上报、台账维护）' },
    { pid: 'luzhiyuan', reason: '舆情取数与研判、危机口径起草' },
    { pid: 'agent-62f6', reason: '热搜→历史选题映射' },
  ],
  evidence: [
    '平台已内置 convene（一个问题→成员各发言一次→convene-decision 写决策）与 /runtime/agenda（开放卡片+临近事件+停滞会话），此前本组都没接',
    '本组此前无 convening_info、无 convene 记录、看板无 Done 列 → 协调全靠人临场',
  ],
  asks: [
    '对外回应范围：现场预约一条是否值得单独占对外窗口（现结论 S4 不对外；升级阈值见处置建议 v6 §3.4）',
    '客服问答口径的前置真值：现行适用人群 / 开放时段 / 南门入口与礼品馆归属——业务方提供前不得下发',
    '小红书源不可用期间的替代核查方式（人工 / 换源）与恢复责任人',
    'S2 高危两条（id 61570 / 61368）的对外口径尚未定',
  ],
  trigger: { kind: 'manual', reason: '分歧出现时由任一成员按【需要定调】格式上报，人在群里点起会' },
}
await client.query(
  `INSERT INTO convening_info
     (conversation_id, pulled_by_id, headline_lead, headline_tail, subhead,
      who_and_why, evidence, asks, trigger, reasoning, status, company_id)
   VALUES ($1,$2,$3,'',$4,$5::jsonb,$6::jsonb,$7::jsonb,$8::jsonb,'[]'::jsonb,'open',$9)
   ON CONFLICT (conversation_id) DO UPDATE SET
     pulled_by_id = EXCLUDED.pulled_by_id,
     headline_lead = EXCLUDED.headline_lead,
     headline_tail = EXCLUDED.headline_tail,
     subhead = EXCLUDED.subhead,
     who_and_why = EXCLUDED.who_and_why,
     evidence = EXCLUDED.evidence,
     asks = EXCLUDED.asks,
     trigger = EXCLUDED.trigger,
     reasoning = EXCLUDED.reasoning,
     status = EXCLUDED.status,
     company_id = EXCLUDED.company_id`,
  [groupId, ownerId, CHARTER.headline_lead.slice(0, 200), CHARTER.subhead,
    JSON.stringify(CHARTER.who_and_why), JSON.stringify(CHARTER.evidence),
    JSON.stringify(CHARTER.asks), JSON.stringify(CHARTER.trigger), COMPANY],
)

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
  board: { id: boardId, doneAliases: BOARD_DONE_ALIASES },
  charter: { conversationId: groupId, asks: CHARTER.asks.length, whoAndWhy: CHARTER.who_and_why.length },
  schedule: created,
  nextFires: created.map((c) => ({ title: c.title })),
}, null, 2))

await client.end()
