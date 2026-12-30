import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import { randomBytes, timingSafeEqual } from 'node:crypto'
import { readFile, writeFile, stat } from 'node:fs/promises'
import path from 'node:path'
import { networkInterfaces } from 'node:os'
import { fileURLToPath } from 'node:url'
import dotenv from 'dotenv'
import type { Attachment, State, Task } from '../shared/types.js'
import { cancel, changed, enqueue, isSettling, setPublisher, shutdown } from './team.js'
import { committedState, dataDir, id, initialize, now, publicSettings, saveSettings, settings, state } from './store.js'
import { complete } from './model.js'
import { requestedSkills, skillCatalog } from './skills.js'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
dotenv.config({ path: path.join(root, '.env.personal'), quiet: true })
const host = process.env.PERSONAL_HOST || '127.0.0.1'
const port = Number(process.env.PERSONAL_PORT || 5181)
const localOnly = ['127.0.0.1', 'localhost', '::1'].includes(host)
let accessToken = process.env.PERSONAL_ACCESS_TOKEN || ''
const streams = new Set<ServerResponse>()
const json = (res: ServerResponse, status: number, value: unknown) => {
  res.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' }); res.end(JSON.stringify(value))
}
function authorized(req: IncomingMessage) {
  if (!accessToken) return true
  const supplied = Buffer.from((req.headers.authorization || '').replace(/^Bearer /, ''))
  const expected = Buffer.from(accessToken)
  return supplied.length === expected.length && timingSafeEqual(supplied, expected)
}
async function body(req: IncomingMessage): Promise<Record<string, unknown>> {
  if (!req.headers['content-type']?.startsWith('application/json')) throw new Error('请使用 JSON 请求')
  let size = 0; const chunks: Buffer[] = []
  for await (const chunk of req) { size += chunk.length; if (size > 1_000_000) throw new Error('请求过大，请缩短资料'); chunks.push(Buffer.from(chunk)) }
  const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8'))
  if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') throw new Error('请求格式不正确')
  return parsed
}
const text = (value: unknown, max = 20_000) => typeof value === 'string' ? value.trim().slice(0, max) : ''
function attachments(value: unknown): Attachment[] {
  if (!Array.isArray(value)) return []
  if (value.length > 4) throw new Error('每次最多附带 4 份文本资料')
  const files = value.map(file => ({ name: text(file?.name, 120), text: text(file?.text, 50_000) }))
  if (files.some(file => !file.name || !file.text) || files.reduce((sum, file) => sum + file.text.length, 0) > 80_000) throw new Error('资料需包含文本，总长度最多 8 万字')
  return files
}
function notify(snapshot: State) {
  const event = `data: ${JSON.stringify(snapshot)}\n\n`
  for (const res of streams) {
    if (res.destroyed || res.writableLength > 2_000_000) { res.destroy(); streams.delete(res); continue }
    res.write(event)
  }
}
async function api(req: IncomingMessage, res: ServerResponse, pathname: string) {
  if (pathname === '/api/status' && req.method === 'GET') return json(res, 200, { authRequired: !!accessToken, configured: !!settings.apiKey, model: settings.model })
  if (!authorized(req)) return json(res, 401, { error: '访问码不正确，请输入服务启动时显示的访问码。' })
  if (pathname === '/api/state' && req.method === 'GET') return json(res, 200, committedState)
  if (pathname === '/api/skills' && req.method === 'GET') return json(res, 200, { skills: await skillCatalog() })
  if (pathname === '/api/settings' && req.method === 'GET') return json(res, 200, publicSettings())
  if (pathname === '/api/events' && req.method === 'GET') {
    res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache', connection: 'keep-alive', 'x-accel-buffering': 'no' })
    res.write(`data: ${JSON.stringify(committedState)}\n\n`); streams.add(res)
    const heartbeat = setInterval(() => res.write(': heartbeat\n\n'), 20_000)
    res.on('close', () => { clearInterval(heartbeat); streams.delete(res) })
    return
  }
  if (pathname === '/api/settings' && req.method === 'PUT') {
    const input = await body(req)
    const baseUrl = text(input.baseUrl, 500), model = text(input.model, 150)
    const url = new URL(baseUrl)
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash || !model) throw new Error('请填写有效的 HTTP(S) 服务地址和模型名称')
    const candidate = { baseUrl: baseUrl.replace(/\/+$/, ''), model, apiStyle: input.apiStyle === 'responses' ? 'responses' as const : 'chat' as const, apiKey: settings.apiKey }
    if (input.clearApiKey === true) candidate.apiKey = ''
    else if (text(input.apiKey, 2000)) candidate.apiKey = text(input.apiKey, 2000)
    Object.assign(settings, candidate); await saveSettings()
    return json(res, 200, publicSettings())
  }
  if (pathname === '/api/settings/check' && req.method === 'POST') {
    const result = await complete({ ...settings }, '你是连接检查助手。', '只回复：连接成功', AbortSignal.timeout(30_000))
    return json(res, 200, { ok: true, reply: result.text })
  }
  if (pathname === '/api/profile' && req.method === 'PUT') {
    const input = await body(req); state.profile = { about: text(input.about, 8000), preferences: text(input.preferences, 4000) }; await changed()
    return json(res, 200, state.profile)
  }
  if (pathname === '/api/agents' && req.method === 'PUT') {
    const input = await body(req)
    if (!Array.isArray(input.agents)) throw new Error('团队资料格式错误')
    for (const agent of state.agents) {
      const update = input.agents.find((item: { id?: string }) => item?.id === agent.id)
      if (update) { agent.name = text(update.name, 30) || agent.name; agent.prompt = text(update.prompt, 8000) || agent.prompt; agent.enabled = agent.id === 'captain' || update.enabled !== false }
    }
    await changed(); return json(res, 200, state.agents)
  }
  if (pathname === '/api/conversations' && req.method === 'POST') {
    const conversation = { id: id(), title: '新对话', createdAt: now(), updatedAt: now(), messages: [] }
    state.conversations.unshift(conversation); await changed(); return json(res, 201, conversation)
  }
  const conversationMatch = /^\/api\/conversations\/([^/]+)$/.exec(pathname)
  if (conversationMatch && req.method === 'DELETE') {
    if (state.tasks.some(task => task.conversationId === conversationMatch[1] && ['running', 'queued'].includes(task.status))) return json(res, 409, { error: '请先停止该对话中的任务，再删除对话。' })
    state.conversations = state.conversations.filter(item => item.id !== conversationMatch[1]); state.tasks = state.tasks.filter(item => item.conversationId !== conversationMatch[1])
    await changed(); return json(res, 200, { ok: true })
  }
  if (pathname === '/api/tasks' && req.method === 'POST') {
    const input = await body(req), request = text(input.message)
    const conversation = state.conversations.find(item => item.id === input.conversationId)
    if (!conversation || !request) throw new Error('请选择对话并输入任务')
    if (!settings.apiKey && input.demo !== true) throw new Error('请先配置模型 API，或启用演示体验。')
    await requestedSkills(request)
    if (state.tasks.filter(task => ['running', 'queued'].includes(task.status)).length >= 10) return json(res, 429, { error: '等待中的任务较多，请稍后再发。' })
    const task: Task = { id: id(), conversationId: conversation.id, title: request.slice(0, 32), request, mode: input.mode === 'chat' ? 'chat' : 'team', status: 'queued', phase: '等待团队处理', createdAt: now(), updatedAt: now(), jobs: [], attachments: attachments(input.attachments), calls: 0, tokens: 0, demo: input.demo === true }
    state.tasks.push(task)
    conversation.messages.push({ id: id(), role: 'user', body: request, createdAt: now(), taskId: task.id, attachments: task.attachments })
    if (conversation.title === '新对话') conversation.title = request.slice(0, 24)
    conversation.updatedAt = now(); await changed(); json(res, 202, task)
    void enqueue().catch(error => console.error('[任务队列]', error instanceof Error ? error.message : '执行失败'))
    return
  }
  const taskMatch = /^\/api\/tasks\/([^/]+)\/(cancel|retry)$/.exec(pathname)
  if (taskMatch && req.method === 'POST') {
    const task = state.tasks.find(item => item.id === taskMatch[1])
    if (!task) return json(res, 404, { error: '任务不存在' })
    if (taskMatch[2] === 'cancel') await cancel(task)
    else {
      if (isSettling(task.id)) return json(res, 409, { error: '任务正在停止，请稍后重试。' })
      if (!['failed', 'cancelled'].includes(task.status)) return json(res, 409, { error: '只有失败或停止的任务可以重试' })
      if (!settings.apiKey && !task.demo) throw new Error('请先配置模型 API')
      task.status = 'queued'; task.phase = '等待重试'; task.error = undefined; task.result = undefined; task.review = undefined; task.jobs = []; task.calls = 0; task.tokens = 0; task.updatedAt = now()
      await changed(); void enqueue()
    }
    return json(res, 200, task)
  }
  return json(res, 404, { error: '接口不存在' })
}

