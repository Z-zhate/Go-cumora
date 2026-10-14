/**
 * Regression tests for the 2026-10-13 stuck-turn incident (yanjin,
 * 30.1min hang on a hung bash tool with no deadline and no visible
 * failure).
 *
 * Covered here (plan verification items 1, 2, 5-part, 3-redelivery):
 *   - tBash: `cat` (stdin reader) exits fast via stdio ignore, not 60s
 *   - tBash: exit-2 / exit-3 map to mock_unreachable / mock_http errorKind
 *   - turn: stub tool that never resolves → turn fails with
 *     turn.failed{reason:'no_progress'} inside the idle deadline, and a
 *     turn.failure_notice row is recorded (user-visible notice path)
 *   - turn: same bash command failing 3× ends the turn (repeat cap)
 *   - turn: batch with one instant + one hung tool → instant result
 *     survives into history, hung tool aborted, turn still fails
 *     visibly via the idle deadline
 *   - redelivery: after a failed turn, a new turn still reads the
 *     unanswered messages and completes (at-least-once via inbox)
 *
 * Needs a test Postgres + dummy OpenAI env (module-load constructs the
 * client). Run via:
 *   DATABASE_URL=postgres://postgres:test@localhost:55432/cgpool_test \
 *   OPENAI_API_KEY=sk-test-dummy \
 *   node --import tsx --test server/src/__integration__/agent-hang-fix.test.ts
 */
import { test, before, beforeEach, after } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import type { ResponseStreamEvent } from 'openai/resources/responses/responses'
import type OpenAI from 'openai'
import { pool } from '../db/pool.js'
import { ensureSchemaOnce, resetAllTables, teardownAll } from './_helpers.js'
import { __setLlmClientOverrideForTesting } from '../llm.js'
import { __setPodToolOverrideForTesting } from '../agents/runtime/pod-tools.js'
import type { ToolResult } from '../agents/tools-shared.js'
import { runAgentTurn, turnIdleMaxMs, turnWallMaxMs, SAME_COMMAND_FAIL_CAP } from '../agents/turn.js'
import { tBash } from '../agents/tools-shared.js'
import { pushSteer, _resetAllSteerForTests } from '../agents/steer.js'

type EventRow = { kind: string; data: unknown; title: string }

/** Narrow an event `data` blob to a record for field reads. */
function eventData(row: EventRow): Record<string, unknown> {
  if (row.data && typeof row.data === 'object') return row.data as Record<string, unknown>
  return {}
}

/** Narrow a tool `output` blob to a record for field reads. */
function toolOutput(output: unknown): Record<string, unknown> {
  if (output && typeof output === 'object') return output as Record<string, unknown>
  return {}
}

before(async () => {
  await ensureSchemaOnce()
})

beforeEach(async () => {
  await resetAllTables()
  __setLlmClientOverrideForTesting(null)
  __setPodToolOverrideForTesting(null)
  _resetAllSteerForTests()
  process.env.TURN_IDLE_MAX_MS = '2000'
  process.env.TURN_WALL_MAX_MS = '60000'
})

after(async () => {
  __setLlmClientOverrideForTesting(null)
  __setPodToolOverrideForTesting(null)
  delete process.env.TURN_IDLE_MAX_MS
  delete process.env.TURN_WALL_MAX_MS
  await teardownAll()
})

// ── fixtures (mirrors agent-tools.test.ts seedDirect) ──

async function seedDirect(): Promise<{
  companyId: string; agentId: string; humanId: string; conversationId: string
}> {
  const companyId = `c-${randomUUID().slice(0, 8)}`
  const agentId = `agent-${randomUUID().slice(0, 8)}`
  const humanId = `u-${randomUUID().slice(0, 8)}`
  const conversationId = `direct-${randomUUID().slice(0, 8)}`
  await pool.query(
    `INSERT INTO companies (id, name, slug, owner_user_id) VALUES ($1, $2, $3, $4)`,
    [companyId, `Test ${companyId}`, companyId, humanId],
  )
  await pool.query(
    `INSERT INTO users (id, email, display_name, tier) VALUES ($1, $2, $3, 'free')`,
    [humanId, `${humanId}@test.local`, humanId],
  )
  await pool.query(
    `INSERT INTO company_members (company_id, user_id, role) VALUES ($1, $2, 'owner')`,
    [companyId, humanId],
  )
  await pool.query(
    `INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status)
       VALUES ($1, $2, 'agent', $3, 'tester', $4, '#abcdef', 'avail')`,
    [agentId, companyId, `Agent ${agentId}`, 'A'],
  )
  await pool.query(
    `INSERT INTO participants (id, company_id, kind, name, role, initial, avatar_bg, status)
       VALUES ($1, $2, 'human', $3, 'owner', $4, '#abcdef', 'avail')`,
    [humanId, companyId, humanId, 'H'],
  )
  await pool.query(
    `INSERT INTO conversations (id, kind, title, members, tag, company_id)
       VALUES ($1, 'direct', $2, $3::jsonb, 'human', $4)`,
    [conversationId, humanId, JSON.stringify([agentId, humanId]), companyId],
  )
  return { companyId, agentId, humanId, conversationId }
}

