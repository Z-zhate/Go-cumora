import { spawn } from 'node:child_process'
import { root, executable } from './personal-tools.mjs'
const args = [executable('tsx', 'dist/cli.mjs'), ...(process.argv.includes('--watch') ? ['watch'] : []), 'personal/server/index.ts']
const env = { ...process.env, ...(process.argv.includes('--lan') ? { PERSONAL_HOST: '0.0.0.0' } : {}) }
const child = spawn(process.execPath, args, { cwd: root, stdio: 'inherit', windowsHide: true, env })
child.on('error', error => { console.error(error.message); process.exitCode = 1 })
child.on('exit', code => { process.exitCode = code || 0 })
process.on('SIGINT', () => child.kill('SIGINT')); process.on('SIGTERM', () => child.kill('SIGTERM'))
