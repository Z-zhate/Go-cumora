/**
 * Responses API stream-event reducer — extracted from `runAgentTurn` so it
 * can be unit-tested without dragging in the runtime client / DB pool /
 * Redis / OpenAI SDK boot graph.
 *
 * The reducer is intentionally tiny and side-effect-free: feed it events,
 * read the accumulated state. Every production bug we've fixed in this
 * code path (sub2api emitting `response.completed` with `output: []` while
 * tool calls did stream via `output_item.added`; drift between
 * pendingTools and the assistant-output replay items; partial-arguments
 * deltas with a lost final `.done` event) collapses to "a specific event
 * sequence" — exactly what unit tests cover well.
 */
import type { ResponseReasoningItem, ResponseStreamEvent } from 'openai/resources/responses/responses'

export const RESPONSE_STREAM_IDLE_TIMEOUT_MS = 4 * 60_000
export const RESPONSE_STREAM_WALL_TIMEOUT_MS = 6 * 60_000

export class ResponseStreamTimeoutError extends Error {
  constructor(
    readonly kind: 'idle' | 'wall',
    readonly timeoutMs: number,
  ) {
    super(`OpenAI response stream ${kind} timeout after ${timeoutMs}ms`)
    this.name = 'ResponseStreamTimeoutError'
  }
}

export interface PendingToolCall {
  call_id: string
  name: string
  arguments: string
}

export interface ResponseStreamState {
  pendingTools: Record<string, PendingToolCall>
  responseTextByPart: Map<string, string>
  responseId?: string
  responseStatus?: string
  /** Traced (truncation-safe) representation of `response.completed.output`,
   *  rendered eagerly via the optional `traceResponseOutputItem` callback
   *  so the observability event can stay small even when the underlying
   *  response carries giant tool outputs. */
  responseOutput: unknown[]
  responseUsage: unknown
  /** Sum of `usage.input_tokens + usage.output_tokens` from the
   *  `response.completed` event. The caller surfaces this to the per-turn
   *  75%-budget guard; reset every hop. */
  totalTokens: number
  /** Full `type==='reasoning'` response items in arrival order, kept
   *  verbatim (never renamed) for next-hop replay. The thinking-channel
   *  upstream 400s with "The reasoning_content in the thinking mode must
   *  be passed back to the API" when a hop's input drops the reasoning
   *  items an earlier hop produced — so unlike text, reasoning is part
   *  of the replay transcript, ordered BEFORE the hop's function_calls. */
  reasoningItems: unknown[]
}

export function newResponseStreamState(): ResponseStreamState {
  return {
    pendingTools: {},
    responseTextByPart: new Map<string, string>(),
    responseOutput: [],
    responseUsage: null,
    totalTokens: 0,
    reasoningItems: [],
  }
}

export interface ApplyStreamEventOptions {
  /** Optional mapper for `response.completed.output` items. The production
   *  caller passes `traceResponseOutputItem` to render each item into a
   *  truncation-safe shape for observability events. Tests can omit this
   *  to keep raw items, which makes assertions easier. */
  traceItem?: (item: unknown) => unknown
}

export interface ConsumeStreamOptions {
  /** Maximum silence between stream events. Once the HTTP stream has been
   *  established, the OpenAI SDK request timeout no longer protects every
   *  `for await` read; this bounds the no-progress case explicitly. */
  idleTimeoutMs?: number
  /** Maximum wall-clock time for one model hop stream, even if it dribbles
   *  occasional events. Agent tasks should continue in another hop, not pin
   *  a worker forever inside one response body. */
  wallTimeoutMs?: number
}

function abortStream(stream: AsyncIterable<ResponseStreamEvent>): void {
  const maybeAbort = (stream as unknown as { controller?: { abort?: () => void } }).controller?.abort
  if (typeof maybeAbort === 'function') {
    try {
      maybeAbort.call((stream as unknown as { controller?: unknown }).controller)
    } catch {
      // Best effort only. The caller is already failing the turn.
    }
  }
}

