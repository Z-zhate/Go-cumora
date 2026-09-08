/**
 * Unit tests for the in-pod Claude Code engine (claude-engine.ts).
 *
 * Run: node --import tsx --test server/src/__tests__/claude-engine.test.ts
 */
import { mkdtemp, mkdir, writeFile, readFile, chmod, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, test } from 'node:test'
import assert from 'node:assert/strict'
// claude-engine.ts transitively imports status.ts → db/pool + redis. With no
// CUMORA_RUNTIME_CLIENT those connect EAGERLY at module load and their retry
// timers pin the event loop (the runner then never exits). Force http mode so
// both stay lazy — must run BEFORE the imports below (static imports hoist).
process.env.CUMORA_RUNTIME_CLIENT = 'http'
process.env.CUMORA_AGENT_RUNTIME_URL ??= 'http://127.0.0.1:1/runtime'
process.env.CUMORA_AGENT_RUNTIME_TOKEN ??= 'test-token'
process.env.DATABASE_URL ??= 'postgres://test:unused@127.0.0.1:1/none'

const {
  ClaudeSession,
  digestInbox,
  renderStandingPrompt,
  renderTurnDelta,
  resetClaudeSessionForTests,
} = await import('../agents/runtime/claude-engine.js')
const { GLANCE_YIELD_RULES } = await import('../agents/glance-protocol.js')
// Type-only imports are erased — no runtime module load, safe to hoist.
import type { ClaudeTurnOptions, HopReport } from '../agents/runtime/claude-engine.js'
import type { InboxRow } from '../agents/runtime/client.js'

const tempDirs: string[] = []
type EngineSession = InstanceType<typeof ClaudeSession>
const sessions: EngineSession[] = []
const savedPath = process.env.PATH
const savedCwd = process.env.CUMORA_CLAUDE_CWD

afterEach(async () => {
  process.env.PATH = savedPath
  process.env.CUMORA_CLAUDE_CWD = savedCwd
  // Stop every fake engine even if a test failed mid-way — a live one holds
  // its stdin pipe open and the runner never exits.
  for (const s of sessions.splice(0)) { try { s.stop() } catch { /* ignore */ } }
  resetClaudeSessionForTests()
  await Promise.all(tempDirs.splice(0).map((dir) => rm(dir, { recursive: true, force: true })))
})

function track(s: EngineSession): EngineSession {
  sessions.push(s)
  return s
}

function inboxRow(over: Partial<InboxRow>): InboxRow {
  return {
    id: 'm1', conversation_id: 'c1', company_id: 'co1',
    conversation_title: 'Standup', conversation_kind: 'group', conversation_topic: null,
    author_id: 'u1', author_kind: 'human', author_name: 'Zhang',
    body: 'hello', kind: 'chat', sequence: 1, created_at: '',
    attachment: null, quoted_message_id: null, quoted: null,
    ...over,
  } as InboxRow
}

// ── pure helpers ─────────────────────────────────────────────────────

test('standing prompt carries identity, cumora mechanics and yield rules — but no set_turn_status', () => {
  const p = renderStandingPrompt(
    { name: 'Bram', role: 'backend engineer', style: 'terse, warm' },
    'agent-7',
  )
  assert.match(p, /You are Bram — backend engineer/)
  assert.match(p, /Voice\/style: terse, warm/)
  assert.match(p, /\/workspace\/IDENTITY\.md/)
  assert.match(p, /cumora reply <conversationId> --file <path>/)
  assert.match(p, /--assignee agent-7/)
  assert.ok(p.includes(GLANCE_YIELD_RULES.slice(0, 60))) // verbatim inclusion
  // The tools are ABSENT here — the standing prompt must say so without the
  // agent ever seeing a callable `set_turn_status`.
  assert.match(p, /There is NO set_turn_status/)
})

