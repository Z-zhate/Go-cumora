/**
 * Shown to a brand-new OAuth visitor whose sign-in attempt landed
 * them on the waitlist instead of creating an account. Triggered by
 * the `?waitlist=1&email=...` query (or legacy `#waitlist=1&...`
 * fragment) that handleCallback redirects to. The signal is consumed
 * once and scrubbed so a reload doesn't stick the user on this page
 * forever — they can re-attempt sign-in normally.
 */
import { useState } from 'react'
import { GetDesktopAppLink } from '@/components/GetDesktopAppLink'

interface CarriedWaitlist { email: string | null }

export function consumeWaitlistFragment(): CarriedWaitlist | null {
  const search = new URLSearchParams(location.search)
  const hash = new URLSearchParams(location.hash.replace(/^#/, ''))
  // Query string is the new shape (survives cross-origin redirects that
  // drop fragments); hash kept as a fallback for older server builds.
  const fromQuery = search.get('waitlist') === '1'
  const fromHash = hash.get('waitlist') === '1'
  if (!fromQuery && !fromHash) return null
  const email = (fromQuery ? search.get('email') : hash.get('email'))
  // Scrub both the waitlist params and any leftover hash so a refresh
  // lands the user back on the normal sign-in flow.
  if (fromQuery) {
    search.delete('waitlist')
    search.delete('email')
  }
  const q = search.toString()
  history.replaceState(null, '', location.pathname + (q ? `?${q}` : ''))
  return { email }
}

export function WaitlistConfirmedScreen({ email }: { email: string | null }) {
  const [dismissed, setDismissed] = useState(false)
  if (dismissed) {
    // Falling out of the screen reloads → AuthGate decides what to render
    // next based on the (still-empty) auth store.
    location.reload()
    return null
  }
  return (
    <div className="cgpool-waitlist-screen">
      <div className="cgpool-waitlist-card">
        <div className="cgpool-waitlist-emoji">⏳</div>
        <div className="cgpool-waitlist-title">你已进入候补名单</div>
        <div className="cgpool-waitlist-sub" style={{ marginBottom: 18 }}>
          已保存 <span className="cgpool-waitlist-email">{email ?? '你的邮箱'}</span>，账号就绪后会第一时间通知你。无需其他操作。
        </div>
        <div style={{ marginBottom: 24, fontSize: 12.5, color: 'var(--ink-400)', fontStyle: 'italic' }}>
          想抢先一步？ <GetDesktopAppLink variant="text" /> ——审批一通过，一键即可进入你的工作区。
        </div>
        <button className="btn-ghost" onClick={() => setDismissed(true)}>
          完成
        </button>
      </div>
    </div>
  )
}
