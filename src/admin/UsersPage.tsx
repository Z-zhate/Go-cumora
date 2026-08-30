/**
 * Users — paginated, searchable, with inline detail expand + tier /
 * admin toggles per row.
 */
import { useCallback, useEffect, useState } from 'react'
import { adminApi, type AdminUser, type AdminUserDetail, type AdminStats, type PodConfig, type PodService, type Tier } from './api'
import { Pager } from './Pager'
import { useAuth } from '@/stores/auth'

const PAGE = 50

export function UsersPage({ stats }: { stats: AdminStats | null }) {
  const meId = useAuth((s) => s.user?.id ?? null)
  const [q, setQ] = useState('')
  const [tier, setTier] = useState<Tier | ''>('')
  const [items, setItems] = useState<AdminUser[]>([])
  const [total, setTotal] = useState(0)
  const [offset, setOffset] = useState(0)
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState<string | null>(null)
  const [expandedId, setExpandedId] = useState<string | null>(null)
  const [showCreate, setShowCreate] = useState(false)

  const load = useCallback(async (nextOffset: number) => {
    setLoading(true); setErr(null)
    try {
      const r = await adminApi.listUsers({ q, tier, limit: PAGE, offset: nextOffset })
      setItems(r.items); setTotal(r.total); setOffset(r.offset)
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally { setLoading(false) }
  }, [q, tier])

  // Reload on search/filter change with a light debounce so each keystroke
  // doesn't spam the API.
  useEffect(() => {
    const t = setTimeout(() => { void load(0) }, q ? 250 : 0)
    return () => clearTimeout(t)
  }, [q, tier, load])

  const onTierChange = async (u: AdminUser, next: Tier) => {
    if (u.tier === next) return
    try {
      const updated = await adminApi.patchUser(u.id, { tier: next })
      setItems((rows) => rows.map((r) => (r.id === u.id ? updated : r)))
    } catch (e) { alert(`tier update failed: ${e instanceof Error ? e.message : e}`) }
  }

  const onAdminToggle = async (u: AdminUser) => {
    if (u.id === meId && u.isAdmin) {
      alert("You can't remove your own admin bit.")
      return
    }
    try {
      const updated = await adminApi.patchUser(u.id, { isAdmin: !u.isAdmin })
      setItems((rows) => rows.map((r) => (r.id === u.id ? updated : r)))
    } catch (e) { alert(`admin toggle failed: ${e instanceof Error ? e.message : e}`) }
  }

  /** Suspend / unsuspend. The server enforces "can't suspend self" too —
   *  this client-side guard just spares the operator the round-trip + alert. */
  const onSuspendToggle = async (u: AdminUser): Promise<AdminUser | null> => {
    if (u.id === meId && !u.suspended) {
      alert("You can't suspend yourself.")
      return null
    }
    try {
      if (u.suspended) {
        const updated = await adminApi.unsuspendUser(u.id)
        setItems((rows) => rows.map((r) => (r.id === u.id ? updated : r)))
        return updated
      }
      // Prompt for a reason — surfaced to the user verbatim on the
      // suspended screen so it helps to be specific. Cancelling the
      // prompt aborts the action entirely. Empty string OK (means
      // "no reason given").
      const reason = window.prompt(
        `Suspend ${u.name} (${u.email})?\n\nOptional reason — shown to the user on the lockout screen:`,
        '',
      )
      if (reason === null) return null
      const trimmed = reason.trim()
      const updated = await adminApi.suspendUser(u.id, trimmed || null)
      setItems((rows) => rows.map((r) => (r.id === u.id ? updated : r)))
      return updated
    } catch (e) {
      alert(`suspension toggle failed: ${e instanceof Error ? e.message : e}`)
      return null
    }
  }

  return (
    <div className="admin-page">
      <header className="admin-page-head">
        <div>
          <h1 className="admin-h1">Users</h1>
          <div className="admin-sub">
            {stats
              ? <>{stats.users.total} total · {stats.users.admins} admin · {stats.users.tiers.free} free · {stats.users.tiers.pro} pro · {stats.users.tiers.max} max</>
              : <>&nbsp;</>}
          </div>
        </div>
        <div className="admin-filters">
          <input
            type="search" placeholder="email or name" className="admin-input"
            value={q} onChange={(e) => setQ(e.target.value)}
          />
          <select className="admin-select" value={tier} onChange={(e) => setTier(e.target.value as Tier | '')}>
            <option value="">All tiers</option>
            <option value="free">Free</option>
            <option value="pro">Pro</option>
            <option value="max">Max</option>
          </select>
          <button type="button" className="btn-ghost" onClick={() => setShowCreate((v) => !v)}>
            {showCreate ? 'Cancel' : '+ Create user'}
          </button>
        </div>
      </header>

      {showCreate && (
        <CreateUserForm onCreated={() => { setShowCreate(false); void load(0) }} />
      )}

      {err && <div className="admin-banner-err">{err}</div>}

      <div className="admin-table">
        <div className="admin-thead">
          <div>User</div>
          <div>Tier</div>
          <div>Admin</div>
          <div>Companies</div>
          <div>Joined</div>
          <div>Last login</div>
        </div>
        {loading && items.length === 0 && <div className="admin-row admin-empty">Loading…</div>}
        {!loading && items.length === 0 && <div className="admin-row admin-empty">No users match.</div>}
        {items.map((u) => (
          <UserRow
            key={u.id} u={u} expanded={expandedId === u.id}
            onToggleExpand={() => setExpandedId((cur) => (cur === u.id ? null : u.id))}
            onTierChange={(t) => onTierChange(u, t)}
            onAdminToggle={() => onAdminToggle(u)}
            onSuspendToggle={() => onSuspendToggle(u)}
            isMe={u.id === meId}
          />
        ))}
      </div>

      <Pager total={total} pageSize={PAGE} offset={offset} loading={loading} onPage={(o) => void load(o)} />
    </div>
  )
}

function UserRow({ u, expanded, onToggleExpand, onTierChange, onAdminToggle, onSuspendToggle, isMe }: {
  u: AdminUser
  expanded: boolean
  onToggleExpand: () => void
  onTierChange: (t: Tier) => void
  onAdminToggle: () => void
  onSuspendToggle: () => Promise<AdminUser | null>
  isMe: boolean
}) {
  const [detail, setDetail] = useState<AdminUserDetail | null>(null)
  const [loadingDetail, setLoadingDetail] = useState(false)

  useEffect(() => {
    if (!expanded || detail) return
    setLoadingDetail(true)
    adminApi.getUser(u.id)
      .then(setDetail)
      .catch((e) => alert(`load failed: ${e instanceof Error ? e.message : e}`))
      .finally(() => setLoadingDetail(false))
  }, [expanded, detail, u.id])

  // Detail drawer's suspend action — keep the AdminUserDetail snapshot in
  // sync with the freshly-patched row from the parent, so the reason
  // / actor / timestamp re-render without re-fetching.
  const handleSuspendClick = async () => {
    const updated = await onSuspendToggle()
    if (updated && detail) {
      setDetail({ ...detail, ...updated })
    }
  }

  return (
    <>
      <div className={`admin-row ${u.suspended ? 'admin-row-suspended' : ''}`} onClick={onToggleExpand} role="button">
        <div className="admin-cell-user">
          <img className="admin-avatar" src={u.avatarUrl} alt="" loading="lazy" />
          <div className="admin-cell-user-text">
            <div className="admin-cell-user-name">
              {u.name}
              {isMe && <span className="admin-pill admin-pill-soft" style={{ marginLeft: 8 }}>you</span>}
              {u.suspended && <span className="admin-pill admin-pill-warn" style={{ marginLeft: 8 }}>suspended</span>}
            </div>
            <div className="admin-cell-user-email">{u.email}</div>
            {u.username && <div className="admin-cell-user-email">@{u.username}</div>}
          </div>
        </div>
        <div onClick={(e) => e.stopPropagation()} data-label="Tier">
          <select className="admin-select admin-select-sm"
            value={u.tier} onChange={(e) => onTierChange(e.target.value as Tier)}>
            <option value="free">Free</option>
            <option value="pro">Pro</option>
            <option value="max">Max</option>
          </select>
        </div>
        <div onClick={(e) => e.stopPropagation()} data-label="Admin">
          <button
            className={`admin-toggle ${u.isAdmin ? 'is-on' : ''}`}
            onClick={onAdminToggle}
            disabled={isMe && u.isAdmin}
            title={isMe && u.isAdmin ? "Can't remove your own admin" : ''}
          >
            {u.isAdmin ? 'admin' : '—'}
          </button>
        </div>
        <div data-label="Companies">{u.companyCount}</div>
        <div className="admin-cell-mono" data-label="Joined">{fmtDate(u.createdAt)}</div>
        <div className="admin-cell-mono" data-label="Last login">{u.lastLoginAt ? fmtDate(u.lastLoginAt) : '—'}</div>
      </div>
      {expanded && (
        <div className="admin-row-detail">
          {loadingDetail && <div className="admin-empty">Loading details…</div>}
          {detail && (
            <div className="admin-detail-grid">
              <DetailField label="User ID" value={detail.id} mono />
              <DetailField label="sub2api ID" value={detail.sub2apiUserId ? String(detail.sub2apiUserId) : '—'} mono />
              <DetailField label="Created"   value={fmtDateTime(detail.createdAt)} mono />
              <DetailField label="Last login" value={detail.lastLoginAt ? fmtDateTime(detail.lastLoginAt) : '—'} mono />
              {/* Suspension card — only shown when the row IS suspended. We
                  surface the reason, who suspended them, and when, so the
                  operator has all the context before deciding to unsuspend. */}
              {detail.suspended && (
                <div className="admin-detail-suspended">
                  <div className="admin-detail-label">Suspended</div>
                  <div className="admin-detail-suspended-meta">
                    {detail.suspendedAt ? fmtDateTime(detail.suspendedAt) : '—'}
                    {detail.suspendedBy ? <> · by <span className="admin-cell-mono">{detail.suspendedBy}</span></> : null}
                  </div>
                  {detail.suspensionReason && (
                    <div className="admin-detail-suspended-reason">{detail.suspensionReason}</div>
                  )}
                </div>
              )}
              <div className="admin-detail-actions">
                <button
                  className={`btn-ghost ${detail.suspended ? '' : 'admin-btn-danger'}`}
                  onClick={handleSuspendClick}
                  disabled={isMe && !detail.suspended}
                  title={isMe && !detail.suspended ? "You can't suspend yourself" : ''}
                >
                  {detail.suspended ? 'Unsuspend' : 'Suspend account'}
                </button>
              </div>
              <div className="admin-detail-companies">
                <div className="admin-detail-label">Account</div>
                <AccountActions userId={u.id} detail={detail} onUpdated={(patch) => setDetail({ ...detail, ...patch })} />
              </div>
              <div className="admin-detail-companies">
                <PodConfigEditor userId={u.id} />
              </div>
              <div className="admin-detail-companies">
                <div className="admin-detail-label">Companies ({detail.companies.length})</div>
                {detail.companies.length === 0 && <div className="admin-empty">No companies.</div>}
                {detail.companies.map((c) => (
                  <div key={c.id} className="admin-detail-company">
                    <div>
                      <div style={{ fontWeight: 600 }}>{c.name}</div>
                      <div className="admin-cell-user-email">{c.slug} · {c.role}</div>
                    </div>
                    <div className="admin-cell-mono">{c.agentCount} agents</div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </>
  )
}

function DetailField({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="admin-detail-field">
      <div className="admin-detail-label">{label}</div>
      <div className={mono ? 'admin-cell-mono' : ''}>{value}</div>
    </div>
  )
}

function fmtDate(iso: string): string {
  const d = new Date(iso)
  return d.toLocaleDateString(undefined, { year: '2-digit', month: 'short', day: 'numeric' })
}
function fmtDateTime(iso: string): string {
  const d = new Date(iso)
  return d.toLocaleString(undefined, { year: '2-digit', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })
}

/** Inline create-user form (admin provisioning). Same fields as
 *  self-registration plus a tier picker. */
function CreateUserForm({ onCreated }: { onCreated: () => void }) {
  const [username, setUsername] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [tier, setTier] = useState<Tier>('free')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<string | null>(null)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true); setErr(null)
    try {
      await adminApi.createUser({
        username, email, password,
        displayName: displayName.trim() || undefined,
        tier,
      })
      onCreated()
    } catch (cause) {
      setErr(cause instanceof Error ? cause.message : String(cause))
      setBusy(false)
    }
  }

  return (
    <form className="admin-create-form" onSubmit={submit}>
      <div className="admin-create-grid">
        <input className="admin-input" placeholder="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
        <input className="admin-input" type="email" placeholder="email" value={email} onChange={(e) => setEmail(e.target.value)} required />
        <input className="admin-input" type="password" placeholder="password (min 8)" value={password} onChange={(e) => setPassword(e.target.value)} required minLength={8} />
        <input className="admin-input" placeholder="display name (optional)" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
        <select className="admin-select" value={tier} onChange={(e) => setTier(e.target.value as Tier)}>
          <option value="free">Free</option>
          <option value="pro">Pro</option>
          <option value="max">Max</option>
        </select>
        <button type="submit" className="btn-primary" disabled={busy}>{busy ? 'Creating…' : 'Create'}</button>
      </div>
      {err && <div className="admin-banner-err">{err}</div>}
    </form>
  )
}

/** Username rename + password reset for one user. */
function AccountActions({ userId, detail, onUpdated }: {
  userId: string
  detail: AdminUserDetail
  onUpdated: (patch: Partial<AdminUser>) => void
}) {
  const [username, setUsername] = useState(detail.username ?? '')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<string | null>(null)

  const saveUsername = async () => {
    setBusy(true); setMsg(null)
    try {
      const updated = await adminApi.patchUser(userId, { username: username.trim() })
      onUpdated(updated)
      setMsg('Username saved.')
    } catch (cause) {
      setMsg(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setBusy(false)
    }
  }

  const resetPassword = async () => {
    const pw = window.prompt(`Reset password for ${detail.email}?\n\nThe user will be signed out everywhere and must use the new password.`)
    if (pw === null) return
    setBusy(true); setMsg(null)
    try {
      await adminApi.patchUser(userId, { password: pw })
      setMsg('Password reset — user signed out on all devices.')
    } catch (cause) {
      setMsg(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="admin-account-actions">
      <input
        className="admin-input"
        placeholder="username"
        value={username}
        onChange={(e) => setUsername(e.target.value)}
        disabled={busy}
      />
      <button type="button" className="btn-ghost" onClick={saveUsername} disabled={busy || username === (detail.username ?? '')}>
        Save username
      </button>
      <button type="button" className="btn-ghost admin-btn-danger" onClick={resetPassword} disabled={busy}>
        Reset password
      </button>
      {msg && <span className="admin-account-msg">{msg}</span>}
    </div>
  )
}

/** Per-user k3s pod service configuration (openai | codex | claude).
 *  env is edited as KEY=VALUE lines. */
function PodConfigEditor({ userId }: { userId: string }) {
  const [loaded, setLoaded] = useState(false)
  const [cfg, setCfg] = useState<PodConfig | null>(null)
  const [service, setService] = useState<PodService>('openai')
  const [model, setModel] = useState('')
  const [fastModel, setFastModel] = useState('')
  const [image, setImage] = useState('')
  const [envText, setEnvText] = useState('')
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState<string | null>(null)

  useEffect(() => {
    if (loaded) return
    setLoaded(true)
    adminApi.getPodConfig(userId)
      .then((c) => {
        setCfg(c)
        if (c) {
          setService(c.service)
          setModel(c.model ?? '')
          setFastModel(c.fastModel ?? '')
          setImage(c.image ?? '')
          setEnvText(Object.entries(c.env).map(([k, v]) => `${k}=${v}`).join('\n'))
        }
      })
      .catch((e) => setMsg(`load failed: ${e instanceof Error ? e.message : e}`))
  }, [loaded, userId])

  const parseEnv = (text: string): Record<string, string> => {
    const out: Record<string, string> = {}
    for (const line of text.split('\n')) {
      const t = line.trim()
      if (!t || t.startsWith('#')) continue
      const eq = t.indexOf('=')
      if (eq <= 0) continue
      out[t.slice(0, eq).trim()] = t.slice(eq + 1).trim()
    }
    return out
  }

  const save = async () => {
    setBusy(true); setMsg(null)
    try {
      await adminApi.putPodConfig(userId, {
        service,
        model: model.trim() || null,
        fastModel: fastModel.trim() || null,
        image: image.trim() || null,
        env: parseEnv(envText),
      })
      setMsg('Pod config saved — applies to this user\u2019s agents on next pod spawn.')
    } catch (cause) {
      setMsg(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="admin-pod-config">
      <div className="admin-detail-label">k3s Pod service config {cfg ? '' : '(default)'}</div>
      <div className="admin-pod-grid">
        <select className="admin-select" value={service} onChange={(e) => setService(e.target.value as PodService)}>
          <option value="openai">openai</option>
          <option value="codex">codex</option>
          <option value="claude">claude</option>
        </select>
        <input className="admin-input" placeholder="model (e.g. minimax-m2.5)" value={model} onChange={(e) => setModel(e.target.value)} />
        <input className="admin-input" placeholder="fast model" value={fastModel} onChange={(e) => setFastModel(e.target.value)} />
        <input className="admin-input" placeholder="image override" value={image} onChange={(e) => setImage(e.target.value)} />
      </div>
      <textarea
        className="admin-input admin-pod-env"
        placeholder={'env overrides, one per line:\nANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic\nANTHROPIC_MODEL=minimax-m2.5'}
        value={envText}
        onChange={(e) => setEnvText(e.target.value)}
        rows={4}
      />
      <div className="admin-pod-actions">
        <button type="button" className="btn-primary" onClick={save} disabled={busy}>{busy ? 'Saving…' : 'Save pod config'}</button>
        {msg && <span className="admin-account-msg">{msg}</span>}
      </div>
    </div>
  )
}