test('turn delta carries clock, trigger notes and the ALREADY-FETCHED inbox framing', () => {
  const turn: ClaudeTurnOptions = {
    trigger: 'message.new',
    triageNote: 'Zhang pinged you directly.',
  }
  const delta = renderTurnDelta({
    clock: '2026-09-08T10:00:00.000Z',
    turn,
    inboxDigest: '[m1] c1  Zhang: hello',
    roster: '- @tea (human)',
  })
  assert.match(delta, /Current time \(UTC\): 2026-09-08T10:00:00\.000Z/)
  assert.match(delta, /Zhang pinged you directly\./)
  assert.match(delta, /ALREADY FETCHED/)
  assert.match(delta, /\[m1\] c1 {2}Zhang: hello/)
  assert.match(delta, /@tea \(human\)/)
})

test('digestInbox groups by conversation and renders calendar alarms as plain text', () => {
  const { digest, count } = digestInbox([
    inboxRow({ id: 'm1', body: 'first' }),
    inboxRow({ id: 'm2', conversation_id: 'c2', conversation_title: 'DM', conversation_kind: 'dm', body: 'direct' }),
    inboxRow({ id: 'm3', kind: 'system', body: JSON.stringify({ kind: 'calendar_event', assigneeId: 'a1', title: 'Follow up', agentPrompt: 'ping the thread' }) }),
    inboxRow({ id: 'm4', kind: 'system', body: 'not json' }),
  ])
  assert.equal(count, 4)
  assert.match(digest, /# c1 \[group\] "Standup"/)
  assert.match(digest, /# c2 \[dm\] "DM"/)
  assert.match(digest, /\[m3\] c2?/) // alarm row keeps its message id line
  assert.match(digest, /\[calendar:due\] Follow up — ping the thread/)
  assert.match(digest, /\[system\]/) // non-alarm system row redacted
  // message ids + convo ids kept on every line so the engine can --quote
  assert.match(digest, /\[m1\] c1 {2}Zhang \(human\): first/)
})

// ── session against a fake claude binary ─────────────────────────────

/** Fake `claude` on PATH: dumps argv to <tmp>/argv.log, streams the NDJSON
 *  lines in <tmp>/script.ndjson (one JSON event per line), then holds open —
 *  like the real persistent engine — until the caller closes stdin. */
async function installFakeClaude(ndjsonLines: Array<Record<string, unknown>>): Promise<string> {
  const root = await mkdtemp(join(tmpdir(), 'cumora-claude-engine-'))
  tempDirs.push(root)
  const binDir = join(root, 'bin')
  await mkdir(binDir)
  const fake = join(binDir, 'claude')
  const script = [
    '#!/bin/sh',
    'echo "$@" > "$(dirname "$0")/../argv.log"',
    'while IFS= read -r line; do printf "%s\\n" "$line"; done < "$(dirname "$0")/../script.ndjson"',
    'cat > /dev/null  # hold the session open until stdin closes',
  ].join('\n')
  await writeFile(fake, script + '\n', 'utf8')
  await chmod(fake, 0o755)
  await writeFile(join(root, 'script.ndjson'), ndjsonLines.map((l) => JSON.stringify(l)).join('\n') + '\n', 'utf8')
  process.env.PATH = `${binDir}:${process.env.PATH ?? ''}`
  // Pods spawn the engine with cwd=/workspace (FUSE mount); tests get a
  // writable stand-in. Both the cwd AND the fake binary must be in place
  // before ClaudeSession is constructed.
  process.env.CUMORA_CLAUDE_CWD = root
  return root
}

test('session resolves send() on the result event, records hops and captures session id', async () => {
  const root = await installFakeClaude([
    { type: 'system', subtype: 'init', session_id: 'sess-abc', model: 'MiniMax-M2.5', mcp_servers: [] },
    { type: 'assistant', message: { model: 'MiniMax-M2.5', usage: { input_tokens: 100, output_tokens: 20, cache_read_input_tokens: 5 }, content: [{ type: 'text', text: 'working' }, { type: 'tool_use', id: 't1' }] } },
    { type: 'result', subtype: 'success', session_id: 'sess-abc', is_error: false, result: 'done', usage: { input_tokens: 150, output_tokens: 40 } },
  ])
  const s = track(new ClaudeSession(['-p', '--input-format', 'stream-json']))
  const r = await s.send('wake up')
  assert.equal(r.exitCode, 0)
  assert.equal(r.result, 'done')
  assert.equal(r.model, 'MiniMax-M2.5')
  assert.equal(s.sessionId, 'sess-abc')
  const hops: HopReport[] = s.drainHops()
  assert.equal(hops.length, 1)
  assert.equal(hops[0].model, 'MiniMax-M2.5')
  assert.equal(hops[0].toolUses, 1)
  assert.equal(hops[0].usage.inputTokens, 100)
  assert.equal(hops[0].usage.cachedInputTokens, 5)
  assert.equal(hops[0].usage.outputTokens, 20)
  assert.equal(s.drainHops().length, 0) // drained per turn

  const argv = await readFile(join(root, 'argv.log'), 'utf8')
  assert.match(argv, /--input-format/)
  assert.doesNotMatch(argv, /--resume/) // fresh spawn
  s.stop()
})

test('respawn after process death resumes with --resume <lastSessionId>', async () => {
  await installFakeClaude([
    { type: 'system', subtype: 'init', session_id: 'sess-1' },
    { type: 'result', subtype: 'success', session_id: 'sess-1', is_error: false, result: 'ok' },
  ])
  const s1 = track(new ClaudeSession(['-p']))
  await s1.send('first')
  s1.stop()

  const root2 = await installFakeClaude([
    { type: 'system', subtype: 'init', session_id: 'sess-2' },
    { type: 'result', subtype: 'success', session_id: 'sess-2', is_error: false, result: 'ok-2' },
  ])
  const s2 = track(new ClaudeSession(['-p', '--resume', 'sess-1']))
  const r = await s2.send('second')
  assert.equal(r.exitCode, 0)
  const argv = await readFile(join(root2, 'argv.log'), 'utf8')
  assert.match(argv, /--resume sess-1/)
  s2.stop()
})

test('send() on a dead session fails fast instead of hanging', async () => {
  await installFakeClaude([
    { type: 'result', subtype: 'success', is_error: false, result: 'ok' },
  ])
  const s = track(new ClaudeSession(['-p']))
  s.stop() // kill the engine before this turn — pod restart, OOM, etc.
  await new Promise((r) => setTimeout(r, 150)) // let the kill land
  const r = await s.send('anyone there?')
  assert.notEqual(r.exitCode, 0)
  assert.match(r.error ?? '', /not alive|exited|terminated|died|exec/i)
})

test('busy session rejects a concurrent send instead of interleaving stdin', async () => {
  const root = await mkdtemp(join(tmpdir(), 'cumora-claude-engine-'))
  tempDirs.push(root)
  const binDir = join(root, 'bin')
  await mkdir(binDir)
  const fake = join(binDir, 'claude')
  // Blocking fake: emits nothing, never exits — the first send stays
  // in flight (until stop()) while we probe the busy guard.
  await writeFile(fake, '#!/bin/sh\nsleep 30\n', 'utf8')
  await chmod(fake, 0o755)
  process.env.PATH = `${binDir}:${process.env.PATH ?? ''}`
  process.env.CUMORA_CLAUDE_CWD = root

  const s = track(new ClaudeSession(['-p']))
  const inFlight = s.send('long turn')
  const r2 = await s.send('sneak in')
  assert.equal(r2.exitCode, 1)
  assert.match(r2.error ?? '', /busy/)
  s.stop()
  const r1 = await inFlight
  assert.notEqual(r1.exitCode, 0) // killed mid-turn → non-zero settle
})
