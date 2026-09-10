import { useEffect, useMemo, useState } from 'react'
import { Avatar } from '@/components/Avatar'
import { cn } from '@/lib/utils'
import { useApp } from '@/stores/app'
import { useAuth, useMe } from '@/stores/auth'
import { useParticipants } from '@/stores/participants'
import { useConversations } from '@/stores/conversations'
import { useWhispers } from '@/stores/whispers'
import { usePrefs } from '@/stores/preferences'
import { CompanySwitcher } from '@/components/CompanySwitcher'
import { getPushStatus, initPushNotifications, teardownPushNotifications, type PushStatus } from '@/lib/push'
import { api } from '@/api/client'
import type { Participant } from '@/types'

interface ToggleablePref { key: string; lbl: string; sub: string; default?: boolean }

const TOGGLE_PREFS: ToggleablePref[] = [
  { key: 'notify.push',          lbl: '推送通知',          sub: '应用关闭时的横幅与角标提醒',       default: true },
  { key: 'notify.group_pull',    lbl: '群组拉取时通知',       sub: '当智能体把你拉入时',           default: true },
  { key: 'notify.mention',       lbl: '被提及时通知',         sub: '当智能体 @ 你时',              default: true },
  { key: 'ui.typing_indicators', lbl: '显示输入中指示',       sub: '查看智能体正在起草时',         default: true },
  { key: 'ui.reduce_motion',     lbl: '减弱动效',           sub: '减少动画',                   default: false },
  { key: 'agents.new_tools_ok',  lbl: '智能体可调用新工具',     sub: '在已授予权限范围内',             default: true },
]

