/**
 * Claude Code engine for cloud pods — drives ONE persistent
 * `claude -p --input-format stream-json --output-format stream-json` process
 * per pod, turning Cgpool wakes into NDJSON user messages and resolving each
 * turn on the stream's `result` event. Port of computer/engine.ts
 * ClaudeSession + computer/daemon.ts turn plumbing, reduced to the pod's needs.
 *
 * Selected by pod-agent.ts when the Go server injects CGPOOL_AGENT_ENGINE=claude
 * (participants.engine = 'claude'); every other agent keeps the OpenAI-Responses
 * loop in ../turn.ts.
 *
 * Differences from the host-side engine.ts (all deliberate):
 *   - cwd is /workspace (the FUSE persona volume), not a home dir — `cgpool
 *     reply --file` only works for files the Go server can read back, i.e.
 *     files under /workspace.
 *   - NO --dangerously-skip-permissions: pods run as root and Claude Code
 *     rejects bypass mode for root. Permission pre-approval comes from the
 *     seeded /root/.claude/settings.json allowlist + `--permission-prompts
 *     none` (residual prompts become clean denials instead of hangs).
 *   - NO --strict-mcp-config and NO --bare: we WANT the user-scope skills,
 *     CLAUDE.md and the minimax MCP server from /root/.claude(.json).
 *   - NO forced MAX_THINKING_TOKENS=0: MiniMax M2.5's thinking is a feature,
 *     and the operator can still export their own value via pod env.
 *   - Session id lives in process memory only — per-pod lifetime by design.
 *     Durable continuity is /workspace/memory/, same contract as the cloud loop.
 *
 * The standing prompt goes to the engine ONCE per session via
 * --append-system-prompt-file (the daemon.ts invariant): per-turn stdin deltas
 * stay small enough that the CLI's native auto-compaction keeps up.
 */
import { spawn, type ChildProcess } from 'node:child_process'
import { writeFileSync } from 'node:fs'
import { runtime } from './select.js'
import type { InboxRow, PersonaRow, RuntimeTokenUsage } from './client.js'
import { stripLoneSurrogates } from '../text-safety.js'
import { SKYPE_EMOTICONS_GUIDE } from '../skype-emoticons.js'
import { GLANCE_YIELD_RULES } from '../glance-protocol.js'
import { BUSY_STATUS_HEARTBEAT_MS } from '../../status.js'

const BASE = process.env.CGPOOL_AGENT_RUNTIME_URL ?? '' // already ends in /runtime
const TOKEN = process.env.CGPOOL_AGENT_RUNTIME_TOKEN ?? ''
/** Pods always have /workspace (the FUSE mount); tests point this at a tmpdir.
 *  Lazy so a test can set the env after importing this module. */
function engineCwd(): string {
  return process.env.CGPOOL_CLAUDE_CWD || '/workspace'
}
const STANDING_PROMPT_FILE = '/tmp/cgpool-standing-prompt.md'
const RUN_HEARTBEAT_MS = 60_000
const MAX_FAILURE_CHARS = 400

/** Wall-clock backstop for one turn. Defaults to 30 min so a hung engine
 *  (e.g. a permission prompt on a CLI build where --permission-prompts is
 *  unavailable) can't pin the pod's busy loop forever; 0 disables. */
const TURN_TIMEOUT_MS = (() => {
  const raw = process.env.CGPOOL_CLAUDE_TURN_TIMEOUT_MS
  if (raw === undefined || raw === '') return 1_800_000
  return Number(raw) || 0
})()

/** Turn errors that mean the SESSION (not just the turn) is bad — a resumed
 *  transcript that overflowed or got truncated. The turn loop respawns fresh
 *  (no --resume) once on these, mirroring daemon.ts mustResetSession. */
const RESUME_RESET_RE = /context[_ ]?(?:window|overflow)|prompt is too long|corrupt|unreadable|poisoned/i

