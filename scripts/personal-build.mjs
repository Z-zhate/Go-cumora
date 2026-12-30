import { spawnSync } from 'node:child_process'
import { root, executable } from './personal-tools.mjs'
for (const args of [
  [executable('typescript', 'bin/tsc'), '-p', 'personal/tsconfig.json', '--noEmit'],
  [executable('vite', 'bin/vite.js'), 'build', '--config', 'personal/vite.config.ts'],
]) {
  const result = spawnSync(process.execPath, args, { cwd: root, stdio: 'inherit', windowsHide: true })
  if (result.error) { console.error(result.error.message); process.exit(1) }
  if (result.status !== 0) process.exit(result.status || 1)
}