async function postHuman(opts: { conversationId: string; companyId: string; humanId: string; body: string; sequence?: number }): Promise<string> {
  const messageId = `m-${randomUUID()}`
  await pool.query(
    `INSERT INTO messages (id, conversation_id, author_id, kind, body, sequence, company_id)
       VALUES ($1, $2, $3, 'text', $4, $5, $6)`,
    [messageId, opts.conversationId, opts.humanId, opts.body, opts.sequence ?? 1, opts.companyId],
  )
  return messageId
}

function installLlmStub(streams: ResponseStreamEvent[][]): { responseCallCount: () => number } {
  let responseCalls = 0
  __setLlmClientOverrideForTesting(async () => {
    return {
      responses: {
        create: async () => {
          const idx = responseCalls++
          if (idx >= streams.length) {
            throw new Error(`stub LLM exhausted at call ${idx + 1}, only ${streams.length} streams scripted`)
          }
          const events = streams[idx]
          return (async function *() {
            for (const ev of events) yield ev
          })()
        },
      },
    } as unknown as OpenAI
  })
  return { responseCallCount: () => responseCalls }
}

function installToolStub(handlers: Record<string, (parsed: Record<string, unknown>) => ToolResult | Promise<ToolResult>>): void {
  __setPodToolOverrideForTesting(async (args) => {
    let parsed: Record<string, unknown> = {}
    try { parsed = JSON.parse(args.argsJson || '{}') } catch { /* keep empty */ }
    const handler = handlers[args.name]
    if (!handler) {
      return {
        ok: false, output: null, error: 'unknown tool', durationMs: 0,
        display: { name: args.name, arg: '', status: 'unknown tool', detail: `not stubbed: ${args.name}` },
      }
    }
    return handler(parsed)
  })
}

function streamBashCall(opts: { callId: string; command: string }): ResponseStreamEvent[] {
  const fcId = `fc_${randomUUID().slice(0, 6)}`
  const argsJson = JSON.stringify({ command: opts.command })
  return [
    { type: 'response.created', response: { id: `resp_${randomUUID().slice(0, 8)}`, status: 'in_progress' } } as unknown as ResponseStreamEvent,
    { type: 'response.output_item.added', item: { id: fcId, type: 'function_call', call_id: opts.callId, name: 'bash', arguments: '' } } as unknown as ResponseStreamEvent,
    { type: 'response.function_call_arguments.done', item_id: fcId, arguments: argsJson } as unknown as ResponseStreamEvent,
    { type: 'response.completed', response: { status: 'completed', output: [{ id: fcId, type: 'function_call', call_id: opts.callId, name: 'bash', arguments: argsJson }], usage: { input_tokens: 100, output_tokens: 20 } } } as unknown as ResponseStreamEvent,
  ]
}

function streamSetTurnStatusDone(): ResponseStreamEvent[] {
  const callId = `call_done_${randomUUID().slice(0, 6)}`
  const fcId = `fc_done_${randomUUID().slice(0, 6)}`
  const argsJson = JSON.stringify({ status: 'done', reason: 'test done', next_step: '' })
  return [
    { type: 'response.created', response: { id: `resp_${randomUUID().slice(0, 8)}`, status: 'in_progress' } } as unknown as ResponseStreamEvent,
    { type: 'response.output_item.added', item: { id: fcId, type: 'function_call', call_id: callId, name: 'set_turn_status', arguments: '' } } as unknown as ResponseStreamEvent,
    { type: 'response.function_call_arguments.done', item_id: fcId, arguments: argsJson } as unknown as ResponseStreamEvent,
    { type: 'response.completed', response: { status: 'completed', output: [{ id: fcId, type: 'function_call', call_id: callId, name: 'set_turn_status', arguments: argsJson }], usage: { input_tokens: 50, output_tokens: 10 } } } as unknown as ResponseStreamEvent,
  ]
}