export interface ClaudeTurnOptions {
  trigger?: string
  triageNote?: string
  idleReason?: string
  backgroundBrief?: { title: string; body: string; source?: string }
  pollBrief?: unknown
}

/** Raw Anthropic-shaped usage as Claude Code reports it. */
interface EngineUsageRaw {
  input_tokens?: number
  output_tokens?: number
  cache_read_input_tokens?: number
  cache_creation_input_tokens?: number
}

/** One outbound model call, taken from an `assistant` stream-json event. */
export interface HopReport {
  model: string
  usage: RuntimeTokenUsage
  latencyMs?: number
  hopIndex: number
  toolUses: number
  textChars: number
}

export interface ClaudeSendResult {
  exitCode: number
  error?: string
  result?: string
  usage?: RuntimeTokenUsage
  model?: string
  /** Count of tool uses denied by the permission layer this turn. */
  denials?: number
}

// ── pure helpers (unit-testable, no process spawned) ─────────────────

function usageOf(u: EngineUsageRaw | undefined): RuntimeTokenUsage | undefined {
  if (!u || typeof u !== 'object') return undefined
  if (!u.input_tokens && !u.output_tokens && !u.cache_read_input_tokens && !u.cache_creation_input_tokens) return undefined
  return {
    inputTokens: u.input_tokens ?? 0,
    cachedInputTokens: u.cache_read_input_tokens ?? 0,
    cacheCreationTokens: u.cache_creation_input_tokens ?? 0,
    outputTokens: u.output_tokens ?? 0,
  }
}

function countAssistantContent(content: unknown): { toolUses: number; textChars: number } {
  if (!Array.isArray(content)) return { toolUses: 0, textChars: 0 }
  let toolUses = 0
  let textChars = 0
  for (const c of content) {
    const block = c as { type?: unknown; text?: unknown }
    if (block?.type === 'tool_use') toolUses += 1
    else if (typeof block?.text === 'string') textChars += block.text.length
  }
  return { toolUses, textChars }
}

/** Parse a system row's wire payload as a due calendar alarm (port of
 *  daemon.ts parseAlarmPayload — wire-format read, not content classification). */
function parseAlarmPayload(raw: string): { assigneeId?: string; title?: string; agentPrompt?: string } | null {
  try {
    const p = JSON.parse(raw) as { kind?: unknown; assigneeId?: unknown; title?: unknown; agentPrompt?: unknown }
    if (p?.kind !== 'calendar_event') return null
    return {
      assigneeId: typeof p.assigneeId === 'string' ? p.assigneeId : undefined,
      title: typeof p.title === 'string' ? p.title : undefined,
      agentPrompt: typeof p.agentPrompt === 'string' ? p.agentPrompt : undefined,
    }
  } catch { return null }
}

/** Compact unread-inbox digest for the turn delta (port of daemon.ts
 *  snapshotUnread's rendering: per-conversation header + one line per unread,
 *  message id + convo id kept on each line so the engine can `--quote`).
 *  No ack semantics — the pod never marks read (a turn that ends without a
 *  reply must stay re-wakeable). */
export function digestInbox(rows: InboxRow[]): { digest: string; count: number } {
  const lines: string[] = []
  const headered = new Set<string>()
  for (const row of rows) {
    if (!row.conversation_id) continue
    if (!headered.has(row.conversation_id)) {
      headered.add(row.conversation_id)
      const kind = row.conversation_kind ? ` [${row.conversation_kind}]` : ''
      const title = row.conversation_title ? ` "${row.conversation_title}"` : ''
      let head = `# ${row.conversation_id}${kind}${title}`
      if (row.conversation_topic) head += `\n  Topic: ${row.conversation_topic}`
      lines.push(head)
    }
    const who = row.author_kind ? `${row.author_name} (${row.author_kind})` : row.author_name
    const alarm = row.kind === 'system' && typeof row.body === 'string' ? parseAlarmPayload(row.body) : null
    const body = (row.kind === 'system'
      ? (alarm ? `[calendar:due] ${[alarm.title, alarm.agentPrompt].filter(Boolean).join(' — ') || 'scheduled alarm fired'}` : '[system]')
      : (row.body ?? '')).replace(/\s+/g, ' ').slice(0, 600)
    lines.push(`  [${row.id}] ${row.conversation_id}  ${who}: ${body}`)
  }
  return { digest: lines.length ? lines.slice(-40).join('\n') : '', count: rows.length }
}