async function nextWithTimeout<T>(
  next: Promise<IteratorResult<T>>,
  timeoutMs: number,
  kind: 'idle' | 'wall',
): Promise<IteratorResult<T>> {
  let timer: ReturnType<typeof setTimeout> | null = null
  try {
    return await Promise.race([
      next,
      new Promise<IteratorResult<T>>((_, reject) => {
        timer = setTimeout(() => reject(new ResponseStreamTimeoutError(kind, timeoutMs)), timeoutMs)
      }),
    ])
  } finally {
    if (timer) clearTimeout(timer)
  }
}

export async function consumeResponseStream(
  stream: AsyncIterable<ResponseStreamEvent>,
  onEvent: (event: ResponseStreamEvent) => void,
  opts: ConsumeStreamOptions = {},
): Promise<void> {
  const idleTimeoutMs = opts.idleTimeoutMs ?? RESPONSE_STREAM_IDLE_TIMEOUT_MS
  const wallTimeoutMs = opts.wallTimeoutMs ?? RESPONSE_STREAM_WALL_TIMEOUT_MS
  const deadline = Date.now() + wallTimeoutMs
  const iterator = stream[Symbol.asyncIterator]()

  while (true) {
    const remainingWallMs = deadline - Date.now()
    if (remainingWallMs <= 0) {
      abortStream(stream)
      throw new ResponseStreamTimeoutError('wall', wallTimeoutMs)
    }
    const waitMs = Math.min(idleTimeoutMs, remainingWallMs)
    const timeoutKind = waitMs === remainingWallMs ? 'wall' : 'idle'
    let result: IteratorResult<ResponseStreamEvent>
    try {
      result = await nextWithTimeout(iterator.next(), waitMs, timeoutKind)
    } catch (err) {
      if (err instanceof ResponseStreamTimeoutError) abortStream(stream)
      throw err
    }
    if (result.done) return
    onEvent(result.value)
  }
}

/** Index of the collected reasoning item carrying `id`, or -1.
 *  Collected items rest as `unknown` on the state (they replay verbatim);
 *  each helper narrows with `typeof` / `in` at the touch point. Inbound
 *  events need no guard — the SDK's `ResponseStreamEvent` union already
 *  discriminates them. */
function reasoningIndexById(items: unknown[], id: string): number {
  for (let i = 0; i < items.length; i++) {
    const candidate = items[i]
    if (
      candidate !== null &&
      typeof candidate === 'object' &&
      'id' in candidate &&
      candidate.id === id
    ) {
      return i
    }
  }
  return -1
}

/** Insert a full reasoning item, or replace the earlier snapshot with the
 *  same `id` (the `done` / `completed` shape is canonical; the `added`
 *  snapshot is partial). Items without an id append in arrival order —
 *  never merged, never dropped. */
function upsertReasoningItem(state: ResponseStreamState, item: ResponseReasoningItem): void {
  const copy: Record<string, unknown> = { ...item }
  const id: unknown = copy.id
  if (typeof id === 'string' && id.length > 0) {
    const idx = reasoningIndexById(state.reasoningItems, id)
    if (idx >= 0) {
      state.reasoningItems[idx] = copy
      return
    }
  }
  state.reasoningItems.push(copy)
}

/** Entry a summary/content delta belongs to. When the matching
 *  `output_item.added` never arrived (dropped upstream), materialize a
 *  skeleton so the text still lands somewhere replayable instead of
 *  being silently lost. */
function reasoningEntryForDelta(state: ResponseStreamState, itemId: string): Record<string, unknown> {
  const idx = reasoningIndexById(state.reasoningItems, itemId)
  if (idx >= 0) {
    const existing = state.reasoningItems[idx]
    if (existing !== null && typeof existing === 'object' && !Array.isArray(existing)) {
      // Plain-object entry collected earlier; the keyed writes below need the record view.
      const entry: Record<string, unknown> = existing as Record<string, unknown>
      return entry
    }
  }
  const skeleton: Record<string, unknown> = { id: itemId, type: 'reasoning', summary: [] }
  state.reasoningItems.push(skeleton)
  return skeleton
}