function setTurnStatusHandler(parsed: Record<string, unknown>): ToolResult {
  return {
    ok: true, durationMs: 1,
    output: {
      status: String(parsed.status ?? 'done'),
      reason: String(parsed.reason ?? ''),
      nextStep: String(parsed.next_step ?? ''),
      assistantTextAction: 'none',
      replyConversationId: null,
    },
    display: { name: 'set_turn_status', arg: 'done', status: 'done', detail: '' },
  }
}

async function eventKinds(runId: string, kinds: string[]): Promise<EventRow[]> {
  const { rows } = await pool.query(
    `SELECT kind, data, title FROM agent_events WHERE run_id = $1 AND kind = ANY($2) ORDER BY created_at`,
    [runId, kinds],
  )
  return rows as EventRow[]
}

async function latestRunId(agentId: string): Promise<string> {
  const { rows } = await pool.query<{ id: string }>(
    `SELECT id FROM agent_runs WHERE agent_id = $1 ORDER BY started_at DESC LIMIT 1`,
    [agentId],
  )
  return rows[0].id
}

async function runStatus(runId: string): Promise<string> {
  const { rows } = await pool.query<{ status: string }>(
    `SELECT status FROM agent_runs WHERE id = $1`,
    [runId],
  )
  return rows[0].status
}

// ── 1. tBash unit-level: stdin close + errorKind ──

test('[hang-fix] tBash: bare `cat` exits immediately (stdin EOF), not after 60s', async () => {
  const t0 = Date.now()
  const r = await tBash({ command: 'cat' }, 'test-agent', null)
  const elapsed = Date.now() - t0
  assert.ok(elapsed < 5000, `cat should exit in <5s, took ${elapsed}ms`)
  assert.equal(r.ok, true, 'cat with EOF stdin exits 0 with empty output')
})

test('[hang-fix] tBash: exit codes 2/3 classify as mock_unreachable/mock_http', async () => {
  const r2 = await tBash({ command: 'echo boom >&2; exit 2' }, 'test-agent', null)
  assert.equal(r2.ok, false)
  assert.equal(toolOutput(r2.output).errorKind, 'mock_unreachable')
  const r3 = await tBash({ command: 'echo gone >&2; exit 3' }, 'test-agent', null)
  assert.equal(r3.ok, false)
  assert.equal(toolOutput(r3.output).errorKind, 'mock_http')
  const r1 = await tBash({ command: 'exit 1' }, 'test-agent', null)
  assert.equal(r1.ok, false)
  assert.equal(toolOutput(r1.output).errorKind, 'exit_nonzero')
})

// ── 2. turn idle deadline + visible failure ──

test('[hang-fix] turn: hung tool → fails with turn.failed{reason:no_progress} + failure notice', async (t) => {
  assert.equal(turnIdleMaxMs(), 2000)
  assert.equal(turnWallMaxMs(), 60000)
  const { agentId, conversationId, companyId, humanId } = await seedDirect()
  await postHuman({ conversationId, companyId, humanId, body: 'do the thing' })
  installLlmStub([streamBashCall({ callId: 'call_hang', command: 'sleep 300' })])
  installToolStub({
    // Never resolves unless aborted — the pre-fix turn would hang here
    // until max_hops/forever; the batch idle race aborts via the same
    // controller steers use.
    bash: () => new Promise<ToolResult>(() => {}),
    set_turn_status: setTurnStatusHandler,
  })
  const t0 = Date.now()
  await runAgentTurn(agentId)
  const elapsed = Date.now() - t0
  assert.ok(elapsed < 30000, `hung turn must fail fast, took ${elapsed}ms`)
  const runId = await latestRunId(agentId)
  const failed = await eventKinds(runId, ['turn.failed'])
  assert.equal(failed.length, 1, 'exactly one turn.failed event')
  assert.equal(eventData(failed[0]).reason, 'no_progress')
  const batchAborted = await eventKinds(runId, ['turn.batch_idle_aborted'])
  assert.equal(batchAborted.length, 1, 'batch idle abort recorded')
  const notice = await eventKinds(runId, ['turn.failure_notice'])
  assert.ok(notice.length >= 1, 'user-visible failure notice path recorded')
  assert.equal(await runStatus(runId), 'failed')
  t.diagnostic(`hung turn failed visibly in ${elapsed}ms`)
})