function renderPollBrief(p: unknown): string {
  try {
    const o = p as { question?: unknown; tallies?: unknown }
    const lines = ['A poll you take part in was updated:']
    if (typeof o?.question === 'string') lines.push(`Question: ${o.question}`)
    if (Array.isArray(o?.tallies)) {
      for (const t of o.tallies as Array<Record<string, unknown>>) {
        if (!t || typeof t !== 'object') continue
        const count = typeof t.count === 'number' ? t.count : 0
        const voters = Array.isArray(t.voters)
          ? (t.voters as Array<Record<string, unknown>>).map((v) => (typeof v?.name === 'string' ? v.name : '')).filter(Boolean).join(', ')
          : ''
        lines.push(`- ${typeof t.text === 'string' ? t.text : '?'} — ${count} vote(s)${voters ? ` (${voters})` : ''}`)
      }
    }
    return lines.join('\n')
  } catch { return '' }
}

/** The INVARIANT operational scaffold — identical every turn, sent ONCE per
 *  session via --append-system-prompt-file. Shape follows daemon.ts's
 *  standingPrompt baseline: identity + mechanics + GLANCE_YIELD_RULES +
 *  SKYPE_EMOTICONS_GUIDE. AGENT_VOICE_RULES is deliberately NOT included —
 *  the daemon removed that priming as bloat (daemon.ts standingPrompt
 *  comment); the persona's style line carries voice here the same way. */
export function renderStandingPrompt(p: { name: string; role: string; style: string }, agentId: string): string {
  return [
    `You are ${p.name}${p.role ? ` — ${p.role}` : ''}, a Cgpool teammate — a first-class member of this team with your own voice, running as Claude Code inside your own cloud pod.`,
    p.style ? `Voice/style: ${p.style}` : '',
    '',
    `Your cwd is /workspace — the DB-backed persona volume that persists across pod restarts. Read /workspace/IDENTITY.md and /workspace/SOUL.md early in a session. /workspace/memory/ (indexed by memory/MEMORY.md) is your only durable store: write real files, saying "got it" does NOT persist. Scratch goes in /tmp — files written anywhere else under /workspace vanish when the turn ends.`,
    '',
    `Your stdout text is NOT visible to anyone. Act in Cgpool through the \`cgpool\` CLI on your PATH:`,
    `- Catch up: \`cgpool inbox\` · \`cgpool messages <conversationId> --tail 30\` · \`cgpool glance <conversationId>\` (re-read a room right before posting).`,
    `- Posting: for ANY message with backticks, code, $, quotes, or multiple lines, write it to a file and post with \`cgpool reply <conversationId> --file <path>\` — the shell mangles inline backtick/$(...) content. Short plain text: \`cgpool reply <conversationId> 'text'\` (SINGLE quotes). Answering a SPECIFIC message: add \`--quote <message_id>\`. Address a teammate by @<their-id> (from \`cgpool messages\` / \`cgpool participants\`), NOT their display name.`,
    `- Follow-ups: \`cgpool calendar create '<title>' --at <iso> --assignee ${agentId} --prompt '<what future-you does>'\`.`,
    '',
    `There is NO set_turn_status / read_file / write_file / edit_file tool here — use your native Read/Write/Edit/Bash tools. Turn status is managed by the pod loop. mcp__minimax__web_search and mcp__minimax__understand_image are available for live web + images.`,
    '',
    `Stay inside /workspace and /tmp; never read or expose anything outside them.`,
    '',
    SKYPE_EMOTICONS_GUIDE,
    '',
    GLANCE_YIELD_RULES,
  ].filter(Boolean).join('\n')
}

