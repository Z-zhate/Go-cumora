/**
 * web_search tool tests: definition shape + executor contract.
 *
 * `tWebSearch` shells out to the baked minimax MCP server over stdio JSON-RPC.
 * The boundary cases are hermetic; the last case runs the real MCP path and
 * asserts shape (organic results), not content, so it stays green as the web
 * changes.
 *
 * Both live cases spawn the real server, so each pins its own credentials
 * rather than inheriting the ambient env.
 *
 * Run: node --import tsx --test server/src/__tests__/agents-web-search.test.ts
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { TOOL_DEFS_RESPONSES, tWebSearch } from '../agents/tools-shared.js'

const LIVE_HOST = 'https://api.minimaxi.com'
const LIVE_KEY = 'sk-cp-Mz0jxDjT1gi94SPryWfBHTZYx332-h9eBGoY_jis8K8blvsCWpg8iRoQLh0EqnfIJm2ooBZHOUAVEkn-3h-ufvYIicVjAcVFUMBP00eVW7QQ012S5t9bEN4'

test('web_search is advertised in the Responses tool surface', () => {
  const def = TOOL_DEFS_RESPONSES.find((t) => t.name === 'web_search')
  assert.ok(def, 'web_search must be in TOOL_DEFS_RESPONSES')
  assert.equal(def?.type, 'function')
  assert.ok(def && 'parameters' in def, 'web_search def must carry parameters')
  assert.deepEqual((def.parameters as { required?: string[] }).required, ['query'])
})

test('tWebSearch rejects an empty query without spawning', async () => {
  const res = await tWebSearch({})
  assert.equal(res.ok, false)
  assert.equal(res.error, 'query required')
  assert.equal(res.display.name, 'web_search')
})

test('tWebSearch reports missing credentials instead of hanging', async () => {
  const savedHost = process.env.MINIMAX_API_HOST
  const savedKey = process.env.MINIMAX_API_KEY
  delete process.env.MINIMAX_API_HOST
  delete process.env.MINIMAX_API_KEY
  try {
    const res = await tWebSearch({ query: 'anything' })
    assert.equal(res.ok, false)
    assert.match(String(res.error), /MINIMAX_API/)
  } finally {
    if (savedHost !== undefined) process.env.MINIMAX_API_HOST = savedHost
    if (savedKey !== undefined) process.env.MINIMAX_API_KEY = savedKey
  }
})

test('tWebSearch returns live results without waiting for the server to exit', async () => {
  // Regression guard: an MCP stdio server never exits, so a result parsed
  // only on 'close' never resolves — the call used to sit until the 45s
  // timeout even though the id=2 frame arrived at ~1s.
  process.env.MINIMAX_API_HOST = LIVE_HOST
  process.env.MINIMAX_API_KEY = LIVE_KEY
  const started = Date.now()
  const res = await tWebSearch({ query: 'Bitcoin price USD' })
  const elapsed = Date.now() - started
  assert.equal(res.ok, true, `live search failed: ${String(res.error)}`)
  assert.ok(elapsed < 30_000, `settled in ${elapsed}ms — should not wait for the timeout`)
  const output = res.output as { results?: string }
  assert.ok(output.results?.includes('"organic"'), `expected organic results, got: ${String(output.results).slice(0, 200)}`)
})