const mime: Record<string, string> = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.css': 'text/css', '.png': 'image/png', '.svg': 'image/svg+xml', '.json': 'application/json', '.webmanifest': 'application/manifest+json', '.ico': 'image/x-icon', '.woff2': 'font/woff2' }
const server = createServer(async (req, res) => {
  try {
    const pathname = new URL(req.url || '/', 'http://localhost').pathname
    const origin = req.headers.origin
    if (origin) {
      const url = new URL(origin)
      const requestHost = new URL(`http://${req.headers.host || 'localhost'}`).hostname
      const loopback = (name: string) => ['localhost', '127.0.0.1', '::1', '[::1]'].includes(name)
      if (url.hostname !== requestHost && !(loopback(url.hostname) && loopback(requestHost))) return json(res, 403, { error: '来源地址不匹配' })
      res.setHeader('access-control-allow-origin', origin); res.setHeader('vary', 'Origin')
      res.setHeader('access-control-allow-headers', 'authorization, content-type'); res.setHeader('access-control-allow-methods', 'GET, POST, PUT, DELETE, OPTIONS')
    }
    if (req.method === 'OPTIONS') { res.writeHead(204); res.end(); return }
    if (pathname.startsWith('/api/')) { await api(req, res, pathname); return }
    if (!['GET', 'HEAD'].includes(req.method || '')) return json(res, 405, { error: '不支持该方法' })
    const dist = path.join(root, 'dist')
    let file = path.resolve(dist, `.${decodeURIComponent(pathname)}`)
    if (file !== dist && !file.startsWith(`${dist}${path.sep}`)) return json(res, 403, { error: '路径不允许' })
    try { if (!(await stat(file)).isFile()) file = path.join(dist, 'index.html') }
    catch { if (path.extname(pathname)) return json(res, 404, { error: '文件不存在' }); file = path.join(dist, 'index.html') }
    try {
      const contents = await readFile(file); res.writeHead(200, { 'content-type': mime[path.extname(file)] || 'application/octet-stream', 'cache-control': file.endsWith('index.html') ? 'no-cache' : 'public, max-age=3600' }); res.end(req.method === 'HEAD' ? undefined : contents)
    } catch { json(res, 503, { error: '请先运行 node scripts/personal-build.mjs，开发模式请访问 http://localhost:5180。' }) }
  } catch (error) { if (!res.headersSent) json(res, 400, { error: error instanceof Error ? error.message : '请求失败' }); else res.end() }
})
server.requestTimeout = 240_000; server.headersTimeout = 30_000