export function MobileMe() {
  const authUser = useAuth((s) => s.user)
  const meId = useMe()
  const companies = useAuth((s) => s.companies)
  const activeCompanyId = useAuth((s) => s.activeCompanyId)
  const byId = useParticipants((s) => s.byId)
  const convoList = useConversations((s) => s.list)
  const whisperList = useWhispers((s) => s.list)
  const prefs = usePrefs((s) => s.prefs)
  const autonomy = usePrefs((s) => s.autonomy)
  const setPref = usePrefs((s) => s.setPref)

  // Real "me" participant (carries Gravatar / status). Falls back to a
  // synthesized record from the auth user if the store hasn't hydrated yet.
  const me: Participant = useMemo(() => {
    const stored = meId ? byId[meId] : null
    if (stored) return stored
    return {
      id: authUser?.id ?? 'me',
      kind: 'human',
      name: authUser?.name ?? '你',
      initial: (authUser?.name ?? 'Y').charAt(0).toUpperCase(),
      avatarBg: 'linear-gradient(135deg, #FF7A6B, #F4B740)',
      status: 'avail',
    } as Participant
  }, [meId, byId, authUser])

  const agents = useMemo(
    () => Object.values(byId).filter((p): p is Participant => p.kind === 'agent' && !p.departedAt),
    [byId],
  )
  const activeCompany = companies.find((c) => c.id === activeCompanyId)

  const openAgentInfo = useApp((s) => s.openAgentInfo)
  // Warm one-line "you steward N agents across M rooms" copy. Beats a
  // 4-card dashboard grid as a homepage statement — the numbers are
  // there but they read as personal context, not KPIs.
  const stewardLine = useMemo(() => {
    const parts: string[] = []
    if (agents.length) parts.push(`${agents.length} 名智能体`)
    if (convoList.length) parts.push(`${convoList.length} 个会话`)
    if (whisperList.length) parts.push(`${whisperList.length} 条私语`)
    if (parts.length === 0) return '安静的工作区——邀请一些智能体开始吧。'
    return `管理着${parts.join(' · ')}。`
  }, [agents.length, convoList.length, whisperList.length])

  return (
    <section className="flex flex-col h-full overflow-hidden bg-paper">
      <div
        className="text-center pt-6 pb-6 px-5 border-b border-ink-100"
        style={{
          paddingTop: 'max(env(safe-area-inset-top), 24px)',
          // Soft sky wash — the previous coral radial read as a bright
          // red bloom behind the avatar and overpowered the page. A
          // gentle sky tint reads as "a quiet morning" instead.
          background: 'linear-gradient(180deg, var(--sky-50) 0%, var(--paper) 100%)',
        }}>
        <div className="mx-auto mb-3 inline-block">
          <Avatar p={me} size={92} />
        </div>
        <h2 className="font-display font-medium text-[28px] tracking-tight text-ink-900 leading-[1.1]" style={{ letterSpacing: '-0.028em' }}>
          {me.name}
        </h2>
        <div className="font-display italic text-[13px] text-ink-500 mt-0.5 mb-2.5">
          {authUser?.email ?? '人类 · 团队所有者'}
        </div>
        <div className="font-display italic text-[12.5px] text-ink-700 max-w-[280px] mx-auto leading-snug">
          {stewardLine}
        </div>
        {activeCompany && (
          <div className="mt-3 inline-flex items-center gap-1.5 py-1 px-2.5 rounded-full bg-cloud border border-ink-100 text-[10.5px] text-ink-500 tracking-wider uppercase">
            <span className="w-1.5 h-1.5 rounded-full bg-avail" />
            {activeCompany.name}
          </div>
        )}
      </div>

      <div className="flex-1 overflow-y-auto pb-20">
        {companies.length > 1 && (
          <Section title="工作区">
            <div className="bg-cloud rounded-[12px] p-2" style={{ border: '1px solid var(--ink-100)' }}>
              <CompanySwitcher />
            </div>
          </Section>
        )}

        <Section title="你的团队">
          {agents.length === 0 ? (
            <div
              className="text-center bg-cloud rounded-[12px] py-5 px-4"
              style={{ border: '1px dashed var(--ink-100)' }}
            >
              <div className="font-display italic text-[13px] text-ink-500 leading-snug">
                安静的工作区——还没有智能体加入。
              </div>
            </div>
          ) : (
            <div className="grid grid-cols-2 gap-2">
              {agents.slice(0, 8).map((a) => {
                const auto = autonomy[a.id]
                const threshold = auto?.threshold ?? 0.6
                return (
                  <button
                    key={a.id}
                    type="button"
                    onClick={() => openAgentInfo(a.id)}
                    className="bg-cloud rounded-[14px] p-3 flex flex-col items-start gap-2 active:scale-[0.97] transition text-left"
                    style={{ border: '1px solid var(--ink-100)' }}
                  >
                    <div className="flex items-center gap-2.5 w-full min-w-0">
                      <Avatar p={a} size={36} />
                      <div className="min-w-0 flex-1">
                        <div className="text-[13px] font-semibold text-ink-900 leading-tight truncate">{a.name}</div>
                        <div className="font-display italic text-[10.5px] text-ink-500 leading-tight truncate">
                          {a.role ?? '智能体'}
                        </div>
                      </div>
                    </div>
                    <div className="w-full flex items-center gap-1.5 mt-0.5">
                      <div className="h-[3px] rounded-full bg-ink-100 overflow-hidden flex-1">
                        <div
                          className="h-full rounded-full"
                          style={{
                            width: `${threshold * 100}%`,
                            background: 'linear-gradient(90deg, var(--whisper), var(--avail))',
                          }}
                        />
                      </div>
                      <span className="font-mono text-[9.5px] font-semibold text-ink-500 tabular-nums">
                        {threshold.toFixed(2)}
                      </span>
                    </div>
                  </button>
                )
              })}
            </div>
          )}
        </Section>

        <Section title="推送通知">
          <PushStatusTile />
        </Section>

        <Section title="偏好设置">
          <div className="bg-cloud rounded-[12px] divide-y divide-ink-100"
            style={{ border: '1px solid var(--ink-100)' }}>
            {TOGGLE_PREFS.map((it) => {
              const stored = prefs[it.key]
              const on = typeof stored === 'boolean' ? stored : (it.default ?? false)
              return (
                <button
                  key={it.key}
                  type="button"
                  onClick={() => void setPref(it.key, !on)}
                  className="w-full text-left flex items-center gap-3 p-3.5 active:bg-paper transition"
                >
                  <div className="flex-1 min-w-0">
                    <div className="font-semibold text-[13px] text-ink-900 leading-tight">{it.lbl}</div>
                    <div className="font-display italic text-[11px] text-ink-500 mt-0.5">{it.sub}</div>
                  </div>
                  <span className={cn('w-9 h-5 rounded-full relative shrink-0 transition-colors', on ? 'bg-skype' : 'bg-ink-200')}>
                    <span className={cn('absolute w-4 h-4 bg-white rounded-full top-0.5 transition-all', on ? 'left-[18px]' : 'left-0.5')}
                      style={{ boxShadow: '0 1px 3px rgba(0,0,0,0.2)' }} />
                  </span>
                </button>
              )
            })}
          </div>
        </Section>

        <div className="px-4 pt-2 pb-4 space-y-2">
          <button
            type="button"
            onClick={() => {
              // Flip auth state FIRST so the UI rerenders into the auth
              // screen the same frame the user tapped. Network teardown
              // (server logout + APNs token unregister) runs in the
              // background after — if either one hangs we don't strand
              // the user on a sign-in screen they can't get past.
              useAuth.getState().clear()
              void teardownPushNotifications().catch(() => { /* ignore */ })
              void api.authLogout().catch((e) => console.warn('[signout] server call failed', e))
            }}
            className="w-full py-3 px-4 rounded-[12px] text-[13px] font-semibold text-coral-deep transition text-left active:opacity-70"
            style={{ border: '1px solid rgba(255, 122, 107, 0.3)' }}
          >
            退出登录
            <span className="block font-display italic text-[11px] text-ink-500 mt-0.5">在此设备上结束本次会话</span>
          </button>
          <DeleteAccountButton />
        </div>
      </div>
    </section>
  )
}

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="px-4 pt-5">
      <h4 className="text-[10.5px] font-extrabold text-skype tracking-[0.14em] uppercase mb-2.5">↳ {title}</h4>
      {children}
    </div>
  )
}