/** The `summary` / `content` slot list of a collected entry, created on
 *  demand. Null when the stored shape is corrupt (left alone — the
 *  `completed` reconcile replaces it with the canonical item). */
function reasoningPartList(
  state: ResponseStreamState,
  itemId: string,
  key: 'summary' | 'content',
): unknown[] | null {
  const entry = reasoningEntryForDelta(state, itemId)
  const current: unknown = entry[key]
  if (current === undefined) {
    const fresh: unknown[] = []
    entry[key] = fresh
    return fresh
  }
  return Array.isArray(current) ? current : null
}

/** Delta semantics: append to the slot's text, creating the slot on
 *  first sight. */
function appendReasoningPartText(
  state: ResponseStreamState,
  itemId: string,
  key: 'summary' | 'content',
  index: number,
  delta: string,
  partType: string,
): void {
  const list = reasoningPartList(state, itemId, key)
  if (list === null) return
  const slot = list[index]
  if (
    slot !== null &&
    typeof slot === 'object' &&
    !Array.isArray(slot) &&
    'text' in slot &&
    typeof slot.text === 'string'
  ) {
    slot.text += delta
    return
  }
  list[index] = { type: partType, text: delta }
}

/** Done semantics: the event carries the canonical full text. */
function setReasoningPartText(
  state: ResponseStreamState,
  itemId: string,
  key: 'summary' | 'content',
  index: number,
  text: string,
  partType: string,
): void {
  const list = reasoningPartList(state, itemId, key)
  if (list === null) return
  const slot = list[index]
  if (slot !== null && typeof slot === 'object' && !Array.isArray(slot)) {
    // Slot written by an earlier delta; overwrite both fields with the canonical text.
    const writable: Record<string, unknown> = slot as Record<string, unknown>
    writable.type = partType
    writable.text = text
    return
  }
  list[index] = { type: partType, text }
}

/** Mutate `state` to reflect one Responses API stream event.
 *
 *  Defensive choices encoded here, all driven by real production failures:
 *  - `pendingTools` is keyed by `event.item.id ?? event.item.call_id` so
 *    later `function_call_arguments.delta` events (which carry `item_id`)
 *    can find the entry even when the item never got a real id.
 *  - `response.completed` BACK-FILLS `pendingTools` in case an
 *    `output_item.added` event was dropped upstream. For function_calls
 *    it does NOT populate a separate assistant-replay buffer —
 *    sub2api's OAuth path is known to emit completed events with
 *    `output: []` even when tool calls did stream, and the caller
 *    derives assistant-replay items from `pendingTools` (single source
 *    of truth) after the stream ends. Reasoning items ARE collected
 *    into `reasoningItems` (added → delta stitching → done/completed
 *    reconcile) because the thinking channel 400s when they are not
 *    passed back.
 *  - The back-fill merges by `call_id`: the streamed `added` entry and
 *    the `completed` entry for the SAME call can arrive under different
 *    keys (added keyed by one id shape, completed by another). Without
 *    the merge the executor runs the call twice — observed in prod as
 *    duplicated `cgpool reply` posts (empty quote-only bubbles) and
 *    doubled agent_events rows. `call_id` is the stable identity (it's
 *    what `function_call_output` matching uses), so same `call_id` under
 *    a different key is always the same call, never a new one.
 *  - Unknown event types fall through silently — Responses API gains new
 *    event types over time; we don't want a 500 because of one we don't
 *    yet care about. */
