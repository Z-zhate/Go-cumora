import { spawnSync } from 'node:child_process'
import { root, executable } from './personal-tools.mjs'
const result = spawnSync(process.execPath, [executable('tsx', 'dist/cli.mjs'), '--test', 'personal/server/team.test.ts'], { cwd: root, stdio: 'inherit', windowsHide: true })
if (result.error) console.error(result.error.message)
process.exit(result.status || (result.error ? 1 : 0))