/** Inline diagnostic tile that mirrors the in-process push state to
 *  the UI so users can SEE why notifications aren't arriving and
 *  re-trigger registration without quitting the app. */
function PushStatusTile() {
  const [status, setStatus] = useState<PushStatus>(() => getPushStatus())
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    // Cheap poll — the push module mutates module-local state and
    // doesn't emit events; a 1s interval is enough for the tile to
    // reflect a re-register click within a frame the user notices.
    const t = setInterval(() => setStatus(getPushStatus()), 1000)
    return () => clearInterval(t)
  }, [])

  if (!status.supported) {
    return (
      <div className="bg-cloud rounded-[12px] p-3.5 text-[12px] text-ink-500 font-display italic"
        style={{ border: '1px solid var(--ink-100)' }}>
        推送通知由 iOS / Android 原生外壳负责——网页预览仅使用实时 socket 消息。
      </div>
    )
  }

  const perm = status.permission
  const permColor = perm === 'granted' ? 'var(--avail)'
    : perm === 'denied' ? 'var(--coral)'
    : perm === 'prompt' || perm === 'prompt-with-rationale' ? 'var(--gold)'
    : 'var(--ink-300)'
  const permLabel = perm === 'granted' ? '已允许'
    : perm === 'denied' ? '已阻止'
    : perm === 'prompt' || perm === 'prompt-with-rationale' ? '尚未询问'
    : '未知'
  const stepLabel: Record<typeof status.lastStep, string> = {
    idle:                 '初始化从未运行(检查上方的偏好开关)',
    'load-plugin':        '卡在加载 @capacitor/push-notifications 插件',
    'request-permission': '卡在向 iOS 请求权限(系统弹窗被拦截?)',
    register:             '卡在 APNs 令牌请求(描述文件 / 网络)',
    done:                 '初始化完成——等待 APNs 返回令牌',
  }

  const reregister = async (force: boolean) => {
    if (busy) return
    setBusy(true)
    try { await initPushNotifications({ force }) }
    finally {
      setBusy(false)
      setStatus(getPushStatus())
    }
  }

  return (
    <div className="bg-cloud rounded-[12px] divide-y divide-ink-100"
      style={{ border: '1px solid var(--ink-100)' }}>
      {/* In-app preference state. When this is off, init bails before
          even talking to iOS — surface that BEFORE the OS perm row so
          users don't chase a phantom "iOS blocked me" diagnosis. */}
      <div className="p-3.5 flex items-center gap-3">
        <span className="w-2 h-2 rounded-full shrink-0" style={{ background: status.prefEnabled ? 'var(--avail)' : 'var(--coral)' }} />
        <div className="flex-1 min-w-0">
          <div className="font-semibold text-[13px] text-ink-900 leading-tight">应用内开关</div>
          <div className="font-display italic text-[11px] text-ink-500 mt-0.5">
            {status.prefEnabled
              ? 'notify.push 已开启——下次启动应用时将运行初始化。'
              : 'notify.push 已关闭——在上方打开它(或点击下方"重置并重试(强制)")。'}
          </div>
        </div>
        <span className="text-[10.5px] font-bold tracking-wider uppercase px-2 py-1 rounded-full"
          style={{ background: 'var(--ink-100)', color: 'var(--ink-700)' }}>
          {status.prefEnabled ? '开' : '关'}
        </span>
      </div>
      <div className="p-3.5 flex items-center gap-3">
        <span className="w-2 h-2 rounded-full shrink-0" style={{ background: permColor }} />
        <div className="flex-1 min-w-0">
          <div className="font-semibold text-[13px] text-ink-900 leading-tight">iOS 权限</div>
          <div className="font-display italic text-[11px] text-ink-500 mt-0.5">
            {perm === 'denied'
              ? '打开 iOS 设置 → 全能个人企业 → 通知,重新开启。'
              : perm === 'granted'
                ? '应用在后台时,iOS 将会送达提醒。'
                : perm === 'unknown'
                  ? 'iOS 尚未被询问——见下方"最后一步"一行。'
                  : 'iOS 将在下次运行初始化时弹出系统弹窗。'}
          </div>
        </div>
        <span className="text-[10.5px] font-bold tracking-wider uppercase px-2 py-1 rounded-full"
          style={{ background: 'var(--ink-100)', color: 'var(--ink-700)' }}>
          {permLabel}
        </span>
      </div>
      <div className="p-3.5 flex items-center gap-3">
        <span className="w-2 h-2 rounded-full shrink-0" style={{ background: status.tokenSuffix ? 'var(--avail)' : 'var(--ink-300)' }} />
        <div className="flex-1 min-w-0">
          <div className="font-semibold text-[13px] text-ink-900 leading-tight">设备令牌</div>
          <div className="font-display italic text-[11px] text-ink-500 mt-0.5">
            {status.tokenSuffix
              ? `已注册到服务器(…${status.tokenSuffix})。`
              : '还没有 APNs 令牌——见下方"最后一步"一行。'}
          </div>
        </div>
      </div>
      {/* The smoking gun for "why is push silently dead?". Shows the
          deepest step the most recent init() reached. */}
      <div className="p-3.5">
        <div className="text-[10.5px] font-bold uppercase tracking-wider text-ink-500 mb-1">最后一步</div>
        <div className="font-display italic text-[12px] text-ink-700 leading-snug">
          {stepLabel[status.lastStep]}
        </div>
      </div>
      {status.lastError && (
        <div className="p-3.5 text-[11.5px] font-display italic text-coral-deep leading-snug">
          最近错误:{status.lastError}
        </div>
      )}
      <button
        type="button"
        onClick={() => void reregister(false)}
        disabled={busy}
        className="w-full text-left p-3.5 active:bg-paper transition text-[12.5px] font-semibold text-skype-deep disabled:opacity-50"
      >
        {busy ? '处理中…' : '重新注册此设备'}
        <span className="block font-display italic text-[11px] text-ink-500 mt-0.5 font-normal not-italic">
          再次运行初始化——遵循应用内开关。
        </span>
      </button>
      <button
        type="button"
        onClick={() => void reregister(true)}
        disabled={busy}
        className="w-full text-left p-3.5 active:bg-paper transition text-[12.5px] font-semibold text-coral-deep disabled:opacity-50"
      >
        重置并重试(强制)
        <span className="block font-display italic text-[11px] text-ink-500 mt-0.5 font-normal not-italic">
          忽略应用内开关——开关卡在关闭时使用。
        </span>
      </button>
    </div>
  )
}

