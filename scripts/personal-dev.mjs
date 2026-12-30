import { spawn } from 'node:child_process'
import { root, executable } from './personal-tools.mjs'
const children = []
let stopping = false
function stop(code = 0) { if (stopping) return; stopping = true; for (const child of children) child.kill('SIGTERM'); process.exitCode = code; setTimeout(() => process.exit(code), 1000).unref() }
const commands = [
  [executable('tsx', 'dist/cli.mjs'), 'watch', 'personal/server/index.ts'],
  [executable('vite', 'bin/vite.js'), '--config', 'personal/vite.config.ts'],
]
for (const args of process.argv.includes('--web-only') ? commands.slice(1) : commands) {
  const child = spawn(process.execPath, args, { cwd: root, stdio: 'inherit', windowsHide: true })
  children.push(child)
  child.on('error', error => { console.error(error.message); stop(1) })
  child.on('exit', code => { if (!stopping) stop(code || 0) })
}
console.log('打开 http://127.0.0.1:5180，开始使用个人 Agent 团队。')
process.on('SIGINT', () => stop()); process.on('SIGTERM', () => stop())
