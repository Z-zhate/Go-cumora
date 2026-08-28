#!/usr/bin/env node
/**
 * Node/Go REST + runtime differential harness.
 *
 * Example (the two servers must use separate Redis logical DBs):
 *   node scripts/differential.mjs \
 *     --node http://127.0.0.1:5181 \
 *     --go http://127.0.0.1:8787 \
 *     --token "$SESSION" --company personal \
 *     --conversation allhands-391df277-7
 *
 * Node human API paths are prefixed with /api; Go exposes both / and /api.
 * Runtime paths are /runtime on both. Dynamic values are deliberately
 * reduced to JSON shape: this catches missing fields/statuses without
 * producing false positives for ids/timestamps from separate processes.
 */

const args = process.argv.slice(2).reduce((out, raw, i, all) => {
  if (!raw.startsWith('--')) return out
  const key = raw.slice(2).split('=', 1)[0]
  out[key] = raw.includes('=') ? raw.slice(raw.indexOf('=') + 1) : (all[i + 1]?.startsWith('--') ? '' : (all[i + 1] ?? ''))
  return out
}, {})

if (!args.node || !args.go || !args.token) {
  console.error('usage: differential.mjs --node URL --go URL --token SESSION [--company ID --conversation ID]')
  process.exit(2)
}

const company = args.company || ''
const conversation = args.conversation || ''
const rest = [
  '/me', '/auth/me', '/participants', '/conversations',
  ...(conversation ? [`/conversations/${conversation}/messages`, `/conversations/${conversation}/messages/missing/replies`, `/conversations/${conversation}/convene`] : []),
  '/boards', '/calendar/events', '/uploads/capabilities', '/me/quota',
  '/public/signup-config', '/devtools/capabilities', '/search?q=__differential_never__',
]
const runtime = [
  ['/runtime/persona', 'GET'], ['/runtime/inbox', 'GET'],
  ['/runtime/system-prompt', 'GET'], ['/runtime/roster', 'GET'],
  ['/runtime/agenda', 'GET'],
  ...(conversation ? [['/runtime/context', 'POST', { conversationIds: [conversation] }]] : []),
]

// --full adds non-destructive route and malformed-input probes. Mutating
// endpoints receive invalid bodies or missing IDs, so the matrix does not
// alter the shared PostgreSQL fixture while still checking method/status/error
// parity across every major router family.
const fullProbes = [
  ['/livez', 'GET'], ['/health', 'GET'], ['/og', 'GET'], ['/metrics', 'GET'],
  ['/auth/start/unknown', 'GET'], ['/auth/callback/unknown', 'GET'],
  ['/computers/missing', 'GET'], ['/agents/missing', 'GET'], ['/agents/missing/autonomy', 'GET'],
  ['/participants', 'GET'], ['/documents', 'GET'], ['/documents/missing', 'GET'],
  ['/boards', 'GET'], ['/boards/missing', 'GET'], ['/calendar/events', 'GET'],
  ['/calendar/events/missing', 'GET'], ['/calendar/events/missing/dispatches', 'GET'],
  ['/polls/missing/vote', 'GET'], ['/polls/missing/close', 'GET'], ['/messages/missing/reactions', 'GET'],
  ['/email/missing/html', 'GET'], ['/peek/agent-chats', 'GET'], ['/peek/agent-chats/missing/messages', 'GET'],
  ['/convene/missing/transcript', 'GET'], ['/shipping/missing', 'GET'], ['/devtools/agent-workspace', 'GET'],
  ['/agents/observability/runs', 'GET'], ['/agents/observability/triage', 'GET'], ['/agents/observability/llm-spend', 'GET'],
  ['/me/preferences', 'GET'], ['/agents/autonomy', 'GET'], ['/search', 'GET'],
  ['/projects', 'GET'], ['/projects/missing', 'GET'], ['/cards/missing', 'GET'],
  ['/conversations/missing/topic', 'GET'], ['/conversations/missing/title', 'POST'],
  ['/conversations/missing/pin', 'POST'], ['/conversations/missing/mute', 'POST'],
  ['/conversations/missing/members', 'POST'], ['/conversations/missing/leave', 'POST'],
  ['/conversations/missing/typing', 'POST'], ['/conversations/missing/read', 'POST'],
  ['/admin/me', 'GET'], ['/admin/settings', 'GET'], ['/admin/users', 'GET'], ['/admin/stats', 'GET'],
  ['/admin/observability/llm', 'GET'], ['/admin/observability/llm/calls', 'GET'],
  ['/companies/missing/invitations', 'GET'], ['/companies/missing/invitations', 'POST'],
  ['/uploads/presign', 'POST', {}], ['/uploads/refresh-url', 'POST', {}], ['/uploads/missing', 'GET'],
  ['/invitations/missing-token', 'GET'], ['/devtools/agent-workspace/file', 'GET'],
]

