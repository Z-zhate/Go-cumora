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
    } catch (e) { alert(`更新等级失败：${e instanceof Error ? e.message : e}`) }
  }

  const onAdminToggle = async (u: AdminUser) => {
    if (u.id === meId && u.isAdmin) {
      alert('不能移除自己的管理员身份。')
      return
    }
    try {
      const updated = await adminApi.patchUser(u.id, { isAdmin: !u.isAdmin })
      setItems((rows) => rows.map((r) => (r.id === u.id ? updated : r)))
    } catch (e) { alert(`切换管理员失败：${e instanceof Error ? e.message : e}`) }
  }

  /** Suspend / unsuspend. The server enforces "can't suspend self" too —
   *  this client-side guard just spares the operator the round-trip + alert. */
  const onSuspendToggle = async (u: AdminUser): Promise<AdminUser | null> => {
    if (u.id === meId && !u.suspended) {
      alert('不能停用自己。')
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
        `停用 ${u.name}（${u.email}）？\n\n可选原因——将显示给被停用的用户：`,
        '',
      )
      if (reason === null) return null
      const trimmed = reason.trim()
      const updated = await adminApi.suspendUser(u.id, trimmed || null)
      setItems((rows) => rows.map((r) => (r.id === u.id ? updated : r)))
      return updated
    } catch (e) {
      alert(`停用/恢复失败：${e instanceof Error ? e.message : e}`)
      return null
    }
  }

  return (
    <div className="admin-page">
      <header className="admin-page-head">
        <div>
          <h1 className="admin-h1">用户</h1>
          <div className="admin-sub">
            {stats
              ? <>{stats.users.total} 人 · {stats.users.admins} 名管理员 · free {stats.users.tiers.free} · pro {stats.users.tiers.pro} · max {stats.users.tiers.max}</>
              : <>&nbsp;</>}
          </div>
        </div>
        <div className="admin-filters">
          <input
            type="search" placeholder="邮箱或姓名" className="admin-input"
            value={q} onChange={(e) => setQ(e.target.value)}
          />
          <select className="admin-select" value={tier} onChange={(e) => setTier(e.target.value as Tier | '')}>
            <option value="">全部等级</option>
            <option value="free">免费</option>
            <option value="pro">Pro</option>
            <option value="max">Max</option>
          </select>
          <button type="button" className="btn-ghost" onClick={() => setShowCreate((v) => !v)}>
            {showCreate ? '取消' : '+ 新建用户'}
          </button>
        </div>
      </header>

      {showCreate && (
        <CreateUserForm onCreated={() => { setShowCreate(false); void load(0) }} />
      )}

      {err && <div className="admin-banner-err">{err}</div>}

      <div className="admin-table">
        <div className="admin-thead">
          <div>用户</div>
          <div>等级</div>
          <div>管理员</div>
          <div>公司</div>
          <div>注册时间</div>
          <div>最近登录</div>
        </div>
        {loading && items.length === 0 && <div className="admin-row admin-empty">加载中…</div>}
        {!loading && items.length === 0 && <div className="admin-row admin-empty">没有符合条件的用户。</div>}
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
      .catch((e) => alert(`加载失败：${e instanceof Error ? e.message : e}`))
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
              {isMe && <span className="admin-pill admin-pill-soft" style={{ marginLeft: 8 }}>你</span>}
              {u.suspended && <span className="admin-pill admin-pill-warn" style={{ marginLeft: 8 }}>已停用</span>}
            </div>
            <div className="admin-cell-user-email">{u.email}</div>
            {u.username && <div className="admin-cell-user-email">@{u.username}</div>}
          </div>
        </div>
        <div onClick={(e) => e.stopPropagation()} data-label="等级">
          <select className="admin-select admin-select-sm"
            value={u.tier} onChange={(e) => onTierChange(e.target.value as Tier)}>
            <option value="free">免费</option>
            <option value="pro">Pro</option>
            <option value="max">Max</option>
          </select>
        </div>
        <div onClick={(e) => e.stopPropagation()} data-label="管理员">
          <button
            className={`admin-toggle ${u.isAdmin ? 'is-on' : ''}`}
            onClick={onAdminToggle}
            disabled={isMe && u.isAdmin}
            title={isMe && u.isAdmin ? '不能移除自己的管理员身份' : ''}
          >
            {u.isAdmin ? '管理员' : '—'}
          </button>
        </div>
        <div data-label="公司">{u.companyCount}</div>
        <div className="admin-cell-mono" data-label="注册时间">{fmtDate(u.createdAt)}</div>
        <div className="admin-cell-mono" data-label="最近登录">{u.lastLoginAt ? fmtDate(u.lastLoginAt) : '—'}</div>
      </div>
      {expanded && (
        <div className="admin-row-detail">
          {loadingDetail && <div className="admin-empty">详情加载中…</div>}
          {detail && (
            <div className="admin-detail-grid">
              <DetailField label="用户 ID" value={detail.id} mono />
              <DetailField label="sub2api ID" value={detail.sub2apiUserId ? String(detail.sub2apiUserId) : '—'} mono />
              <DetailField label="创建时间"   value={fmtDateTime(detail.createdAt)} mono />
              <DetailField label="最近登录" value={detail.lastLoginAt ? fmtDateTime(detail.lastLoginAt) : '—'} mono />
              {/* Suspension card — only shown when the row IS suspended. We
                  surface the reason, who suspended them, and when, so the
                  operator has all the context before deciding to unsuspend. */}
              {detail.suspended && (
                <div className="admin-detail-suspended">
                  <div className="admin-detail-label">已停用</div>
                  <div className="admin-detail-suspended-meta">
                    {detail.suspendedAt ? fmtDateTime(detail.suspendedAt) : '—'}
                    {detail.suspendedBy ? <> · 操作人：<span className="admin-cell-mono">{detail.suspendedBy}</span></> : null}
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
                  title={isMe && !detail.suspended ? '不能停用自己' : ''}
                >
                  {detail.suspended ? '恢复' : '停用账号'}
                </button>
              </div>
              <div className="admin-detail-companies">
                <div className="admin-detail-label">账号</div>
                <AccountActions userId={u.id} detail={detail} onUpdated={(patch) => setDetail({ ...detail, ...patch })} />
              </div>
              <div className="admin-detail-companies">
                <PodConfigEditor userId={u.id} />
              </div>
              <div className="admin-detail-companies">
                <div className="admin-detail-label">公司（{detail.companies.length}）</div>
                {detail.companies.length === 0 && <div className="admin-empty">暂无公司。</div>}
                {detail.companies.map((c) => (
                  <div key={c.id} className="admin-detail-company">
                    <div>
                      <div style={{ fontWeight: 600 }}>{c.name}</div>
                      <div className="admin-cell-user-email">{c.slug} · {c.role}</div>
                    </div>
                    <div className="admin-cell-mono">{c.agentCount} 个智能体</div>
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
        <input className="admin-input" placeholder="用户名" value={username} onChange={(e) => setUsername(e.target.value)} required />
        <input className="admin-input" type="email" placeholder="邮箱" value={email} onChange={(e) => setEmail(e.target.value)} required />
        <input className="admin-input" type="password" placeholder="密码（至少 8 位）" value={password} onChange={(e) => setPassword(e.target.value)} required minLength={8} />
        <input className="admin-input" placeholder="显示名（可选）" value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
        <select className="admin-select" value={tier} onChange={(e) => setTier(e.target.value as Tier)}>
          <option value="free">免费</option>
          <option value="pro">Pro</option>
          <option value="max">Max</option>
        </select>
        <button type="submit" className="btn-primary" disabled={busy}>{busy ? '创建中…' : '创建'}</button>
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
      setMsg('用户名已保存。')
    } catch (cause) {
      setMsg(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setBusy(false)
    }
  }

  const resetPassword = async () => {
    const pw = window.prompt(`为 ${detail.email} 重置密码？

该用户将在所有设备上退出登录，并需使用新密码。`)
    if (pw === null) return
    setBusy(true); setMsg(null)
    try {
      await adminApi.patchUser(userId, { password: pw })
      setMsg('密码已重置——该用户已在所有设备上退出登录。')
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
        placeholder="用户名"
        value={username}
        onChange={(e) => setUsername(e.target.value)}
        disabled={busy}
      />
      <button type="button" className="btn-ghost" onClick={saveUsername} disabled={busy || username === (detail.username ?? '')}>
        保存用户名
      </button>
      <button type="button" className="btn-ghost admin-btn-danger" onClick={resetPassword} disabled={busy}>
        重置密码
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
      .catch((e) => setMsg(`加载失败：${e instanceof Error ? e.message : e}`))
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
      setMsg('Pod 配置已保存——将在下次拉起 Pod 时对该用户的智能体生效。')
    } catch (cause) {
      setMsg(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="admin-pod-config">
      <div className="admin-detail-label">k3s Pod 服务配置 {cfg ? '' : '（默认）'}</div>
      <div className="admin-pod-grid">
        <select className="admin-select" value={service} onChange={(e) => setService(e.target.value as PodService)}>
          <option value="openai">openai</option>
          <option value="codex">codex</option>
          <option value="claude">claude</option>
        </select>
        <input className="admin-input" placeholder="模型（如 minimax-m2.5）" value={model} onChange={(e) => setModel(e.target.value)} />
        <input className="admin-input" placeholder="快速模型" value={fastModel} onChange={(e) => setFastModel(e.target.value)} />
        <input className="admin-input" placeholder="镜像覆盖" value={image} onChange={(e) => setImage(e.target.value)} />
      </div>
      <textarea
        className="admin-input admin-pod-env"
        placeholder={'环境变量覆盖，每行一条：\nANTHROPIC_BASE_URL=https://api.minimaxi.com/anthropic\nANTHROPIC_MODEL=minimax-m2.5'}
        value={envText}
        onChange={(e) => setEnvText(e.target.value)}
        rows={4}
      />
      <div className="admin-pod-actions">
        <button type="button" className="btn-primary" onClick={save} disabled={busy}>{busy ? '保存中…' : '保存 Pod 配置'}</button>
        {msg && <span className="admin-account-msg">{msg}</span>}
      </div>
    </div>
  )
}