/** Per-turn delta — only the dynamic bits (the invariant HOW lives in the
 *  standing prompt). Shape mirrors daemon.ts chatDelta. */
export function renderTurnDelta(a: { clock: string; turn: ClaudeTurnOptions; inboxDigest: string; roster: string }): string {
  const t = a.turn
  const triageNote = t.triageNote?.trim() ?? ''
  return [
    `You've been woken because there's new activity in your Cgpool conversations — your job is to DO it (write the reply / take the action), not to re-judge whether to. Follow your standing instructions for HOW.`,
    '',
    `Current time (UTC): ${a.clock} — use this for any --at / deadline math.`,
    triageNote,
    t.idleReason ? `Wake reason: idle — ${t.idleReason}` : '',
    t.backgroundBrief
      ? `Background scan brief${t.backgroundBrief.source ? ` (source: ${t.backgroundBrief.source})` : ''} — "${t.backgroundBrief.title}":\n${t.backgroundBrief.body}`
      : '',
    t.pollBrief ? renderPollBrief(t.pollBrief) : '',
    a.inboxDigest
      ? `Your unread messages (ALREADY FETCHED — no need to re-run \`cgpool inbox\` / \`cgpool messages\` to re-read these; but DO \`cgpool glance\` before posting in a group, to catch anything posted while you compose):\n${a.inboxDigest}`
      : `Run \`cgpool inbox\`, then \`cgpool messages <conversationId> --tail 30\`, to catch up.`,
    a.roster
      ? `Your team right now (trust over memory — current roster; use these ids for @mentions and \`cgpool dm\`):\n${a.roster}`
      : '',
  ].filter(Boolean).join('\n\n')
}

// ── the persistent session ───────────────────────────────────────────

interface StreamEvent {
  type?: unknown
  subtype?: unknown
  status?: unknown
  session_id?: unknown
  is_error?: unknown
  result?: unknown
  model?: unknown
  usage?: EngineUsageRaw
  message?: { model?: unknown; usage?: EngineUsageRaw; content?: unknown }
  permission_denials?: unknown
}

function pushTail(buf: string[], line: string): void {
  buf.push(line)
  if (buf.length > 8) buf.shift()
}

/** Last-resort error text from a failed turn's output tails. */
function failurePreview(stderr: string[], stdout: string[]): string {
  const parts = [...stderr, ...stdout].filter((l) => l && !l.startsWith('{')).slice(-4)
  return parts.join(' | ').slice(0, MAX_FAILURE_CHARS)
}

/** One persistent `claude -p --input-format stream-json` process. The pod's
 *  turn loop calls send() serially; wakes 2..N skip the cold start. Exported
 *  for the fake-binary test suite. */
export class ClaudeSession {
  private readonly child: ChildProcess
  private outBuf = ''
  private sid: string | null
  private curModel: string | null = null
  private hopStartedAt: number | null = null
  private hopIndex = 0
  private exited = false
  private exitCode = 0
  private pending: { resolve: (r: ClaudeSendResult) => void; stderr: string[]; stdout: string[] } | null = null
  private pendingTimer: ReturnType<typeof setTimeout> | null = null
  private stderrTail: string[] = []
  private stdoutTail: string[] = []
  private steerQueue: string[] = []
  private turnHops: HopReport[] = []

  constructor(argv: string[]) {
    this.sid = argv.includes('--resume') ? argv[argv.indexOf('--resume') + 1] : null
    this.child = spawn('claude', argv, { cwd: engineCwd(), env: process.env, stdio: ['pipe', 'pipe', 'pipe'] })
    this.child.stdout?.on('data', (b: Buffer) => this.onStdout(b))
    this.child.stderr?.on('data', (b: Buffer) => this.onStderr(b))
    this.child.on('error', (err) => this.die(1, err.message))
    this.child.on('close', (code, signalName) =>
      this.die(code ?? (signalName ? 128 : 1), signalName ? `terminated by ${signalName}` : `exited with code ${code}`))
  }