const mutationProbes = [
  ['/auth/apple/native', 'POST', {}], ['/companies', 'POST', {}],
  ['/agents', 'POST', {}], ['/agents/missing/avatar/generate', 'POST', {}],
  ['/conversations', 'POST', {}], ['/conversations/missing/topic', 'POST', {}],
  ['/conversations/missing/messages', 'POST', {}],
  ['/boards', 'POST', {}], ['/boards/missing', 'PATCH', {}], ['/boards/missing', 'DELETE'],
  ['/boards/missing/cards', 'POST', {}],
  ['/calendar/events', 'POST', {}], ['/calendar/events/missing', 'PATCH', {}],
  ['/calendar/events/missing', 'DELETE'], ['/calendar/events/missing/run-now', 'POST'],
  ['/polls', 'POST', {}], ['/polls/missing/vote', 'POST', {}], ['/polls/missing/close', 'POST'],
  ['/messages/missing/reactions', 'POST', {}], ['/email/send', 'POST', {}],
  ['/email/reply/missing', 'POST', {}], ['/push/register', 'POST', {}],
  ['/push/unregister', 'POST', {}], ['/documents/missing', 'PUT', {}],
]

const runtimeProbes = [
  ['/runtime/inbox-triage/payload', 'GET'], ['/runtime/conversation/company-id', 'POST', {}],
  ['/runtime/memory/query', 'POST', {}], ['/runtime/climate', 'GET'], ['/runtime/skills', 'GET'],
  ['/runtime/faces', 'POST', {}], ['/runtime/status', 'POST', {}], ['/runtime/status/heartbeat', 'POST', {}],
  ['/runtime/typing', 'POST', {}], ['/runtime/runs', 'POST', {}], ['/runtime/events', 'POST', {}],
  ['/runtime/triage', 'POST', {}], ['/runtime/llm-calls', 'POST', {}],
  ['/runtime/runs/missing/heartbeat', 'POST', {}], ['/runtime/runs/missing/finish', 'POST', {}],
  ['/runtime/busy/heartbeat', 'POST', {}], ['/runtime/busy/clear', 'POST'],
  ['/runtime/thinking/mark', 'POST', {}], ['/runtime/thinking/unmark', 'POST', {}], ['/runtime/thinking/peek', 'GET'],
  ['/runtime/worklog/claim', 'POST', {}], ['/runtime/worklog/release', 'POST', {}], ['/runtime/worklog/peek', 'GET'],
  ['/runtime/conversation/mark-read', 'POST', {}], ['/runtime/notices', 'POST', {}],
  ['/runtime/fs/list', 'GET'], ['/runtime/fs/read', 'GET'], ['/runtime/fs/write', 'PUT', {}],
  ['/runtime/fs/unlink', 'DELETE'], ['/runtime/fs/stat', 'GET'],
]