async function main() {
  await initialize()
  if (!localOnly && !accessToken) {
    const tokenFile = path.join(dataDir, 'access-token')
    try { accessToken = (await readFile(tokenFile, 'utf8')).trim() } catch { /* create the first access code */ }
    if (!accessToken) { accessToken = randomBytes(18).toString('base64url'); await writeFile(tokenFile, accessToken, { mode: 0o600 }) }
  }
  setPublisher(notify)
  server.on('error', error => { console.error('[个人助手]', error.message); process.exitCode = 1 })
  server.listen(port, host, () => {
    console.log(`个人 Agent 团队已启动：http://127.0.0.1:${port}`)
    if (!localOnly) for (const addresses of Object.values(networkInterfaces())) for (const address of addresses || []) if (address.family === 'IPv4' && !address.internal) console.log(`手机可尝试访问：http://${address.address}:${port}`)
    if (accessToken) console.log(`个人访问码：${accessToken}`)
    console.log('开发界面：http://127.0.0.1:5180。模型设置和历史记录保存在 personal/data/。')
  })
  let stopping = false
  const stop = async () => { if (stopping) return; stopping = true; await shutdown(); for (const res of streams) res.end(); server.close(() => process.exit(0)); setTimeout(() => process.exit(0), 3000).unref() }
  process.on('SIGINT', () => void stop()); process.on('SIGTERM', () => void stop())
}
void main().catch(error => { console.error('[个人助手]', error instanceof Error ? error.message : error); process.exitCode = 1 })
