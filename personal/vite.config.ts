import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
export default defineConfig({
  root: path.join(root, 'personal/web'),
  publicDir: path.join(root, 'personal/public'),
  plugins: [react()],
  server: {
    host: '127.0.0.1', port: 5180, strictPort: true,
    proxy: { '/api': { target: process.env.PERSONAL_DEV_API_TARGET || 'http://127.0.0.1:5181', changeOrigin: true } },
  },
  build: { outDir: path.join(root, 'dist'), emptyOutDir: true },
})
