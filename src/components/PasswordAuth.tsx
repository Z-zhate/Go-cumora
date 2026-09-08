/**
 * Username/password auth forms — login, register, forgot-password, and
 * the reset-token landing (reads `#resetToken=...&email=...` from the
 * URL). Coexists with the untouched OAuth buttons rendered by callers;
 * both AuthScreen and WebLanding mount this above their OAuth rows.
 *
 * Success path mirrors the OAuth fragment: setSession(token, companyId)
 * — the AuthGate /auth/me probe resolves the full user.
 */
import { useState, type FormEvent } from 'react'
import { api } from '@/api/client'
import { useAuth } from '@/stores/auth'
import { Input } from './Input'

type Mode = 'login' | 'register' | 'forgot' | 'reset'

/** Strip the " (409)" status suffix the API client appends to error text. */
function cleanErr(msg: string): string {
  return msg.replace(/ \(\d{3}\)$/, '')
}

export function PasswordAuth() {
  const [mode, setMode] = useState<Mode>(() => {
    const params = new URLSearchParams(location.hash.replace(/^#/, ''))
    return params.get('resetToken') ? 'reset' : 'login'
  })
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<string | null>(null)
  const [info, setInfo] = useState<string | null>(null)

  const [login, setLogin] = useState('')
  const [password, setPassword] = useState('')
  const [username, setUsername] = useState('')
  const [email, setEmail] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [confirm, setConfirm] = useState('')

  const resetToken = new URLSearchParams(location.hash.replace(/^#/, '')).get('resetToken') ?? ''

  function switchMode(next: Mode) {
    setMode(next)
    setErr(null)
    setInfo(null)
  }

  async function submitLogin(e: FormEvent) {
    e.preventDefault()
    setBusy(true); setErr(null)
    try {
      const r = await api.authLogin({ login, password })
      useAuth.getState().setSession(r.token, { id: '', email: '', name: '' }, r.companyId || null)
    } catch (cause) {
      setErr(cleanErr(cause instanceof Error ? cause.message : String(cause)))
      setBusy(false)
    }
  }

  async function submitRegister(e: FormEvent) {
    e.preventDefault()
    setBusy(true); setErr(null)
    try {
      const r = await api.authRegister({
        username, email, password,
        displayName: displayName.trim() || undefined,
      })
      useAuth.getState().setSession(r.token, { id: '', email: '', name: '' }, r.companyId || null)
    } catch (cause) {
      setErr(cleanErr(cause instanceof Error ? cause.message : String(cause)))
      setBusy(false)
    }
  }

  async function submitForgot(e: FormEvent) {
    e.preventDefault()
    setBusy(true); setErr(null)
    try {
      await api.authRequestReset({ email })
      setBusy(false)
      // No enumeration: identical copy whether or not the email exists.
      setInfo('如果该邮箱已注册，重置链接已发送，请查收邮件。')
    } catch (cause) {
      setErr(cleanErr(cause instanceof Error ? cause.message : String(cause)))
      setBusy(false)
    }
  }

  async function submitReset(e: FormEvent) {
    e.preventDefault()
    setErr(null)
    if (password !== confirm) {
      setErr('两次输入的密码不一致')
      return
    }
    setBusy(true)
    try {
      await api.authResetPassword({ token: resetToken, password })
      // The token is one-shot; scrub it from the address bar.
      history.replaceState(null, '', location.pathname + location.search)
      setBusy(false)
      setInfo('密码已重置，请用新密码登录。')
      setMode('login')
    } catch (cause) {
      setErr(cleanErr(cause instanceof Error ? cause.message : String(cause)))
      setBusy(false)
    }
  }

  return (
    <div className="w-full flex flex-col gap-3">
      {mode === 'login' && (
        <form onSubmit={submitLogin} className="w-full flex flex-col gap-2.5">
          <Input
            type="text"
            value={login}
            onChange={(e) => setLogin(e.target.value)}
            placeholder="用户名或邮箱"
            autoComplete="username"
            inputSize="sm"
            required
          />
          <Input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="密码"
            autoComplete="current-password"
            inputSize="sm"
            required
          />
          <button
            type="submit"
            disabled={busy}
            className="h-11 rounded-[10px] bg-[#1f2328] hover:bg-[#2a3037] text-white transition-colors flex items-center justify-center text-[14px] font-medium disabled:opacity-60"
          >
            {busy ? 'Signing in…' : '登录'}
          </button>
          <div className="flex items-center justify-between text-[12px]">
            <button
              type="button"
              onClick={() => switchMode('register')}
              className="text-sky2-300 hover:underline font-display"
            >
              注册新账号
            </button>
            <button
              type="button"
              onClick={() => switchMode('forgot')}
              className="text-ink-400 hover:text-ink-600 font-display"
            >
              忘记密码？
            </button>
          </div>
        </form>
      )}

      {mode === 'register' && (
        <form onSubmit={submitRegister} className="w-full flex flex-col gap-2.5">
          <Input
            type="text"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder="用户名（3-32 位小写字母/数字/_/-）"
            autoComplete="username"
            inputSize="sm"
            required
          />
          <Input
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="邮箱"
            autoComplete="email"
            inputSize="sm"
            required
          />
          <Input
            type="text"
            value={displayName}
            onChange={(e) => setDisplayName(e.target.value)}
            placeholder="显示名（可选）"
            inputSize="sm"
          />
          <Input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="密码（至少 8 位）"
            autoComplete="new-password"
            inputSize="sm"
            required
          />
          <button
            type="submit"
            disabled={busy}
            className="h-11 rounded-[10px] bg-[#1f2328] hover:bg-[#2a3037] text-white transition-colors flex items-center justify-center text-[14px] font-medium disabled:opacity-60"
          >
            {busy ? 'Creating…' : '注册并登录'}
          </button>
          <button
            type="button"
            onClick={() => switchMode('login')}
            className="text-[12px] text-sky2-300 hover:underline font-display self-start"
          >
            ← 返回登录
          </button>
        </form>
      )}

      {mode === 'forgot' && (
        <form onSubmit={submitForgot} className="w-full flex flex-col gap-2.5">
          <Input
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="注册邮箱"
            autoComplete="email"
            inputSize="sm"
            required
          />
          <button
            type="submit"
            disabled={busy}
            className="h-11 rounded-[10px] bg-[#1f2328] hover:bg-[#2a3037] text-white transition-colors flex items-center justify-center text-[14px] font-medium disabled:opacity-60"
          >
            {busy ? 'Sending…' : '发送重置链接'}
          </button>
          <button
            type="button"
            onClick={() => switchMode('login')}
            className="text-[12px] text-sky2-300 hover:underline font-display self-start"
          >
            ← 返回登录
          </button>
        </form>
      )}

      {mode === 'reset' && (
        <form onSubmit={submitReset} className="w-full flex flex-col gap-2.5">
          <div className="text-[12px] text-ink-500 font-display text-center">
            设置新密码（30 分钟内的重置链接）
          </div>
          <Input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="新密码（至少 8 位）"
            autoComplete="new-password"
            inputSize="sm"
            required
          />
          <Input
            type="password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
            placeholder="确认新密码"
            autoComplete="new-password"
            inputSize="sm"
            required
          />
          <button
            type="submit"
            disabled={busy}
            className="h-11 rounded-[10px] bg-[#1f2328] hover:bg-[#2a3037] text-white transition-colors flex items-center justify-center text-[14px] font-medium disabled:opacity-60"
          >
            {busy ? 'Resetting…' : '重置密码'}
          </button>
        </form>
      )}

      {err && (
        <div className="text-[12px] text-red-600 text-center max-w-full break-words">{err}</div>
      )}
      {info && (
        <div className="text-[12px] text-ink-600 text-center max-w-full break-words">{info}</div>
      )}
    </div>
  )
}
