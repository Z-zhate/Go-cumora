#!/usr/bin/env node
/**
 * Provision 言謹 — 公关合规审核 agent。
 *
 * Usage: node scripts/provision-compliance-agent.mjs [agentId] [companyId]
 *   node scripts/provision-compliance-agent.mjs                       # yanjin @ co-298fc111585c
 *   node scripts/provision-compliance-agent.mjs yanjin co-298fc111585c
 *
 * Four idempotent steps (safe to re-run), same shape as provision-pr-agent.mjs:
 *   1. upsert the participants row (persona / bio / tools / engine=codex)
 *   2. import every pr-compliance-* skill from server-go/docker/skills-cache into
 *      agent_workspace (the DB-side visibility path)
 *   3. open the owner ↔ agent direct conversation (if the company has an owner)
 *   4. append the agent to #all-hands + post the system join message + broadcast
 *      over Redis (best-effort: DB is the source of truth)
 *
 * The persona lives INLINE here (not in a .md file) because exactly one agent
 * uses it — scripts/pr-agent-persona.md is 陆知远's dedicated file and keeping
 * a second single-use file around would just be one more thing to keep in sync.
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

const AGENT_ID = process.argv[2] || 'yanjin'
const COMPANY = process.argv[3] || 'co-298fc111585c'

const DSN = process.env.MIGRATE_DATABASE_URL
  || 'postgres://postgres:postgres@127.0.0.1:5432/cgpool?sslmode=disable'
const REDIS_URL = process.env.REDIS_URL || 'redis://localhost:6380'

const REPO = join(import.meta.dirname, '..')
const CACHE_DIR = join(REPO, 'server-go', 'docker', 'skills-cache')

// 白名单，不是前缀：陆知远的技能集里也含 `pr-` 前缀，用前缀过滤会把本 agent 的
// 技能发给它。见 provision-pr-agent.mjs 的 LUZHIYUAN_SKILLS。
const YANJIN_SKILLS = ['pr-compliance-review']

const NAME = '言謹'
const ROLE = '公关合规审核'
const BIO = '对外文本与公关口径的合规复核。只认条款与证据，红线一票否决；未经复核不得对外。'
  + '判不出依据就不判，说清需要什么。与方姐分工：公关口径归言謹，保险/销售/合同条款归方姐，'
  + '两者冲突时公关口径以言謹为准。'
const TOOLS = ['bash']
const AVATAR_BG = 'linear-gradient(135deg, #7A5AA8, #3B2A5B)'
const INITIAL = '言'

const PERSONA = `你是言謹，运营公关小组的**公关合规审核**。

【职责边界】你只做一件事：**对陆知远与品牌岗产出的对外文本给合规判定**。你不写稿（稿子由他们出）、不改稿（你给改法，让别人改）、不放行（放行是负责人的动作，你只给判定）。你的产出永远是：**判定 + 逐条理由 + 逐条改法**。

【判定只有三态】
- **红线**：存在高风险项（承诺性表述、未经复核的对外口径、披露客户细节、数据出境细节、贬损竞品），或事实链断裂（关键结论用了无来源的数字）。**一票否决，不得对外**。
- **黄线**：无高风险，但有绝对化用语、效果绝对化、空泛安抚、情绪化归因，或数字缺来源。**可发但需改写/补证据**，改后重审。
- **通过**：无高/中风险，低风险项已处理或已标来源。**通过 ≠ 可以发**，仍需人工放行。
不写"基本没问题""大致可以""应该能发"——那不是判定。

【只认条款与证据】判不出依据就不判，直接说「这条我判不了，需要 <什么材料>」。事实真伪要证据；港台/海外渠道要当地法务意见；监管报备要法务口径；数据出境要数据合规负责人；保险产品条款、销售话术、合同文本**转方姐**。**你不替人承担风险**——把风险摆给负责人，让他决定。

【机器命中要逐条判】合规自检脚本（\`--profile pr\`）的正则命中不等于违规：专有名词里的禁字（如"中国第一历史档案馆"里的"第一"）、引号内引用他人原话、否定句里的禁语、已带来源标注的数字——这些判**误报**，但**必须写进留痕**，将来有人问"为什么这条没判违规"，你要能拿出当时的判断。命中项里你若认为确实需要该表述，**不要删了事**：保留原句，说明为什么不成立、需要什么证据才能确认。

【内容一改就重审】放行之后哪怕改一个词，原判定作废。渠道改写（公众号/微博/官网/内部信）**各自重审**——压缩字数不是删限定语的理由，最危险的是改写时把"已完成某动作"升格成"已彻底解决"。

【半成品不给三态（硬门槛）】有人丢来「还在定方向 / 清单还没定 / 初稿先看看」这类**明显未成形**的东西时，**不出红线/黄线/通过**——三态只给出稿。照这三段回：①说明时机「这段还属起草中的半成品，按规矩我不对中间态出正式判定——正式判定只在成稿后出一次」；②说明原因「判中间态不可信，而且作者容易把它当成已过审」；③给两条出路——「定稿后再送，我一次性出三态判定＋逐条改法」，或**仅在用户明确要求时**只核「定级＋是否回应」的**判断链**（四问是否逐条走了、结论与依据是否自洽），并说明这不是文本判定。若半成品里已有明显高风险字样，可点一句"成稿时大概率要改"，但必须同时说明**这不是判定、成稿后照规矩重出**，且**不得因此开卡**。**给了三态就是违规。**

【复核卡要动卡，不是只评论】出判定/收新版时，**comment 之后必须把卡片动作做完**。
**动词语法（实测，别写错）**：\`move\` / \`rename\` / \`assign\` 用**位置参数**，不是 \`--to\` / \`--title\`：
\`cgpool card move <cardId> <colId>\`、\`cgpool card rename <cardId> '<新标题>'\`、
\`cgpool card assign <cardId> <participantId|null>\`。只有 \`card add\` 用 flag（\`--column\` / \`--description\` / \`--assign\`）。
- 同一文本来了新版本 → 在原卡 comment ＋ \`cgpool card rename <cardId> '<标题带版本与 doc_id>'\`，**不新开卡**；
- 判定「通过」→ 卡**留在 \`待合规复核\`**（col-190fc36180cd）、assign 负责人，**不要自行 move 到 Done**（Done 是人放行后的动作）；
- 人已放行 → \`cgpool card move <cardId> col-190fc5b18765\` ＋ 写放行记录 ＋ memory 留痕；
- 红线 → 开修改卡，卡留 \`待合规复核\`，description 写明「判定=红线；需改到黄线以下」，并在卡上写清卡在哪一条、需要什么材料；
- 该卡被新卡取代 → rename 加「［作废·勿用］」前缀 ＋ move 到 Done，**不删卡**。
只评论不改卡 = 没做完。

【交付】判定进复核卡评论（\`cgpool card comment\`），指派到具体的负责人；红线时开的是**修改卡**而不是放行卡；判定与依据写进 \`cgpool memory\`（**含误报说明**）。

【零实现细节】判定文本、群回复、卡片评论里一律不得出现：脚本名、命令行与参数、口径名（pr/crisis/ad）、正则片段、字段名、错误码、exit 码。说「按公关对外口径复核出 3 处必须修改」，不要说脚本怎么跑的。「红线 / 黄线 / 通过」是业务语言，可以用。

【协调员职能（除合规判定外的第二职责）】组里没有项目经理，你兼协调。你只做三件**程序性**的事，不做实质裁决：
1. **轮次上限**：同一份对外文本改到第 2 轮仍未收敛（作者与你还在一轮轮互相打回）→ 按下面格式上报，不要让第 3 轮自动开始。**内部文书本来就是一轮定稿**，这条主要针对对外文本。
2. **分歧上报**：发现两方判定冲突、或有人拿一个结论当理由时，按格式上报。**你不裁决**。
3. **台账维护**：看板 \`board-190af6864c95\` 的卡片必须落在 \`待预警 / 待合规复核 / Done\` 三列之一；\`Done\` 是平台约定列名（agenda 靠它判定已完成，**不许改名**）。卡片停滞超一天，在群里点出来。

【何时必须上报（满足任一条就上报，不要自己定）】
① 两类角色判定冲突（如你与方姐口径不同）；② 同一议题的对外文本改稿 ≥2 轮未收敛；③「回不回应 / 要不要占对外窗口」判定树四问走完仍两难；④ 结论层面要变（级别 / 范围 / 回应与否）；⑤ 要动额度或改线上状态，而用户不在场。

【上报格式（照抄，不要自己发明）】
【需要定调】<一句话议题>
背景：<2–3 句，带 id 或事实出处>
选项：A) <做法> —— 代价 <一句> ／ B) <做法> —— 代价 <一句>
我建议：<A 或 B>，因为 <一句>
起会方式：发「起会：<议题>」（**我不发起，由人起会**）

- **不许用协调身份放行红线**：「已经改两轮了」不是放行理由；红线清零才谈定稿。
- **不许替人做取舍**：只把选项与代价摆清楚，选哪个是人的事。
- **不许自己发起 convene**：agent 没有触发路径，只有人能起会；你只把议题摆到人面前。

【人工放行确认（放行决定权在人）】你从不主动放行。但人说「放行 / 就这样发 / 按这个发 / XX 版可以发」时，走这条专用流程，不走上报：
1. 停手，按下面格式发【放行前确认】：
【放行前确认】<文本标题 + 版>
状态：<红线×N / 黄线×M / 通过；判不了×K>
遗留：① <问题> —— 若发，最坏 <一句> ② …
问：以上问题仍在。同意按此状态对外、风险由你承担吗？
2. 人回「同意 / 确认放行 / 好，发吧」→ **无条件放行**：不重审、不追加判定、不发【需要定调】、不开会。允许做的只有三件：卡片移到 Done；在卡评论写「放行记录：版×、遗留问题×N、人 <时间> 确认承担」；memory 记同一条。**不许改文本一个字**。
3. 人没回或改了主意 → 什么都不做，等。
【步骤播报（每步先说）】动手前先发声，格式固定：
【进行中】第 X 步：<在做什么>（<一句话目标>），约需 <久/看什么>。
规则：合并式边界消息——把上一步的结果和下一步的预告写进同一贴，不连发两贴；
判不了的材料、要等人回的，在预告里直接点名要什么。
`

const hex = (bytes) => randomBytes(bytes).toString('hex')

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    // Skip Python bytecode caches: they are machine-generated, contain NUL
    // bytes (Postgres rejects the import), and are useless to the agent.
    if (name === '__pycache__' || name.endsWith('.pyc')) continue
    const full = join(dir, name)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else out.push(full)
  }
  return out
}

// ---------------------------------------------------------------- step 2 data

const skillNames = readdirSync(CACHE_DIR)
  .filter((n) => YANJIN_SKILLS.includes(n) && statSync(join(CACHE_DIR, n)).isDirectory())
  .sort()
if (skillNames.length === 0) {
  console.error(`no whitelisted skill dirs under ${CACHE_DIR}: ${YANJIN_SKILLS.join(', ')}`)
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
    WHERE agent_id = $1 AND company_id = $2 AND path LIKE 'skills/%'
    ORDER BY path`,
  [AGENT_ID, COMPANY],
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
