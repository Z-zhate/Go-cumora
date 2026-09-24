import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'node:path'

// Vite proxy target. Resolution order:
//   shell env CGPOOL_DEV_API_TARGET → shell/.env PERSONAL_ENTERPRISE_ASSISTANT_DEV_API_TARGET
//   → .env CGPOOL_DEV_API_TARGET → :5181 default.
// Local .env pins PERSONAL_ENTERPRISE_ASSISTANT_DEV_API_TARGET=:8787 (Go);
// set the shell var to https://api.cgpool.ai (no trailing slash) to run
// the dev renderer against production without rebuilding.
export default defineConfig(({ mode }) => {
  const env = { ...loadEnv(mode, process.cwd(), ''), ...process.env }
  const HTTP_TARGET = env.CGPOOL_DEV_API_TARGET || env.PERSONAL_ENTERPRISE_ASSISTANT_DEV_API_TARGET || 'http://localhost:5181'
  const WS_TARGET = HTTP_TARGET.replace(/^http/, 'ws')

  return {
  plugins: [react()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
    // yjs and prosemirror rely on instanceof checks across packages
    // (y-prosemirror decorations, tiptap extensions). If Vite's dep
    // optimizer ever splits them into more than one chunk instance —
    // which happened when @tiptap/extension-table was added — the editor
    // crashes with "Yjs was already imported" + `localsInner` TypeErrors.
    // Force a single module instance for each.
    dedupe: ['yjs', 'y-prosemirror', 'prosemirror-model', 'prosemirror-state', 'prosemirror-view', 'prosemirror-transform'],
  },
  optimizeDeps: {
    // Pre-bundle the yjs/prosemirror family as shared entries so every
    // tiptap extension chunk imports the SAME module instance (see
    // resolve.dedupe above — both are needed: dedupe fixes source-level
    // resolution, include fixes the dep-optimizer's chunk graph).
    include: [
      'yjs',
      '@tiptap/pm/model', '@tiptap/pm/state', '@tiptap/pm/view',
      '@tiptap/react', '@tiptap/starter-kit', '@tiptap/extension-table',
      '@tiptap/extension-collaboration', '@tiptap/extension-collaboration-caret',
    ],
  },
  server: {
    host: true,
    port: 5173,
    proxy: {
      '/api':      { target: HTTP_TARGET, changeOrigin: true, secure: false },
      '/uploads':  { target: HTTP_TARGET, changeOrigin: true, secure: false },
      '/ws':       { target: WS_TARGET,   ws: true,           secure: false },
    },
  },
  }
})