export function applyResponseStreamEvent(
  state: ResponseStreamState,
  event: ResponseStreamEvent,
  opts: ApplyStreamEventOptions = {},
): void {
  switch (event.type) {
    case 'response.created':
      state.responseId = event.response.id
      state.responseStatus = event.response.status
      break
    case 'response.output_text.delta': {
      const key = `${event.item_id}:${event.content_index}`
      state.responseTextByPart.set(key, (state.responseTextByPart.get(key) ?? '') + event.delta)
      break
    }
    case 'response.output_text.done': {
      const key = `${event.item_id}:${event.content_index}`
      state.responseTextByPart.set(key, event.text)
      break
    }
    case 'response.output_item.added':
      if (event.item.type === 'function_call') {
        state.pendingTools[event.item.id ?? event.item.call_id] = {
          call_id: event.item.call_id,
          name: event.item.name,
          arguments: event.item.arguments ?? '',
        }
      } else if (event.item.type === 'reasoning') {
        // Thinking-channel reasoning item, kept verbatim for next-hop
        // replay. The spread detaches from the SDK event object so later
        // delta-stitching writes here can't alias it.
        upsertReasoningItem(state, event.item)
      }
      break
    case 'response.output_item.done':
      if (event.item.type === 'reasoning') {
        // Canonical full item (post-deltas); replaces the partial `added`
        // snapshot when ids match.
        upsertReasoningItem(state, event.item)
      }
      break
    case 'response.reasoning_summary_part.added':
      appendReasoningPartText(state, event.item_id, 'summary', event.summary_index, event.part.text, 'summary_text')
      break
    case 'response.reasoning_summary_part.done':
      setReasoningPartText(state, event.item_id, 'summary', event.summary_index, event.part.text, 'summary_text')
      break
    case 'response.reasoning_summary_text.delta':
      appendReasoningPartText(state, event.item_id, 'summary', event.summary_index, event.delta, 'summary_text')
      break
    case 'response.reasoning_summary_text.done':
      setReasoningPartText(state, event.item_id, 'summary', event.summary_index, event.text, 'summary_text')
      break
    case 'response.reasoning_text.delta':
      appendReasoningPartText(state, event.item_id, 'content', event.content_index, event.delta, 'reasoning_text')
      break
    case 'response.reasoning_text.done':
      setReasoningPartText(state, event.item_id, 'content', event.content_index, event.text, 'reasoning_text')
      break
    case 'response.function_call_arguments.delta':
      if (state.pendingTools[event.item_id]) {
        state.pendingTools[event.item_id].arguments += event.delta
      }
      break
    case 'response.function_call_arguments.done':
      if (state.pendingTools[event.item_id]) {
        state.pendingTools[event.item_id].arguments = event.arguments
      }
      break
    case 'response.completed':
      state.responseStatus = event.response.status
      state.responseOutput = (event.response.output ?? []).map((item) =>
        opts.traceItem ? opts.traceItem(item) : item,
      )
      for (const item of event.response.output ?? []) {
        if (item.type === 'function_call') {
          const key = item.id ?? item.call_id
          if (key == null) continue
          // Same call streamed under a different key (added keyed by one
          // id shape, completed carrying another): merge, don't duplicate.
          // Executing both would post the reply twice.
          if (item.call_id != null) {
            for (const k of Object.keys(state.pendingTools)) {
              if (k !== key && state.pendingTools[k]?.call_id === item.call_id) {
                delete state.pendingTools[k]
              }
            }
          }
          state.pendingTools[key] = {
            call_id: item.call_id,
            name: item.name,
            arguments: item.arguments ?? '',
          }
        } else if (item.type === 'reasoning') {
          // Reconcile against stream-collected items: the completed shape
          // is canonical (post-deltas), so same-id entries are replaced;
          // items unseen mid-stream (no `added` event arrived) append.
          upsertReasoningItem(state, item)
        }
      }
      if (event.response.usage) {
        state.responseUsage = event.response.usage
        state.totalTokens = (event.response.usage.input_tokens ?? 0) +
                            (event.response.usage.output_tokens ?? 0)
      }
      break
    default:
      break
  }
}

/** Drain an async iterable of stream events into a fresh state. Convenience
 *  for callers that want the post-stream snapshot in one call. */
export async function reduceResponseStream(
  stream: AsyncIterable<ResponseStreamEvent>,
  opts: ApplyStreamEventOptions & ConsumeStreamOptions = {},
): Promise<ResponseStreamState> {
  const state = newResponseStreamState()
  await consumeResponseStream(stream, (event) => applyResponseStreamEvent(state, event, opts), opts)
  return state
}
