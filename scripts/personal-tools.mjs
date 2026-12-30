import { createRequire } from 'node:module'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
export const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const require = createRequire(path.join(root, 'package.json'))
export const executable = (packageName, relative) => path.join(path.dirname(require.resolve(`${packageName}/package.json`)), relative)
