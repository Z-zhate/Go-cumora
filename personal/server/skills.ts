import { readFile, realpath } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import type { SkillEntry } from '../shared/types.js'

const folder = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../skills')
export async function skillCatalog(): Promise<SkillEntry[]> {
  try { return JSON.parse(await readFile(path.join(folder, 'catalog.json'), 'utf8')) as SkillEntry[] }
  catch (error) { if ((error as NodeJS.ErrnoException).code === 'ENOENT') return []; throw new Error('技能索引无法读取，请运行 pnpm skills:index。') }
}
function requestedIds(request: string) {
  const matches = [...request.matchAll(/@skill:([A-Za-z0-9][A-Za-z0-9._-]*)/g)]
  const ids = [...new Set(matches.map(match => match[1].toLowerCase()))]
  if (ids.length > 3) throw new Error('每次最多指定 3 个技能，请选择最相关的技能。')
  return ids
}
export async function requestedSkills(request: string): Promise<SkillEntry[]> {
  const ids = requestedIds(request)
  if (!ids.length) return []
  const catalog = await skillCatalog()
  return ids.map(id => {
    const found = catalog.find(item => item.id.toLowerCase() === id)
    if (!found) throw new Error(`未找到技能 ${id}，请查看技能选择菜单或 docs/SKILLS.md。`)
    return found
  })
}
export async function skillGuidance(request: string) {
  const chosen = await requestedSkills(request)
  if (!chosen.length) return ''
  const canonicalRoot = await realpath(folder)
  const fragments: string[] = []
  let remaining = 48_000
  for (const skill of chosen) {
    const file = await realpath(path.resolve(folder, skill.path))
    if (!file.startsWith(canonicalRoot + path.sep)) throw new Error('技能说明文件路径不允许')
    const source = await readFile(file, 'utf8')
    const cap = Math.min(24_000, Math.floor(remaining / (chosen.length - fragments.length)))
    const excerpt = source.slice(0, cap)
    remaining -= excerpt.length
    fragments.push(`技能 ${skill.id}（${skill.name}）：\n${excerpt}${source.length > cap ? '\n[说明已截取；完整文件保存在本地技能目录。]' : ''}`)
  }
  return `用户指定的技能指导（按需读取，未执行任何脚本）：\n${fragments.join('\n\n')}\n\n按这些说明帮助完成任务。当前执行能力仍以系统说明为准；涉及外部工具的步骤应标明需要用户或外部执行环境完成。`
}