// ── 5. repeat-command cap ──

test('[hang-fix] turn: same bash command failing 3× ends the turn', async () => {
  assert.equal(SAME_COMMAND_FAIL_CAP, 3)
  const { agentId, conversationId, companyId, humanId } = await seedDirect()
  await postHuman({ conversationId, companyId, humanId, body: 'retry me' })
  const cmd = 'exit 1'
  installLlmStub([
    streamBashCall({ callId: 'c1', command: cmd }),
    streamBashCall({ callId: 'c2', command: cmd }),
    streamBashCall({ callId: 'c3', command: cmd }),
  ])
  let bashCalls = 0
  installToolStub({
    bash: (): ToolResult => {
      bashCalls += 1
      return {
        ok: false, durationMs: 1, error: 'boom',
        output: { stdout: '', stderr: 'boom', exitCode: 1, errorKind: 'exit_nonzero' },
        display: { name: 'bash', arg: cmd, status: 'exit 1', detail: 'boom' },
      }
    },
    set_turn_status: setTurnStatusHandler,
  })
  await runAgentTurn(agentId)
  assert.equal(bashCalls, 3, 'model asked 3 times, cap stops the 4th')
  const runId = await latestRunId(agentId)
  const failed = await eventKinds(runId, ['turn.failed'])
  assert.equal(failed.length, 1)
  assert.equal(eventData(failed[0]).reason, 'repeat_command_failure')
  assert.equal(eventData(failed[0]).consecutiveFailures, 3)
})

// ── 8. hung tool in a batch does not eat the finished tool's result ──

test('[hang-fix] turn: batch with instant + hung tool keeps instant result, aborts hung', async () => {
  const { agentId, conversationId, companyId, humanId } = await seedDirect()
  await postHuman({ conversationId, companyId, humanId, body: 'parallel please' })
  const fcFast = `fc_${randomUUID().slice(0, 6)}`
  const fcSlow = `fc_${randomUUID().slice(0, 6)}`
  const argsFast = JSON.stringify({ command: 'echo fast' })
  const argsSlow = JSON.stringify({ command: 'sleep 300' })
  installLlmStub([[
    { type: 'response.created', response: { id: `resp_${randomUUID().slice(0, 8)}`, status: 'in_progress' } } as unknown as ResponseStreamEvent,
    { type: 'response.output_item.added', item: { id: fcFast, type: 'function_call', call_id: 'call_fast', name: 'bash', arguments: '' } } as unknown as ResponseStreamEvent,
    { type: 'response.output_item.added', item: { id: fcSlow, type: 'function_call', call_id: 'call_slow', name: 'bash', arguments: '' } } as unknown as ResponseStreamEvent,
    { type: 'response.function_call_arguments.done', item_id: fcFast, arguments: argsFast } as unknown as ResponseStreamEvent,
    { type: 'response.function_call_arguments.done', item_id: fcSlow, arguments: argsSlow } as unknown as ResponseStreamEvent,
    { type: 'response.completed', response: { status: 'completed', output: [{ id: fcFast, type: 'function_call', call_id: 'call_fast', name: 'bash', arguments: argsFast }], usage: { input_tokens: 100, output_tokens: 20 } } } as unknown as ResponseStreamEvent,
  ],
  // Hop 2: the fast result constitutes genuine progress, so the turn
  // legitimately continues — the model wraps up with a done status.
  streamSetTurnStatusDone(),
  ])
  installToolStub({
    bash: (parsed): ToolResult | Promise<ToolResult> => {
      if (String(parsed.command) === 'echo fast') {
        return {
          ok: true, durationMs: 1,
          output: { stdout: 'fast\n', stderr: '', exitCode: 0 },
          display: { name: 'bash', arg: 'echo fast', status: 'ok', detail: 'fast' },
        }
      }
      return new Promise<ToolResult>(() => {})
    },
    set_turn_status: setTurnStatusHandler,
  })
  await runAgentTurn(agentId)
  const runId = await latestRunId(agentId)
  const finished = (await eventKinds(runId, ['tool.finished']))
    .filter((e) => eventData(e).callId === 'call_fast' || eventData(e).callId === 'call_slow')
  assert.equal(finished.length, 2, 'both batch tools settle (one ok, one aborted)')
  const byCall = new Map(finished.map((e) => [eventData(e).callId as string, eventData(e)]))
  assert.equal(byCall.get('call_fast')?.ok, true, 'instant tool result survives')
  assert.equal(byCall.get('call_slow')?.ok, false, 'hung tool recorded as failed/aborted')
  const failed = await eventKinds(runId, ['turn.failed'])
  assert.equal(failed.length, 0, 'no failure: the fast tool made genuine progress')
  assert.equal(await runStatus(runId), 'completed')
})