const cliProbes = [
  ['help'],
  ['whoami'], ['participants'], ['conversations'], ['groups'], ['directs'],
  ...(conversation ? [['members', conversation], ['messages', conversation]] : []),
  ['inbox'], ['memory'], ['calendar', 'list'], ['kanban', 'list'], ['doc'],
  ['workspace', 'ls'], ['tasks'], ['participants-status'], ['climate'],
  ['skills'], ['skills', 'read', 'missing'], ['skills', 'create'], ['skills', 'delete'], ['skills', 'search'], ['skills', 'install'], ['email', 'inbox'],
]
function shape(value) {
	if (Array.isArray(value)) return ['list', value.length ? shape(value[0]) : null]
	if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).sort(([a], [b]) => a.localeCompare(b)).map(([k, v]) => [k, shape(v)]))
	if (value === null) return 'null'
	return typeof value
}

// --cliMutations exercises REAL mutating commands through each server's
// /runtime/cli on the runtime fixture's agent identity. Both sides write
// to the same shared PostgreSQL (one row-set per side), so responses are
// compared at JSON-shape level — random ids / sequences inside `text`
// normalize to string, while exitCode/ok/sideEffects structure must match.
// Fixture cleanup removes the rows afterwards.
const cliMutationProbes = [
  ['memory', 'note', 'parity probe note', '--about', 'parity', '--kind', 'note'],
  ['workspace', 'write', 'parity-probe.txt', 'hello from differential'],
  ['tasks', 'add', 'parity task one'],
  ['log', 'note', 'parity log entry'],
  ['doc', 'create', 'Parity Differential Doc'],
  ['kanban', 'create', 'Parity Differential Board'],
  ['skills', 'create', 'parity-skill', '--description', 'differential skill'],
]



function canonical(value) {
  if (Array.isArray(value)) return value.map(canonical)
  if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).sort(([a], [b]) => a.localeCompare(b)).map(([k, v]) => [k, canonical(v)]))
  return value
}

function cliSame(a, b, argv = []) {
	if (argv[0] === 'help') return a.status === b.status && a.value?.exitCode === b.value?.exitCode && a.value?.ok === b.value?.ok
	return a.status === b.status && JSON.stringify(canonical(a.value)) === JSON.stringify(canonical(b.value))
}

async function call(base, path, token, method = 'GET', body) {
  const headers = { authorization: `Bearer ${token}` }
  if (company) headers['x-company-id'] = company
  const init = { method, headers }
  if (body !== undefined) { headers['content-type'] = 'application/json'; init.body = JSON.stringify(body) }
  try {
    const response = await fetch(`${base.replace(/\/$/, '')}${path}`, init)
    const text = await response.text()
    let value
    try { value = text ? JSON.parse(text) : null } catch { value = text.slice(0, 160) }
    return { status: response.status, value }
  } catch (error) {
    return { status: 'ERR', value: String(error) }
  }
}

let failures = 0

const fullRequested = Object.prototype.hasOwnProperty.call(args, 'full')
console.log(`REST differential: node=${args.node} go=${args.go} company=${company || '(none)'}`)
for (const path of rest) {
  const [node, go] = await Promise.all([
    call(args.node + '/api', path, args.token),
    call(args.go, path, args.token),
  ])
  const same = node.status === go.status && JSON.stringify(shape(node.value)) === JSON.stringify(shape(go.value))
  if (!same) failures++
  console.log(`${same ? 'OK  ' : 'DIFF'} ${path} node=${node.status} go=${go.status}`)
  if (!same) { console.log(`      node=${JSON.stringify(shape(node.value))}`); console.log(`      go  =${JSON.stringify(shape(go.value))}`) }
}

if (fullRequested) {
  console.log(`full REST matrix: ${fullProbes.length} safe probes`)
  for (const [path, method, body] of fullProbes) {
    const [node, go] = await Promise.all([
      call(args.node + '/api', path, args.token, method, body),
      call(args.go, path, args.token, method, body),
    ])
    const same = node.status === go.status && JSON.stringify(shape(node.value)) === JSON.stringify(shape(go.value))
    if (!same) failures++
    console.log(`${same ? 'OK  ' : 'DIFF'} ${method} ${path} node=${node.status} go=${go.status}`)
    if (!same) { console.log(`      node=${JSON.stringify(shape(node.value))}`); console.log(`      go  =${JSON.stringify(shape(go.value))}`) }
  }
}

