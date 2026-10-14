#!/usr/bin/env node
// 运营公关三人组重头测试重置：备份 → 事务内清库
// 范围（用户确认）：participants 保留；消息=运营公关群+三人 direct+allhands 里三人发言；
// 产物全清（docs/workspace/运行痕迹）；看板 board-190af6864c95 卡片全清；随后重导技能、删 k8s pod。
import fs from 'node:fs'
import { Client } from 'pg'

const AGENTS = ['agent-62f6', 'luzhiyuan', 'yanjin']
const CONVOS = [
  'g-ba28e3d4',                  // 运营公关小组
  'direct-365e8b2eb3ee58a41e105', // 史鉴↔陆知远
  'direct-732fc12a5abbe00ab5177', // 史鉴↔方姐
  'direct-ab0aa08bc4c9e42e67741', // 陆知远↔言謹
  'direct-2861a824b2e8fbfacbba5', // 陆知远↔方姐
  'direct-agent-62f6-e72fcf',     // owner↔史鉴
  'direct-luzhiyuan-d018ca',      // owner↔陆知远
  'direct-yanjin-69a2e2',         // owner↔言謹
]
const ALLHANDS = 'allhands-38438d8c6d'
const BOARD = 'board-190af6864c95'
const COMPANY = 'co-298fc111585c'
const MODE = process.argv[2] || 'backup+wipe'

const c = new Client({ connectionString: 'postgres://postgres:postgres@127.0.0.1:5432/cgpool' })
await c.connect()

// 消息删除集 = 8 个会话全部消息 ∪ allhands 里三人发言
const { rows: msgRows } = await c.query(
  `SELECT id FROM messages WHERE company_id=$1 AND (conversation_id = ANY($2) OR (conversation_id=$3 AND author_id = ANY($4)))`,
  [COMPANY, CONVOS, ALLHANDS, AGENTS],
)
const msgIds = msgRows.map((r) => r.id)
const { rows: cardRows } = await c.query(`SELECT id FROM board_cards WHERE board_id=$1`, [BOARD])
const cardIds = cardRows.map((r) => r.id)

async function dump(name, sql, params = []) {
  const { rows } = await c.query(sql, params)
  return [name, rows]
}

