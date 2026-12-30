import { randomUUID } from 'node:crypto'
import { mkdir, readFile, rename, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import dotenv from 'dotenv'
import { setTimeout as delay } from 'node:timers/promises'
import { defaultAgents, type ModelSettings, type State } from '../shared/types.js'

dotenv.config({ path: path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../.env.personal'), quiet: true })
export const dataDir = path.resolve(process.env.PERSONAL_DATA_DIR || path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../data'))
const stateFile = path.join(dataDir, 'state.json')
const settingsFile = path.join(dataDir, 'model.json')
export const id = () => randomUUID()
export const now = () => new Date().toISOString()
export const state: State = { conversations: [], tasks: [], agents: structuredClone(defaultAgents), profile: { about: '', preferences: '我主要需要技术工作与日常生活方面的帮助。请使用中文，先给结论，再给可操作的步骤。' } }
export let committedState: State = structuredClone(state)
export const settings: ModelSettings = {
  baseUrl: process.env.PERSONAL_LLM_BASE_URL || 'https://api.openai.com/v1',
  model: process.env.PERSONAL_LLM_MODEL || 'gpt-4.1-mini',
  apiKey: process.env.PERSONAL_LLM_API_KEY || '',
  apiStyle: process.env.PERSONAL_LLM_API_STYLE === 'responses' ? 'responses' : 'chat',
}
let writing: Promise<void> = Promise.resolve()
export async function initialize() {
  await mkdir(dataDir, { recursive: true })
  const read = async (file: string) => {
    try { return JSON.parse(await readFile(file, 'utf8')) }
    catch (error) { if ((error as NodeJS.ErrnoException).code !== 'ENOENT') throw new Error(`无法读取 ${path.basename(file)}，请保留文件并检查 JSON 格式。`); return null }
  }
  const saved = await read(stateFile)
  if (saved) {
    if (!Array.isArray(saved.conversations) || !Array.isArray(saved.tasks) || !Array.isArray(saved.agents)) throw new Error('state.json 数据格式不正确')
    Object.assign(state, saved)
    for (const task of state.tasks) if (task.status === 'running' || task.status === 'queued') {
      task.status = 'failed'; task.phase = '执行已中断'; task.error = '服务重启中断了任务，可点击重试。'
      for (const job of task.jobs) if (job.status === 'running') job.status = 'failed'
    }
  }
  const savedSettings = await read(settingsFile)
  if (savedSettings) Object.assign(settings, savedSettings)
  if (process.env.PERSONAL_LLM_API_KEY) settings.apiKey = process.env.PERSONAL_LLM_API_KEY
  if (process.env.PERSONAL_LLM_BASE_URL) settings.baseUrl = process.env.PERSONAL_LLM_BASE_URL
  if (process.env.PERSONAL_LLM_MODEL) settings.model = process.env.PERSONAL_LLM_MODEL
  await save()
}
function atomicWrite(file: string, value: unknown) {
  const body = JSON.stringify(value, null, 2)
  writing = writing.catch(() => {}).then(async () => {
    const temp = `${file}.tmp`
    await writeFile(temp, body, { mode: 0o600 })
    for (let attempt = 0; ; attempt++) {
      try { await rename(temp, file); break }
      catch (error) {
        if (attempt >= 9 || !['EPERM', 'EBUSY', 'EACCES'].includes((error as NodeJS.ErrnoException).code || '')) throw error
        await delay(Math.min(20 * 2 ** attempt, 200))
      }
    }
  })
  return writing
}
export const save = async () => {
  const snapshot = structuredClone(state)
  await atomicWrite(stateFile, snapshot)
  committedState = snapshot
  return snapshot
}
export const saveSettings = () => atomicWrite(settingsFile, settings)
export const publicSettings = () => ({ baseUrl: settings.baseUrl, model: settings.model, apiStyle: settings.apiStyle, hasApiKey: !!settings.apiKey })