/** "Delete account" button + two-step confirmation. Required by
 *  Apple App Store Guideline 5.1.1(v). The confirmation is in-line
 *  (no native confirm() dialog which iOS WKWebView styles poorly)
 *  so the destructive-action UX matches the rest of the app. */
function DeleteAccountButton() {
  const [stage, setStage] = useState<'idle' | 'confirm' | 'busy'>('idle')
  const [err, setErr] = useState<string | null>(null)

  if (stage === 'idle') {
    return (
      <button
        type="button"
        onClick={() => setStage('confirm')}
        className="w-full py-3 px-4 rounded-[12px] text-[13px] font-semibold text-coral-deep transition text-left active:opacity-70"
        style={{ border: '1px solid rgba(255, 122, 107, 0.3)' }}
      >
        删除账号
        <span className="block font-display italic text-[11px] text-ink-500 mt-0.5">永久删除你的账号</span>
      </button>
    )
  }

  return (
    <div
      className="rounded-[12px] p-3.5"
      style={{ border: '1px solid var(--coral)', background: 'rgba(255, 122, 107, 0.06)' }}
    >
      <div className="font-display text-[13px] text-ink-900 font-semibold mb-1">
        永久删除此账号?
      </div>
      <div className="font-display italic text-[12px] text-ink-700 leading-snug mb-3">
        你的登录凭证、OAuth 关联和个人资料将被清除。你在共享会话中发布的消息会保留(名字显示为"已删除用户"),以便其他成员保留各自的历史。此操作无法撤销。
      </div>
      {err && (
        <div className="text-[11.5px] text-coral-deep font-display italic mb-2 leading-snug">
          {err}
        </div>
      )}
      <div className="flex gap-2">
        <button
          type="button"
          disabled={stage === 'busy'}
          onClick={() => { setStage('idle'); setErr(null) }}
          className="flex-1 h-9 rounded-[9px] text-[12.5px] font-semibold text-ink-700 bg-paper transition active:opacity-70 disabled:opacity-50"
          style={{ border: '1px solid var(--ink-100)' }}
        >取消</button>
        <button
          type="button"
          disabled={stage === 'busy'}
          onClick={async () => {
            setStage('busy')
            setErr(null)
            try {
              await api.deleteAccount()
              // Same race-safe pattern as Sign out: flip auth state
              // synchronously so AuthGate routes to the auth screen
              // this frame. The server already invalidated sessions
              // so any background calls will 401 cleanly.
              useAuth.getState().clear()
              try { await teardownPushNotifications() } catch { /* ignore */ }
            } catch (e) {
              setErr(e instanceof Error ? e.message : String(e))
              setStage('confirm')
            }
          }}
          className="flex-1 h-9 rounded-[9px] text-[12.5px] font-semibold text-white transition active:opacity-70 disabled:opacity-50"
          style={{ background: 'var(--coral)' }}
        >{stage === 'busy' ? '删除中…' : '删除'}</button>
      </div>
    </div>
  )
}
