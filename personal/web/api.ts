import type { State } from '../shared/types'
const base = (import.meta.env.VITE_PERSONAL_API_BASE || '').replace(/\/+$/, '')
export const token = () => localStorage.getItem('personal.accessToken') || ''
export function setToken(value: string) { localStorage.setItem('personal.accessToken', value.trim()) }
export async function api<T>(path: string, method = 'GET', value?: unknown): Promise<T> {
  const response = await fetch(`${base}/api${path}`, { method, headers: { authorization: `Bearer ${token()}`, ...(value ? { 'content-type': 'application/json' } : {}) }, body: value ? JSON.stringify(value) : undefined })
  const result = await response.json()
  if (!response.ok) throw new Error(result.error || `请求失败（${response.status}）`)
  return result as T
}
export async function subscribe(signal: AbortSignal, onState: (value: State) => void, onConnection: (connected: boolean) => void) {
  while (!signal.aborted) {
    try {
      const response = await fetch(`${base}/api/events`, { headers: { authorization: `Bearer ${token()}` }, signal })
      if (!response.ok || !response.body) throw new Error('连接失败')
      onConnection(true)
      const reader = response.body.getReader(), decoder = new TextDecoder()
      let buffer = ''
      while (!signal.aborted) {
        const { value, done } = await reader.read()
        if (done) break
        buffer += decoder.decode(value, { stream: true })
        let boundary: number
        while ((boundary = buffer.indexOf('\n\n')) >= 0) {
          const frame = buffer.slice(0, boundary); buffer = buffer.slice(boundary + 2)
          if (frame.startsWith('data: ')) onState(JSON.parse(frame.slice(6)))
        }
      }
    } catch { /* reconnect and receive the latest full state */ }
    onConnection(false)
    if (signal.aborted) return
    await new Promise<void>(resolve => {
      const finish = () => { clearTimeout(timer); signal.removeEventListener('abort', finish); resolve() }
      const timer = setTimeout(finish, 2000)
      signal.addEventListener('abort', finish, { once: true })
      if (signal.aborted) finish()
    })
  }
}