if (Object.prototype.hasOwnProperty.call(args, 'mutations')) {
  console.log(`mutation differential: ${mutationProbes.length} safe malformed probes`)
  for (const [path, method, body] of mutationProbes) {
    const [node, go] = await Promise.all([
      call(args.node + '/api', path, args.token, method, body),
      call(args.go, path, args.token, method, body),
    ])
    const same = node.status === go.status && JSON.stringify(shape(node.value)) === JSON.stringify(shape(go.value))
    if (!same) failures++
    console.log(`${same ? 'OK  ' : 'DIFF'} ${method} ${path} node=${node.status} go=${go.status}`)
    if (!same) { console.log(`      node=${JSON.stringify(shape(node.value))}`); console.log(`      go  =${JSON.stringify(shape(go.value))}`) }
  }
}

if (args.runtimeToken) {
  console.log(`runtime differential: token supplied`)
  for (const argv of cliProbes) {
	const [node, go] = await Promise.all([
		call(args.node, '/runtime/cli', args.runtimeToken, 'POST', { argv }),
		call(args.go, '/runtime/cli', args.runtimeToken, 'POST', { argv }),
	])
	const same = cliSame(node, go, argv)
	if (!same) failures++
	console.log(`${same ? 'OK  ' : 'DIFF'} cli ${argv.join(' ')} node=${node.status} go=${go.status}`)
    if (!same) { console.log(`      node=${JSON.stringify(node.value)}`); console.log(`      go  =${JSON.stringify(go.value)}`) }
  }
  for (const [path, method, body] of runtime) {
    const [node, go] = await Promise.all([
      call(args.node, path, args.runtimeToken, method, body),
      call(args.go, path, args.runtimeToken, method, body),
    ])
    const same = node.status === go.status && JSON.stringify(shape(node.value)) === JSON.stringify(shape(go.value))
    if (!same) failures++
    console.log(`${same ? 'OK  ' : 'DIFF'} ${path} node=${node.status} go=${go.status}`)
    if (!same) { console.log(`      node=${JSON.stringify(shape(node.value))}`); console.log(`      go  =${JSON.stringify(shape(go.value))}`) }
  }
	for (const [path, method, body] of runtimeProbes) {
		const [node, go] = await Promise.all([
			call(args.node, path, args.runtimeToken, method, body),
			call(args.go, path, args.runtimeToken, method, body),
		])
		const same = node.status === go.status && JSON.stringify(shape(node.value)) === JSON.stringify(shape(go.value))
		if (!same) failures++
		console.log(`${same ? 'OK  ' : 'DIFF'} ${method} ${path} node=${node.status} go=${go.status}`)
		if (!same) { console.log(`      node=${JSON.stringify(shape(node.value))}`); console.log(`      go  =${JSON.stringify(shape(go.value))}`) }
	}
if (Object.prototype.hasOwnProperty.call(args, 'cliMutations') && args.runtimeToken) {
  console.log(`cli mutation differential: ${cliMutationProbes.length} real mutation probes`)
  for (const argv of cliMutationProbes) {
    const [node, go] = await Promise.all([
      call(args.node, '/runtime/cli', args.runtimeToken, 'POST', { argv }),
      call(args.go, '/runtime/cli', args.runtimeToken, 'POST', { argv }),
    ])
    const same = node.status === go.status && JSON.stringify(shape(node.value)) === JSON.stringify(shape(go.value))
    if (!same) failures++
    console.log(`${same ? 'OK  ' : 'DIFF'} cli-mut ${argv.join(' ')} node=${node.status} go=${go.status}`)
    if (!same) { console.log(`      node=${JSON.stringify(node.value)}`); console.log(`      go  =${JSON.stringify(go.value)}`) }
  }
}
} else {
  console.log('runtime differential skipped (pass --runtimeToken TOKEN)')
}
console.log(`result: ${failures ? `${failures} differences` : 'no status/shape differences'}`)
process.exitCode = failures ? 1 : 0