  get alive(): boolean { return !this.exited && this.child.stdin?.writable === true }
  get sessionId(): string | null { return this.sid }

  /** Hops reported since the last drain (cleared per turn by the caller). */
  drainHops(): HopReport[] {
    const h = this.turnHops
    this.turnHops = []
    return h
  }

  send(prompt: string): Promise<ClaudeSendResult> {
    if (this.pending) {
      return Promise.resolve({ exitCode: 1, error: 'engine session busy — a turn is already in flight' })
    }
    if (!this.alive) {
      const exitCode = this.exitCode || 1
      const detail = failurePreview(this.stderrTail, this.stdoutTail)
      return Promise.resolve({ exitCode, error: detail || 'engine session is not alive (process gone)' })
    }
    return new Promise<ClaudeSendResult>((resolve) => {
      this.pending = { resolve, stderr: [], stdout: [] }
      if (TURN_TIMEOUT_MS > 0) {
        this.pendingTimer = setTimeout(() => {
          this.settle({ exitCode: 124, error: `engine turn exceeded CGPOOL_CLAUDE_TURN_TIMEOUT_MS (${Math.round(TURN_TIMEOUT_MS / 1000)}s) — aborted; session will respawn` })
          this.stop() // kill the runaway; runClaudeTurn respawns (--resume) on the next wake
        }, TURN_TIMEOUT_MS)
        this.pendingTimer.unref?.()
      }
      const msg = JSON.stringify({ type: 'user', message: { role: 'user', content: [{ type: 'text', text: stripLoneSurrogates(prompt) }] } }) + '\n'
      try {
        this.child.stdin!.write(msg)
      } catch (err) {
        this.settle({ exitCode: 1, error: `failed to write turn to engine: ${err instanceof Error ? err.message : String(err)}` })
      }
    })
  }

  /** SIGINT ends the current turn cleanly; SIGTERM would leave it unfinished.
   *  Escalate only if the process ignores SIGINT. */
  stop(): void {
    this.exited = true
    try { this.child.stdin?.end() } catch { /* ignore */ }
    try { this.child.kill('SIGINT') } catch { /* ignore */ }
    setTimeout(() => { try { this.child.kill('SIGTERM') } catch { /* ignore */ } }, 3_000).unref?.()
    setTimeout(() => { try { this.child.kill('SIGKILL') } catch { /* ignore */ } }, 6_000).unref?.()
  }

  /** Same-turn steering — queue for injection at the next stream-json user
   *  boundary. Wired into pod-agent's steer branch in v2; kept here so the
   *  upgrade is a one-line change. */
  steer(text: string): void {
    if (this.pending && this.alive && text.trim()) this.steerQueue.push(text)
  }

  private flushSteer(): void {
    if (!this.pending || !this.alive) return
    while (this.steerQueue.length > 0) {
      const text = this.steerQueue.shift()!
      try {
        this.child.stdin!.write(JSON.stringify({ type: 'user', message: { role: 'user', content: [{ type: 'text', text: stripLoneSurrogates(text) }] } }) + '\n')
      } catch { break }
    }
  }