if (MODE === 'backup' || MODE === 'backup+wipe') {
  const backup = {}
  const jobs = [
    dump('messages', `SELECT * FROM messages WHERE id = ANY($1)`, [msgIds]),
    dump('message_reactions', `SELECT * FROM message_reactions WHERE message_id = ANY($1)`, [msgIds]),
    dump('conversation_counters', `SELECT * FROM conversation_counters WHERE conversation_id = ANY($1)`, [CONVOS]),
    dump('conversation_reads', `SELECT * FROM conversation_reads WHERE conversation_id = ANY($1)`, [[...CONVOS, ALLHANDS]]),
    dump('conversation_mutes', `SELECT * FROM conversation_mutes WHERE conversation_id = ANY($1) OR user_id = ANY($2)`, [CONVOS, AGENTS]),
    dump('board_cards', `SELECT * FROM board_cards WHERE id = ANY($1)`, [cardIds]),
    dump('board_card_comments', `SELECT * FROM board_card_comments WHERE card_id = ANY($1)`, [cardIds]),
    dump('board_mention_reads', `SELECT * FROM board_mention_reads WHERE user_id = ANY($1)`, [AGENTS]),
    dump('agent_memory', `SELECT * FROM agent_memory WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_workspace', `SELECT * FROM agent_workspace WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_runs', `SELECT * FROM agent_runs WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_log', `SELECT * FROM agent_log WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_events', `SELECT * FROM agent_events WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_tasks', `SELECT * FROM agent_tasks WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_triages', `SELECT * FROM agent_triages WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('tool_calls', `SELECT * FROM tool_calls WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('llm_calls', `SELECT * FROM llm_calls WHERE agent_id = ANY($1)`, [AGENTS]),
    dump('agent_routing_claims', `SELECT * FROM agent_routing_claims WHERE company_id=$1 AND (conversation_id = ANY($2) OR message_id = ANY($3))`, [COMPANY, CONVOS, msgIds]),
    dump('documents', `SELECT * FROM documents WHERE company_id=$1 AND created_by = ANY($2)`, [COMPANY, AGENTS]),
  ]
  const results = await Promise.all(jobs)
  for (const [name, rows] of results) backup[name] = rows
  const docIds = backup.documents.map((r) => r.id)
  const more = await Promise.all([
    dump('document_snapshots', `SELECT * FROM document_snapshots WHERE document_id = ANY($1)`, [docIds]),
    dump('document_updates', `SELECT * FROM document_updates WHERE document_id = ANY($1)`, [docIds]),
    dump('document_mentions', `SELECT * FROM document_mentions WHERE document_id = ANY($1)`, [docIds]),
  ])
  for (const [name, rows] of more) backup[name] = rows
  const file = `/tmp/cgpool-wipe-backup-${new Date().toISOString().replace(/[:.]/g, '-')}.json`
  fs.writeFileSync(file, JSON.stringify({ CONVOS, ALLHANDS, BOARD, AGENTS, msgIds, cardIds, docIds, tables: backup }))
  console.log(`backup → ${file}`)
  for (const [name, rows] of Object.entries(backup)) console.log(`  ${name}: ${rows.length}`)
}

if (MODE === 'wipe' || MODE === 'backup+wipe') {
  await c.query('BEGIN')
  try {
    const docIds = (await c.query(`SELECT id FROM documents WHERE company_id=$1 AND created_by = ANY($2)`, [COMPANY, AGENTS])).rows.map((r) => r.id)
    const q = async (label, sql, params = []) => {
      const r = await c.query(sql, params)
      console.log(`  ${label}: ${r.rowCount}`)
    }
    await q('document_mentions', `DELETE FROM document_mentions WHERE document_id = ANY($1)`, [docIds])
    await q('document_snapshots', `DELETE FROM document_snapshots WHERE document_id = ANY($1)`, [docIds])
    await q('document_updates', `DELETE FROM document_updates WHERE document_id = ANY($1)`, [docIds])
    await q('documents', `DELETE FROM documents WHERE id = ANY($1)`, [docIds])
    await q('message_reactions', `DELETE FROM message_reactions WHERE message_id = ANY($1)`, [msgIds])
    await q('agent_routing_claims', `DELETE FROM agent_routing_claims WHERE company_id=$1 AND (conversation_id = ANY($2) OR message_id = ANY($3))`, [COMPANY, CONVOS, msgIds])
    await q('messages', `DELETE FROM messages WHERE id = ANY($1)`, [msgIds])
    await q('conversation_counters(重置)', `UPDATE conversation_counters SET next_sequence=1 WHERE conversation_id = ANY($1)`, [CONVOS])
    await q('conversation_reads', `DELETE FROM conversation_reads WHERE conversation_id = ANY($1) OR (conversation_id=$2 AND user_id = ANY($3))`, [CONVOS, ALLHANDS, AGENTS])
    await q('conversation_mutes', `DELETE FROM conversation_mutes WHERE conversation_id = ANY($1) OR user_id = ANY($2)`, [CONVOS, AGENTS])
    await q('board_card_comments', `DELETE FROM board_card_comments WHERE card_id = ANY($1)`, [cardIds])
    await q('board_mention_reads', `DELETE FROM board_mention_reads WHERE user_id = ANY($1)`, [AGENTS])
    await q('board_cards', `DELETE FROM board_cards WHERE id = ANY($1)`, [cardIds])
    for (const t of ['agent_memory', 'agent_workspace', 'agent_runs', 'agent_log', 'agent_events', 'agent_tasks', 'agent_triages', 'tool_calls', 'llm_calls', 'agent_autonomy', 'agent_climate']) {
      await q(t, `DELETE FROM ${t} WHERE agent_id = ANY($1)`, [AGENTS])
    }
    await c.query('COMMIT')
    console.log('WIPE COMMITTED')
  } catch (err) {
    await c.query('ROLLBACK')
    console.error('ROLLED BACK:', err.message)
    process.exit(1)
  }
}
await c.end()