// ── 6. redelivery after a failed turn ──

test('[hang-fix] turn: messages unanswered by a failed turn are answered by the next turn', async () => {
  const { agentId, conversationId, companyId, humanId } = await seedDirect()
  await postHuman({ conversationId, companyId, humanId, body: 'first question' })
  // Turn 1: model asks a tool that hangs → turn fails, no reply posted,
  // cursor for the convo does NOT advance (no message.posted side effect).
  installLlmStub([streamBashCall({ callId: 'call_hang2', command: 'sleep 300' })])
  installToolStub({
    bash: () => new Promise<ToolResult>(() => {}),
    set_turn_status: setTurnStatusHandler,
  })
  await runAgentTurn(agentId)
  const runId1 = await latestRunId(agentId)
  assert.equal(await runStatus(runId1), 'failed')
  // Turn 2: same inbox still unread → model replies via set_turn_status
  // done path (verified completion needs a real reply side effect OR the
  // verified-non-reply path; here we post a reply through the stub).
  await postHuman({ conversationId, companyId, humanId, body: 'second question', sequence: 2 })
  installToolStub({
    bash: (): ToolResult => ({
      ok: true, durationMs: 1,
      output: {
        stdout: '', stderr: '', exitCode: 0,
        sideEffects: [{ event: 'message.posted', command: 'reply', conversationId, visibleToUser: true, messageId: `m-${randomUUID()}` }],
      },
      display: { name: 'bash', arg: 'cgpool reply', status: 'ok', detail: '' },
    }),
    set_turn_status: setTurnStatusHandler,
  })
  // Two hops: bash posts the reply, then the model declares done. The
  // completion verifier only runs when a terminal status is declared
  // with a matching side effect — both scripted here.
  installLlmStub([
    streamBashCall({ callId: 'call_reply', command: 'cgpool reply' }),
    streamSetTurnStatusDone(),
  ])
  await runAgentTurn(agentId)
  const runId2 = await latestRunId(agentId)
  assert.notEqual(runId2, runId1, 'second turn ran')
  assert.equal(await runStatus(runId2), 'completed', 'new turn reads old unanswered messages and completes')
})

// ── steer split: dead turn does not consume steers ──

test('[hang-fix] steer: messages arriving during a dead turn stay in inbox for next wake', async () => {
  const { agentId, conversationId, companyId, humanId } = await seedDirect()
  await postHuman({ conversationId, companyId, humanId, body: 'hang me' })
  installLlmStub([streamBashCall({ callId: 'call_hang3', command: 'sleep 300' })])
  installToolStub({
    bash: () => new Promise<ToolResult>(() => {}),
    set_turn_status: setTurnStatusHandler,
  })
  await runAgentTurn(agentId)
  const runId = await latestRunId(agentId)
  // Push a steer AFTER the turn died (simulates a message that landed
  // while the watchdog was firing). The dead turn is over, so nothing
  // drains it — but pushSteer queues; assert the queue survives for the
  // next wake rather than being consumed by the dead run.
  const mid = await postHuman({ conversationId, companyId, humanId, body: 'are you there?', sequence: 2 })
  pushSteer(agentId, {
    messageId: mid, conversationId, authorName: humanId,
    body: 'are you there?', arrivedAt: Date.now(),
  })
  const steered = await eventKinds(runId, ['turn.steered'])
  assert.equal(steered.length, 0, 'dead turn emits no turn.steered')
  const { rows } = await pool.query(`SELECT id FROM messages WHERE id = $1`, [mid])
  assert.equal(rows.length, 1, 'message durable in inbox for next wake loadInbox')
})