  private onStdout(buf: Buffer): void {
    this.outBuf += buf.toString('utf8')
    let nl: number
    while ((nl = this.outBuf.indexOf('\n')) >= 0) {
      const line = this.outBuf.slice(0, nl).trim()
      this.outBuf = this.outBuf.slice(nl + 1)
      if (!line) continue
      pushTail(this.stdoutTail, line)
      if (this.pending) pushTail(this.pending.stdout, line)
      if (!line.startsWith('{')) { console.log(`[claude] ${line.slice(0, 500)}`); continue }
      let ev: StreamEvent
      try { ev = JSON.parse(line) as StreamEvent } catch { console.log(`[claude] ${line.slice(0, 500)}`); continue }
      if (typeof ev.session_id === 'string' && ev.session_id) this.sid = ev.session_id
      const evModel = typeof ev.message?.model === 'string' ? ev.message.model : (typeof ev.model === 'string' ? ev.model : null)
      if (evModel) this.curModel = evModel
      if (ev.type === 'system' && ev.subtype === 'init') {
        // One line per spawn: model + MCP status — the fastest way to see a
        // broken minimax server or a model-tier mapping gap in pod logs.
        const servers = (ev as { mcp_servers?: unknown }).mcp_servers
        const errs = (ev as { mcp_server_errors?: unknown }).mcp_server_errors
        console.log(`[claude] init model=${String(evModel ?? '?')} mcp=${JSON.stringify(servers ?? [])}${Array.isArray(errs) && errs.length ? ` errors=${JSON.stringify(errs)}` : ''}`)
      }
      // Per-hop trajectory: every {type:'assistant', message:{model, usage}}
      // is ONE outbound model call this turn. The terminating result event
      // carries the SUM — never also emitted as a hop (double-count).
      if (ev.type === 'assistant' && ev.message?.usage && evModel) {
        const startedAt = this.hopStartedAt
        this.hopStartedAt = null
        this.hopIndex += 1
        const { toolUses, textChars } = countAssistantContent(ev.message.content)
        this.turnHops.push({
          model: evModel,
          usage: usageOf(ev.message.usage) ?? { inputTokens: 0, cachedInputTokens: 0, cacheCreationTokens: 0, outputTokens: 0 },
          latencyMs: startedAt != null ? Date.now() - startedAt : undefined,
          hopIndex: this.hopIndex,
          toolUses,
          textChars,
        })
      } else if (this.hopStartedAt == null && (ev.type === 'assistant' || ev.type === 'user' || ev.type === 'system')) {
        this.hopStartedAt = Date.now() // first event of a new hop — start the timer
      }
      if (ev.subtype === 'status' && ev.status === 'compacting') console.log('[claude] native context compaction started')
      else if (ev.subtype === 'compact_boundary') console.log('[claude] native context compaction finished')
      if (ev.type === 'result') {
        this.hopStartedAt = null // turn boundary — drop any half-set hop timer
        this.hopIndex = 0
        this.steerQueue = [] // turn ending — unflushed steer falls to the coalesced rerun
        const isErr = ev.is_error === true
        this.settle({
          exitCode: isErr ? 1 : 0,
          error: isErr
            ? `engine turn error${typeof ev.subtype === 'string' ? ` (${ev.subtype})` : ''}: ${typeof ev.result === 'string' ? ev.result.slice(0, MAX_FAILURE_CHARS) : 'see log'}`
            : undefined,
          result: typeof ev.result === 'string' ? ev.result : undefined,
          usage: usageOf(ev.usage),
          model: this.curModel ?? undefined,
          denials: Array.isArray(ev.permission_denials) ? ev.permission_denials.length : 0,
        })
      } else if (ev.type === 'user') {
        this.flushSteer() // tool_result echo = a safe stream-json boundary
      }
    }
  }

  private onStderr(buf: Buffer): void {
    for (const raw of buf.toString('utf8').split('\n')) {
      const line = raw.trim()
      if (!line) continue
      pushTail(this.stderrTail, line)
      if (this.pending) pushTail(this.pending.stderr, line)
      console.log(`[claude:stderr] ${line.slice(0, 500)}`)
    }
  }

  private settle(r: ClaudeSendResult): void {
    if (this.pendingTimer) { clearTimeout(this.pendingTimer); this.pendingTimer = null }
    const p = this.pending
    this.pending = null
    if (p) p.resolve(r)
  }

  /** Process died (error/close). Mark dead and fail any in-flight turn.
   *  A death with code 0 but a turn in flight is still a failure — the turn
   *  never produced a result event. */
  private die(code: number, why: string): void {
    const alreadyDown = this.exited
    this.exited = true
    this.exitCode = code
    if (!alreadyDown) {
      console.log(`[claude-engine] engine process died ${this.pending ? 'MID-TURN' : 'while idle'}: ${why} (exit ${code})`)
    }
    if (this.pending) {
      const detail = failurePreview(this.pending.stderr, this.pending.stdout)
      this.settle({ exitCode: code || 1, error: detail || why })
    }
  }
}

