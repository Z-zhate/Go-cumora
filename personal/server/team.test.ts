import assert from 'node:assert/strict'
import { spawn, type ChildProcess } from 'node:child_process'
import { createServer, type Server } from 'node:http'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { validatePlan } from './team.js'
import type { State, Task } from '../shared/types.js'
import { requestedSkills, skillCatalog, skillGuidance } from './skills.js'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const require = createRequire(path.join(root, 'package.json'))
const tsx = path.join(path.dirname(require.resolve('tsx/package.json')), 'dist/cli.mjs')
const listen = async (server: Server) => {
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
  return (server.address() as { port: number }).port
}
const close = (server: Server) => new Promise<void>(resolve => { server.closeAllConnections(); server.close(() => resolve()) })
const freePort = async () => { const server = createServer(); const port = await listen(server); await close(server); return port }
async function waitFor<T>(fn: () => Promise<T | undefined>, timeout = 15_000): Promise<T> {
  const until = Date.now() + timeout
  while (Date.now() < until) { const value = await fn(); if (value !== undefined) return value; await delay(50) }
  throw new Error('等待测试状态超时')
}
async function start(port: number, dir: string): Promise<ChildProcess> {
  const child = spawn(process.execPath, [tsx, path.join(root, 'personal/server/index.ts')], {
    cwd: root, windowsHide: true, stdio: 'pipe', env: { ...process.env, PERSONAL_HOST: '127.0.0.1', PERSONAL_PORT: String(port), PERSONAL_ACCESS_TOKEN: 'test-owner-code', PERSONAL_DATA_DIR: dir, PERSONAL_LLM_API_KEY: 'test-model-key', PERSONAL_LLM_BASE_URL: '', PERSONAL_LLM_MODEL: '', OPENAI_API_KEY: '' },
  })
  let output = ''; child.stderr?.on('data', chunk => { output += chunk }); child.stdout?.on('data', chunk => { output += chunk })
  try { await waitFor(async () => { if (child.exitCode !== null) throw new Error(`服务启动失败：${output}`); try { const response = await fetch(`http://127.0.0.1:${port}/api/status`, { signal: AbortSignal.timeout(2000) }); return response.ok ? true : undefined } catch { return undefined } }, 45_000) }
  catch (error) { child.kill(); throw new Error(`${(error as Error).message}\n${output}`) }
  return child
}
async function stop(child: ChildProcess) {
  if (child.exitCode !== null) return
  const stopped = new Promise<void>(resolve => child.once('exit', () => resolve()))
  child.kill('SIGTERM'); await stopped
}

test('分工计划拒绝循环依赖和未知成员，保留合法依赖', () => {
  const make = (jobs: unknown[]) => JSON.stringify({ title: '测试', jobs })
  const valid = validatePlan(make([{ id: 'a', agentId: 'engineer', instruction: '写代码', dependsOn: [] }, { id: 'b', agentId: 'planner', instruction: '安排使用', dependsOn: ['a'] }]), ['engineer', 'planner'])
  assert.deepEqual(valid.jobs[1].dependsOn, ['a'])
  assert.throws(() => validatePlan(make([{ id: 'a', agentId: 'engineer', instruction: '工作', dependsOn: ['b'] }, { id: 'b', agentId: 'planner', instruction: '工作', dependsOn: ['a'] }]), ['engineer', 'planner']), /循环/)
  assert.throws(() => validatePlan(make([{ agentId: 'stranger', instruction: '工作' }]), ['engineer']), /成员/)
})

test('保留技能按需读取，拒绝已排除技能并限制选择数量', async () => {
  const catalog = await skillCatalog()
  assert.equal(catalog.filter(skill => skill.kind === 'main').length, 58)
  assert.equal(catalog.filter(skill => skill.kind === 'sub').length, 28)
  assert.equal(catalog.some(skill => /^(financial|insurance|patent|pr-)/.test(skill.id)), false)
  assert.equal((await requestedSkills('@skill:go @skill:GO')).length, 1)
  assert.equal((await requestedSkills('@skill:kami'))[0].id, 'Kami')
  const guidance = await skillGuidance('@skill:go 检查代码')
  assert.match(guidance, /name: go/)
  assert.match(guidance, /未执行任何脚本/)
  assert.equal(await skillGuidance('普通聊天'), '')
  await assert.rejects(requestedSkills('@skill:patent'), /未找到技能/)
  await assert.rejects(requestedSkills('@skill:go @skill:pdf @skill:Kami @skill:playwright'), /最多指定 3/)
})

