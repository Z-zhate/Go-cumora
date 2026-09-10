/**
 * Waitlist queue. Three sub-tabs: pending / approved / rejected.
 * Approve calls the server which provisions everything (user + company
 * + sub2api) then deletes is row from the queue.
 */
import { useCallback, useEffect, useState } from 'react'
import { adminApi, type AdminWaitlistEntry } from './api'
import { Pager } from './Pager'

type Tab = 'pending' | 'approved' | 'rejected'

const PAGE = 50
const TAB_LABELS: Record<Tab, string> = { pending: '待处理', approved: '已批准', rejected: '已拒绝' }

export function WaitlistPage({ onChanged }: { onChanged: () => void }) {
  const [tab, setTab] = useState<Tab>('pending')
  const [q, setQ] = useState('')
  const [items, setItems] = useState<AdminWaitlistEntry[]>([])
  const [total, setTotal] = useState(0)
  const [offset, setOffset] = useState(0)
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState<string | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)

  const load = useCallback(async (nextOffset: number) => {
    setLoading(true); setErr(null)
    try {
      const r = await adminApi.listWaitlist({ status: tab, q, limit: PAGE, offset: nextOffset })
      setItems(r.items); setTotal(r.total); setOffset(r.offset)
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    } finally { setLoading(false) }
  }, [tab, q])

  useEffect(() => {
    const t = setTimeout(() => { void load(0) }, q ? 250 : 0)
    return () => clearTimeout(t)
  }, [q, tab, load])

  const approve = async (entry: AdminWaitlistEntry) => {
    if (busyId) return
    if (!confirm(`批准 ${entry.email}？\n这将创建真实的用户、工作区和 sub2api 账号。`)) return
    setBusyId(entry.id)
    try {
      await adminApi.approveWaitlist(entry.id)
      await load(offset)
      onChanged()
    } catch (e) {
      alert(`批准失败：${e instanceof Error ? e.message : e}`)
    } finally { setBusyId(null) }
  }

  const reject = async (entry: AdminWaitlistEntry) => {
    if (busyId) return
    const note = prompt(`拒绝 ${entry.email}？可选备注：`, '')
    if (note === null) return
    setBusyId(entry.id)
    try {
      await adminApi.rejectWaitlist(entry.id, note.trim() || undefined)
      await load(offset)
      onChanged()
    } catch (e) {
      alert(`拒绝失败：${e instanceof Error ? e.message : e}`)
    } finally { setBusyId(null) }
  }

  return (
    <div className="admin-page">
      <header className="admin-page-head">
        <div>
          <h1 className="admin-h1">候补名单</h1>
          <div className="admin-sub">
            决定谁能加入。批准后将自动完成账号的全部开通。
          </div>
        </div>
        <div className="admin-filters">
          <input
            type="search"
            placeholder="邮箱、姓名、来源、备注"
            className="admin-input"
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
        </div>
      </header>

      <div className="admin-tabs">
        {(['pending', 'approved', 'rejected'] as Tab[]).map((t) => (
          <button key={t}
            className={`admin-tab${tab === t ? ' is-active' : ''}`}
            onClick={() => setTab(t)}
          >
            {TAB_LABELS[t]}
          </button>
        ))}
      </div>

      {err && <div className="admin-banner-err">{err}</div>}

      <div className="admin-table">
        <div className="admin-thead admin-thead-waitlist">
          <div>用户</div>
          <div>来源</div>
          <div>申请时间</div>
          <div>处理时间</div>
          <div>操作</div>
        </div>
        {loading && items.length === 0 && <div className="admin-row admin-empty">加载中…</div>}
        {!loading && items.length === 0 && (
          <div className="admin-row admin-empty">
            {q
              ? `没有符合条件的${TAB_LABELS[tab]}记录。`
              : tab === 'pending' ? '暂无待处理申请。' : `暂无${TAB_LABELS[tab]}记录。`}
          </div>
        )}
        {items.map((entry) => (
          <div key={entry.id} className="admin-row admin-row-waitlist">
            <div className="admin-cell-user">
              <img className="admin-avatar" src={entry.avatarUrl} alt="" loading="lazy" />
              <div className="admin-cell-user-text">
                <div className="admin-cell-user-name">{entry.displayName}</div>
                <div className="admin-cell-user-email">{entry.email}</div>
                {entry.note && <div className="admin-note">备注：{entry.note}</div>}
              </div>
            </div>
            <div data-label="来源">
              <span className={`admin-pill admin-pill-${entry.provider}`}>{entry.provider}</span>
            </div>
            <div className="admin-cell-mono" data-label="申请时间">{fmtDateTime(entry.requestedAt)}</div>
            <div className="admin-cell-mono" data-label="处理时间">
              {entry.decidedAt ? fmtDateTime(entry.decidedAt) : '—'}
            </div>
            <div className="admin-row-actions">
              {tab === 'pending' ? (
                <>
                  <button className="btn-primary"
                    disabled={busyId === entry.id}
                    onClick={() => approve(entry)}
                  >
                    {busyId === entry.id ? '…' : '批准'}
                  </button>
                  <button className="btn-ghost"
                    disabled={busyId === entry.id}
                    onClick={() => reject(entry)}
                  >
                    拒绝
                  </button>
                </>
              ) : (
                <span className="admin-sub">{entry.status}</span>
              )}
            </div>
          </div>
        ))}
      </div>

      <Pager total={total} pageSize={PAGE} offset={offset} loading={loading} onPage={(o) => void load(o)} />
    </div>
  )
}

function fmtDateTime(iso: string): string {
  const d = new Date(iso)
  return d.toLocaleString(undefined, { year: '2-digit', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })
}