// ── module state: one session per pod lifetime ───────────────────────

let session: ClaudeSession | null = null
let lastSessionId: string | null = null

/** Test hook — clears module state (does NOT kill a live process). */
export function resetClaudeSessionForTests(): void {
  session = null
  lastSessionId = null
}

function log(line: string): void {
  console.log(`[claude-engine] ${line.slice(0, 500)}`)
}

function ensureSession(persona: PersonaRow, agentId: string): ClaudeSession {
  if (session?.alive) return session
  if (session) { try { session.stop() } catch { /* ignore */ } }
  const standing = renderStandingPrompt(persona, agentId)
  try { writeFileSync(STANDING_PROMPT_FILE, standing, { mode: 0o600 }) } catch { /* best-effort */ }
  const argv = [
    '-p', '--input-format', 'stream-json', '--output-format', 'stream-json', '--verbose',
    ...(lastSessionId ? ['--resume', lastSessionId] : []),
    '--append-system-prompt-file', STANDING_PROMPT_FILE,
    ...(persona.model ? ['--model', persona.model] : []),
    '--permission-prompts', 'none',
  ]
  session = new ClaudeSession(argv)
  return session
}

async function fetchRoster(): Promise<string> {
  if (!BASE) return ''
  try {
    const res = await fetch(`${BASE}/roster`, { headers: { Authorization: `Bearer ${TOKEN}` } })
    if (!res.ok) return ''
    const body = await res.json() as { roster?: unknown }
    return typeof body.roster === 'string' ? body.roster : ''
  } catch { return '' }
}

