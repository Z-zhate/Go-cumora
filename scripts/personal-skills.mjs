import { readdir, readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { root } from './personal-tools.mjs'

const folder = path.join(root, 'skills')
const excluded = new Set(['financial-analyst', 'financial-deep-research', 'financial-reporter', 'insurance-finance-advisor', 'personal-finance-insurance-cn', 'patent', 'patents-search', 'patent-search-cn-us', 'patent-claims-analyzer', 'patent-pipeline', 'account-advisor', 'compliance-guard', 'expo-leads', 'history-narrative', 'history-topic-tone', 'history-trend-writer', 'intel-weekly', 'pr-brand-copy', 'pr-compliance-review', 'pr-crisis-response', 'pr-opinion-monitor', 'pr-report-writer', 'presales-advisor', 'project-pm', 'renewal-cs', 'sales-warroom', 'tender-responder', 'dafang-patent-skill'])
const groups = {
  '编程开发': ['fullstack-developer', 'go', 'golang-pro', 'golang-performance', 'goframe-v2', 'vue-best-practices'],
  'AI 与 Agent': ['eino-guide', 'eino-agent', 'eino-component', 'eino-compose', 'rag-engineer'],
  '浏览器与性能': ['playwright', 'web-perf'],
  '文档与数据': ['Kami', 'pdf', 'ppt-creator', 'excel-analysis', 'data-analyzer', 'output-skill'],
  '产品与界面': ['frontend-design', 'product-designer', 'product-manager-toolkit', 'ui-ux-pro-max', 'impeccable'],
  '设计风格': ['taste-skill', 'taste-skill-v1', 'gpt-tasteskill', 'minimalist-skill', 'brutalist-skill', 'soft-skill', 'redesign-skill', 'stitch-skill'],
  'PC 布局规范': ['ysc-pc-adaptive-spec', 'ysc-pc-adaptive-team'],
  '图片与艺术': ['brandkit', 'algorithmic-art', 'image-to-code-skill', 'imagegen-frontend-web', 'imagegen-frontend-mobile', 'excalidraw-diagram'],
  '视频': ['seedance-2.0'],
  '个人知识管理': ['obsidian', 'obsidian-automation', 'obsidian-bases', 'obsidian-canvas-creator', 'obsidian-cli', 'obsidian-markdown'],
  'Cloudflare': ['cloudflare', 'cloudflare-one', 'cloudflare-one-migrations', 'cloudflare-email-service', 'agents-sdk', 'durable-objects', 'sandbox-sdk', 'workers-best-practices', 'wrangler', 'turnstile-spin'],
  '技能开发': ['skill-creator'],
}
const unquote = text => text.replace(/^['"]|['"]$/g, '').trim()
async function entry(id, relative, category, kind) {
  const source = await readFile(path.join(folder, relative), 'utf8')
  const header = /^---\r?\n([\s\S]*?)\r?\n---/.exec(source)?.[1] || ''
  const name = unquote(/^name:\s*(.+)$/m.exec(header)?.[1] || id)
  const description = unquote((/^description:\s*([\s\S]*?)(?=^[a-zA-Z][\w-]*:|$(?![\s\S]))/m.exec(header)?.[1] || '').replace(/^\s*[|>]\s*/, '').replace(/\s+/g, ' ')).slice(0, 700)
  return { id, name, description, category, kind, path: relative.replaceAll('\\', '/') }
}
const catalog = []
for (const [category, names] of Object.entries(groups)) {
  for (const name of names) {
    if (excluded.has(name)) throw new Error(`不允许恢复的技能：${name}`)
    catalog.push(await entry(name, `${name}/SKILL.md`, category, 'main'))
  }
}
const subroot = path.join(folder, 'seedance-2.0/skills')
for (const directory of (await readdir(subroot, { withFileTypes: true })).filter(item => item.isDirectory()).sort((a, b) => a.name.localeCompare(b.name))) {
  catalog.push(await entry(directory.name, `seedance-2.0/skills/${directory.name}/SKILL.md`, '视频子技能', 'sub'))
}
const top = (await readdir(folder, { withFileTypes: true })).filter(item => item.isDirectory()).map(item => item.name)
if (top.some(name => excluded.has(name))) throw new Error('技能目录中存在已排除类别，请先移除')
if (catalog.filter(item => item.kind === 'main').length !== 58 || catalog.filter(item => item.kind === 'sub').length !== 28) throw new Error('技能清单数量与保留范围不符')
await writeFile(path.join(folder, 'catalog.json'), JSON.stringify(catalog, null, 2) + '\n')
console.log(`技能索引已更新：58 个顶层包，28 个子技能，共 ${catalog.length} 项。`)
if (process.argv.includes('--verify')) {
  let revision = 'HEAD'
  try { revision = JSON.parse(await readFile(path.join(folder, 'provenance.json'), 'utf8')).commit || revision }
  catch (error) { if (error.code !== 'ENOENT') throw error }
  if (revision !== 'HEAD' && !/^[a-f0-9]{40}$/.test(revision)) throw new Error('技能源版本记录无效')
  const names = catalog.filter(item => item.kind === 'main').map(item => item.id)
  const records = execFileSync('git', ['ls-tree', '-r', '-z', revision, '--', ...names.map(name => `server/docker/skills-cache/${name}`)], { cwd: root, maxBuffer: 4_000_000 }).toString('utf8').split('\0').filter(Boolean)
  let totalBytes = 0
  const expected = new Set()
  for (const record of records) {
    const match = /^(\d+) blob ([a-f0-9]+)\t(.+)$/.exec(record)
    if (!match) throw new Error('技能源文件包含不支持的 Git 对象')
    const relative = match[3].slice('server/docker/skills-cache/'.length)
    const source = await readFile(path.join(folder, relative))
    const hash = createHash('sha1').update(`blob ${source.length}\0`).update(source).digest('hex')
    if (hash !== match[2]) throw new Error(`技能文件与原始版本不一致：${relative}`)
    expected.add(relative); totalBytes += source.length
  }
  async function allFiles(directory) {
    const result = []
    for (const item of await readdir(directory, { withFileTypes: true })) {
      const absolute = path.join(directory, item.name)
      if (item.isDirectory()) result.push(...await allFiles(absolute))
      else if (item.isFile()) result.push(path.relative(folder, absolute).replaceAll('\\', '/'))
      else throw new Error('技能目录包含意外链接')
    }
    return result
  }
  const extra = (await allFiles(folder)).filter(file => !expected.has(file) && !['catalog.json', 'provenance.json'].includes(file))
  if (extra.length) throw new Error(`技能目录存在额外文件：${extra.slice(0, 5).join(', ')}`)
  const commit = execFileSync('git', ['rev-parse', revision], { cwd: root }).toString().trim()
  await writeFile(path.join(folder, 'provenance.json'), JSON.stringify({ commit, source: 'server/docker/skills-cache', retainedPackages: names, excludedPackages: [...excluded], sourceFiles: records.length, sourceBytes: totalBytes }, null, 2) + '\n')
  console.log(`原始文件校验通过：${records.length} 个文件，${(totalBytes / 1024 / 1024).toFixed(2)} MB。`)
}