test('个人服务执行真实 API 协作链、持久化、隔离 Key，并支持取消和重试', async () => {
  const dir = await mkdtemp(path.join(root, 'personal/.test-data-'))
  let child: ChildProcess | undefined
  const requests: { system: string; prompt: string }[] = []
  const model = createServer(async (req, res) => {
    let raw = ''; for await (const chunk of req) raw += chunk
    const input = JSON.parse(raw) as { instructions?: string; input?: string; messages?: { content: string }[] }
    const system = input.instructions || input.messages![0].content, prompt = input.input || input.messages![1].content
    requests.push({ system, prompt })
    if (prompt.includes('测试取消任务')) { await delay(1500); if (res.destroyed) return }
    let output = '汇总后的最终结果'
    if (prompt.includes('只输出 JSON')) output = JSON.stringify({ title: '备份与日常使用', jobs: [{ id: 'a', agentId: 'engineer', instruction: '编写脚本', dependsOn: [] }, { id: 'b', agentId: 'planner', instruction: '安排日常使用', dependsOn: ['a'] }] })
    else if (system.includes('你是技术助手')) output = '技术交付：使用临时文件与原子替换'
    else if (system.includes('你是生活规划师')) { assert.match(prompt, /技术交付/); output = '生活交付：安排每日备份时间' }
    else if (system.includes('你是团队检查员')) { assert.match(prompt, /技术交付/); assert.match(prompt, /生活交付/); output = '检查交付：保留恢复步骤' }
    else if (prompt.includes('团队交付：')) { assert.match(prompt, /检查交付/); output = '最终交付：脚本、每日安排和恢复步骤' }
    res.writeHead(200, { 'content-type': 'application/json' })
    res.end(JSON.stringify(req.url === '/responses' ? { output: [{ type: 'message', content: [{ type: 'output_text', text: output }] }], usage: { input_tokens: 20, output_tokens: 10 } } : { choices: [{ message: { content: output } }], usage: { total_tokens: 30 } }))
  })
  const modelPort = await listen(model), port = await freePort()
  const request = async <T>(pathname: string, method = 'GET', body?: unknown) => {
    const response = await fetch(`http://127.0.0.1:${port}/api${pathname}`, { method, headers: { authorization: 'Bearer test-owner-code', ...(body ? { 'content-type': 'application/json' } : {}) }, body: body ? JSON.stringify(body) : undefined })
    const value = await response.json(); assert.equal(response.ok, true, JSON.stringify(value)); return value as T
  }
  const taskDone = (taskId: string) => waitFor(async () => { const state = await request<State>('/state'); const task = state.tasks.find(item => item.id === taskId)!; return ['completed', 'failed', 'cancelled'].includes(task.status) ? task : undefined })
  try {
    child = await start(port, dir)
    assert.equal((await fetch(`http://127.0.0.1:${port}/api/state`)).status, 401)
    await request('/settings', 'PUT', { baseUrl: `http://127.0.0.1:${modelPort}`, model: 'local-test-model', apiKey: 'test-model-key', apiStyle: 'chat' })
    const config = await request<Record<string, unknown>>('/settings'); assert.equal(config.hasApiKey, true); assert.equal('apiKey' in config, false)
    assert.equal((await request<{ skills: unknown[] }>('/skills')).skills.length, 86)
    const conversation = await request<{ id: string }>('/conversations', 'POST', {})
    const created = await request<Task>('/tasks', 'POST', { conversationId: conversation.id, message: '@skill:go 帮我设计备份与日常使用方案', mode: 'team', attachments: [{ name: '需求.md', text: '需要保留恢复能力' }] })
    const completed = await taskDone(created.id)
    assert.equal(completed.status, 'completed', completed.error); assert.equal(completed.calls, 5); assert.equal(completed.tokens, 150)
    assert.match(completed.result!, /最终交付/); assert.equal(completed.jobs[1].status, 'completed')
    assert.match(requests.find(item => item.system.includes('你是技术助手'))!.prompt, /需要保留恢复能力/)
    assert.match(requests.find(item => item.system.includes('你是技术助手'))!.prompt, /name: go/)
    const saved = JSON.parse(await readFile(path.join(dir, 'state.json'), 'utf8')) as State
    assert.equal(saved.conversations[0].messages.length, 2); assert.equal(saved.tasks[0].status, 'completed')
    const before = requests.length
    await request('/settings', 'PUT', { baseUrl: `http://127.0.0.1:${modelPort}`, model: 'local-test-model', apiStyle: 'responses' })
    const chat = await request<Task>('/tasks', 'POST', { conversationId: conversation.id, message: '简单聊聊', mode: 'chat' })
    const chatResult = await taskDone(chat.id); assert.equal(chatResult.status, 'completed', chatResult.error); assert.equal(requests.length - before, 1)
    const pending = await request<Task>('/tasks', 'POST', { conversationId: conversation.id, message: '测试取消任务', mode: 'chat' })
    await waitFor(async () => requests.some(item => item.prompt.includes('本次请求：\n测试取消任务')) ? true : undefined)
    await request(`/tasks/${pending.id}/cancel`, 'POST', {})
    assert.equal((await taskDone(pending.id)).status, 'cancelled')
    await delay(200)
    await request(`/tasks/${pending.id}/retry`, 'POST', {})
    assert.equal((await taskDone(pending.id)).status, 'completed')
    await stop(child); child = await start(port, dir)
    const restored = await request<State>('/state'); assert.equal(restored.tasks.find(item => item.id === created.id)?.status, 'completed')
    assert.match(restored.conversations[0].messages.find(item => item.taskId === created.id && item.role === 'assistant')!.body, /最终交付/)
  } finally { if (child) await stop(child); await close(model); assert.ok(dir.startsWith(`${path.join(root, 'personal')}${path.sep}`)); await rm(dir, { recursive: true, force: true }) }
})