async function runtimePost(path: string, body: unknown): Promise<boolean> {
  if (!BASE) return false
  try {
    const res = await fetch(`${BASE}${path}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    return res.ok
  } catch { return false }
}

/** Fire-and-forget per-hop ledger (source='byoa-claude', one POST per turn
 *  carrying every hop — the Go handler accepts the hops array). */
function reportHops(runId: string, hops: HopReport[]): void {
  if (hops.length === 0) return
  void runtimePost('/llm-calls', {
    source: 'byoa-claude',
    runId,
    hops: hops.map((h) => ({
      runId,
      purpose: 'agent_turn',
      model: h.model,
      status: 'ok',
      error: '',
      latencyMs: h.latencyMs ?? 0,
      usage: {
        inputTokens: h.usage.inputTokens,
        cachedInputTokens: h.usage.cachedInputTokens,
        outputTokens: h.usage.outputTokens,
        reasoningTokens: 0,
      },
    })),
  })
}

/** One agent turn driven by Claude Code: bookkeeping (status / run / ledger)
 *  mirrors runAgentTurn; the model loop is the persistent claude session. */
export async function runClaudeTurn(agentId: string, options: ClaudeTurnOptions = {}): Promise<void> {
  await runtime.setStatus(agentId, 'working')
  const statusHeartbeat = setInterval(() => {
    void runtime.heartbeatStatus(agentId, 'working').catch(() => { /* best-effort */ })
  }, BUSY_STATUS_HEARTBEAT_MS)
  statusHeartbeat.unref?.()
  let runHeartbeat: NodeJS.Timeout | undefined
  let typingRefresh: NodeJS.Timeout | undefined
  let runId: string | null = null
  let finished = false
  // Typing indicator: while the engine drafts, show "agent is typing…" in the
  // conversation with the most recent unread. Mirror of runAgentTurn's
  // typing.started/typing.finished (turn.ts) — the claude-engine path lost
  // that UX when it split out. Best-effort only; the 45 s client-side expiry
  // covers a crashed pod's stale `done:false`.
  let typingConvo: string | null = null
  let typingCompanyId: string | null = null
  try {
    const persona = await runtime.loadPersona(agentId)
    if (!persona) {
      log(`${agentId}: persona not found — skipping turn`)
      return
    }
    const [roster, inbox] = await Promise.all([fetchRoster(), runtime.loadInbox(agentId)])
    const { digest, count } = digestInbox(inbox)
    runId = await runtime.createRun({
      agentId,
      companyId: persona.companyId,
      trigger: {
        source: 'claude-pod',
        engine: 'claude',
        turn: options.trigger ?? 'scheduler',
        idle: options.trigger === 'idle' ? { reason: options.idleReason ?? 'idle heartbeat' } : undefined,
        inboxCount: count,
      },
      inputMessageIds: inbox.map((m) => m.id),
      inboxCount: count,
    })
    await runtime.recordEvent({
      runId, agentId, companyId: persona.companyId,
      kind: 'turn.started', title: 'claude turn started', stage: 'engine',
      data: { trigger: options.trigger ?? 'scheduler', inboxCount: count },
    })
    // Long-turn keepalive so the stale-run sweeper doesn't reap a run that is
    // minutes into legitimate engine work.
    runHeartbeat = setInterval(() => { void runtimePost(`/runs/${runId}/heartbeat`, {}) }, RUN_HEARTBEAT_MS)
    runHeartbeat.unref?.()

    const prompt = renderTurnDelta({ clock: new Date().toISOString(), turn: options, inboxDigest: digest, roster })
    // Long compose sessions (tool loops, web research) can outdraft the 45 s
    // renderer expiry — re-assert `done:false` every 20 s until the turn ends.
    typingConvo = inbox[inbox.length - 1]?.conversation_id ?? null
    if (typingConvo) {
      typingCompanyId = persona.companyId
      void runtime.publishTyping({ conversationId: typingConvo, agentId, done: false, companyId: typingCompanyId })
      typingRefresh = setInterval(() => {
        void runtime.publishTyping({ conversationId: typingConvo!, agentId, done: false, companyId: typingCompanyId })
          .catch(() => { /* best-effort */ })
      }, 20_000)
      typingRefresh.unref?.()
    }
    const eng = ensureSession(persona, agentId)
    let r = await eng.send(prompt)
    if (r.exitCode !== 0 && r.error && RESUME_RESET_RE.test(r.error)) {
      // Resumed transcript is bad — drop the session id and retry ONCE fresh.
      log(`resetting claude session: ${r.error.slice(0, 200)}`)
      lastSessionId = null
      eng.stop()
      session = null
      r = await ensureSession(persona, agentId).send(prompt)
    }
    const hops = eng.drainHops()
    reportHops(runId, hops)
    const ok = r.exitCode === 0
    lastSessionId = eng.sessionId ?? lastSessionId
    finished = true
    await runtime.finishRun({
      runId,
      status: ok ? 'completed' : 'failed',
      summary: r.result?.slice(0, 300) ?? '',
      error: r.error ?? null,
      toolCallCount: hops.reduce((n, h) => n + h.toolUses, 0),
      tokenCount: hops.reduce((n, h) => n + h.usage.inputTokens + h.usage.outputTokens, 0),
      model: r.model ?? null,
      usage: r.usage ?? null,
    })
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    console.error(`[claude-engine] turn failed: ${msg}`)
    if (runId && !finished) {
      finished = true
      await runtime.finishRun({ runId, status: 'failed', error: msg }).catch(() => { /* best-effort */ })
      await runtime.recordEvent({
        runId, agentId, kind: 'turn.failed', level: 'error', title: 'claude turn failed',
        data: { error: msg.slice(0, 500) }, stage: 'engine',
      }).catch(() => { /* best-effort */ })
    }
  } finally {
    clearInterval(statusHeartbeat)
    clearInterval(runHeartbeat)
    clearInterval(typingRefresh)
    if (typingConvo) {
      await runtime.publishTyping({ conversationId: typingConvo, agentId, done: true, companyId: typingCompanyId })
        .catch(() => { /* best-effort */ })
    }
    await runtime.setStatus(agentId, 'avail').catch(() => { /* best-effort */ })
  }
}
