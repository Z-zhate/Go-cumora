/**
 * CompanySwitcher — small dropdown in the title bar that shows the active
 * tenant and lets the user hop between companies they're a member of. Lives
 * in TitleBar.tsx.
 *
 * The active company id is stored in the auth store and read by the API
 * client into the `x-company-id` header on every request, so switching here
 * routes all subsequent traffic to the new tenant.
 */
import type React from 'react'
import { useEffect, useRef, useState } from 'react'
import { api } from '@/api/client'
import { useApp } from '@/stores/app'
import { useAuth } from '@/stores/auth'

export function CompanySwitcher() {
  const companies = useAuth((s) => s.companies)
  const activeId = useAuth((s) => s.activeCompanyId)
  const setActive = useAuth((s) => s.setActiveCompany)
  const selectConversation = useApp((s) => s.selectConversation)
  const [open, setOpen] = useState(false)
  const popRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!open) return
    const onDoc = (e: MouseEvent) => {
      if (popRef.current && !popRef.current.contains(e.target as Node)) {
        setOpen(false)
      }
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [open])

  const active = companies.find((c) => c.id === activeId) ?? companies[0] ?? null

  const switchCompany = (id: string) => {
    if (id !== activeId) {
      selectConversation(null)
      setActive(id)
    }
    setOpen(false)
  }


  return (
    <div className="relative" style={{ WebkitAppRegion: 'no-drag' } as React.CSSProperties}>
      <button
        onClick={() => setOpen((v) => !v)}
        className="flex items-center gap-1.5 px-2 py-1 rounded-md text-[12px] font-medium text-ink-700 hover:bg-cloud transition"
        style={{ border: '1px solid var(--ink-100)', background: 'var(--paper)' }}
      >
        <span
          className="w-4 h-4 rounded grid place-items-center text-[10px] font-bold text-white"
          style={{ background: 'var(--skype-btn)' }}
        >
          {active ? active.name.charAt(0).toUpperCase() : '·'}
        </span>
        <span className="max-w-[140px] truncate">{active?.name ?? '无工作区'}</span>
        <span className="text-ink-300 text-[10px] leading-none">▾</span>
      </button>

      {open && (
        <div
          ref={popRef}
          className="absolute top-full mt-1 right-0 min-w-[240px] rounded-[10px] py-1.5 z-50"
          style={{
            background: 'var(--paper)',
            border: '1px solid var(--ink-100)',
            boxShadow: '0 12px 32px -8px rgba(10, 30, 60, 0.18), 0 4px 8px -2px rgba(10, 30, 60, 0.08)',
          }}
        >
          <div className="px-3 py-1 text-[10.5px] uppercase tracking-wide text-ink-300 font-display">
            切换工作区
          </div>
          {companies.map((c) => (
            <button
              key={c.id}
              onClick={() => switchCompany(c.id)}
              className="w-full px-3 py-1.5 flex items-center gap-2 text-left hover:bg-cloud transition"
            >
              <span
                className="w-5 h-5 rounded grid place-items-center text-[10px] font-bold text-white shrink-0"
                style={{ background: 'var(--skype-btn)' }}
              >
                {c.name.charAt(0).toUpperCase()}
              </span>
              <span className="flex-1 min-w-0">
                <span className="block text-[12.5px] text-ink-900 truncate">{c.name}</span>
                <span className="block text-[10.5px] text-ink-300 italic font-display">{c.role === 'owner' ? '所有者' : c.role === 'admin' ? '管理员' : c.role === 'member' ? '成员' : c.role}</span>
              </span>
              {c.id === activeId && <span className="text-skype-deep text-[12px]">●</span>}
            </button>
          ))}


        </div>
      )}
    </div>
  )
}
