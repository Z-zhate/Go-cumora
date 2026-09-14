/**
 * Shown to a returning OAuth visitor whose account is currently suspended.
 * Triggered by the `#suspended=1&email=...&reason=...` fragment that
 * handleCallback redirects to when the server-side `finalize` detects
 * `users.suspended_at IS NOT NULL`.
 *
 * Sibling to WaitlistConfirmedScreen — same chrome/styles, different
 * copy + the optional admin-supplied reason verbatim so the user can
 * dispute knowing exactly why they were locked out.
 *
 * Fragment is consumed once + scrubbed from the URL so a reload doesn't
 * stick the user on this screen; they fall back into the normal flow,
 * which (assuming they're still suspended) will re-issue the redirect
 * the next time they try to sign in.
 */
import { useState } from 'react'

interface CarriedSuspension { email: string | null; reason: string | null }

export function consumeSuspendedFragment(): CarriedSuspension | null {
  const hash = location.hash.replace(/^#/, '')
  if (!hash) return null
  const params = new URLSearchParams(hash)
  if (params.get('suspended') !== '1') return null
  const email = params.get('email')
  const reason = params.get('reason')
  history.replaceState(null, '', location.pathname + location.search)
  return { email, reason }
}

export function SuspendedScreen({ email, reason }: { email: string | null; reason: string | null }) {
  const [dismissed, setDismissed] = useState(false)
  if (dismissed) {
    // Falling out of the screen reloads → AuthGate decides what to render
    // next. The user has no active session (suspendUser deleted them all),
    // so they land back at the sign-in screen.
    location.reload()
    return null
  }
  return (
    <div className="cgpool-waitlist-screen">
      <div className="cgpool-waitlist-card">
        <div className="cgpool-waitlist-emoji" aria-hidden>🔒</div>
        <div className="cgpool-waitlist-title">你的账号已被暂停</div>
        <div className="cgpool-waitlist-sub" style={{ marginBottom: reason ? 16 : 24 }}>
          <span className="cgpool-waitlist-email">{email ?? '你的账号'}</span> 已被管理员暂时
          停用。
        </div>
        {reason ? (
          <div className="cgpool-suspended-reason" role="note">
            <div className="cgpool-suspended-reason-label">管理员给出的原因</div>
            <div className="cgpool-suspended-reason-body">{reason}</div>
          </div>
        ) : null}
        <div className="cgpool-waitlist-sub" style={{ marginTop: 16, marginBottom: 24 }}>
          如果你认为这是误判，请回复我们最近发给你的消息，或联系你的工作区所有者。
        </div>
        <button className="btn-ghost" onClick={() => setDismissed(true)}>
          完成
        </button>
      </div>
    </div>
  )
}
