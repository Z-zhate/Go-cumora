import { useEffect, useRef, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import type { Agent, Attachment, Conversation, PublicSettings, SkillEntry, State, Task } from '../shared/types'
import { api, setToken, subscribe } from './api'

type View = 'chat' | 'tasks' | 'team'
const examples = [
  { icon: '⌘', title: '解决技术问题', text: '我想做一个每天备份工作文件的 Python 脚本，请技术助手设计实现，资料助手分析注意事项，检查员检查安全性。' },
  { icon: '↗', title: '安排周末生活', text: '帮我安排一个低预算、不赶时间的周末。先列出需要我确认的信息，再给出室内和户外两套方案。' },
  { icon: '◈', title: '比较购买选择', text: '我想选一台适合编程和日常使用的笔记本，预算 6000 元。帮我整理选择标准、取舍和购买前需要核实的内容。' },
  { icon: '▤', title: '学懂一个技术', text: '帮我制定两周的 Go 入门学习计划，每天 45 分钟，包含每天的小练习和检查标准。' },
]
const statusName: Record<Task['status'], string> = { queued: '等待中', running: '进行中', completed: '已完成', failed: '失败', cancelled: '已停止' }
const active = (task: Task) => ['queued', 'running'].includes(task.status)
const when = (value: string) => new Date(value).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
function Markdown({ text }: { text: string }) { return <div className="markdown"><ReactMarkdown remarkPlugins={[remarkGfm]}>{text}</ReactMarkdown></div> }
function Avatar({ agent, small = false }: { agent: Agent; small?: boolean }) { return <span className={`avatar ${small ? 'small' : ''}`} style={{ background: `${agent.color}20`, color: agent.color }}>{agent.name[0]}</span> }

function TaskCard({ task, agents, action }: { task: Task; agents: Agent[]; action: (path: string) => void }) {
  return <div className={`task-card ${task.status}`}>
    <div className="task-head"><span className={`status-dot ${task.status}`} /><strong>{task.phase}</strong>{task.demo && <span className="pill demo">演示</span>}<span className="task-state">{statusName[task.status]}</span></div>
    {task.jobs.length > 0 && <div className="job-chips">{task.jobs.map(job => { const agent = agents.find(item => item.id === job.agentId)!; return <span className={`job-chip ${job.status}`} key={job.id}><Avatar agent={agent} small />{agent.name}<span>{job.status === 'completed' ? '✓' : job.status === 'running' ? '···' : job.status === 'failed' ? '!' : '等待'}</span></span> })}</div>}
    {task.error && <p className="error-text">{task.error}</p>}
    {task.jobs.length > 0 && <details className="work-details"><summary>查看团队分工与过程</summary>{task.jobs.map(job => <div className="job-detail" key={job.id}><strong>{agents.find(agent => agent.id === job.agentId)?.name}</strong><p>{job.instruction}</p>{job.dependsOn.length > 0 && <small>等待前序工作完成后执行</small>}{job.output && <details><summary>查看成员交付</summary><Markdown text={job.output} /></details>}</div>)}{task.review && <details><summary>检查员的反馈</summary><Markdown text={task.review} /></details>}</details>}
    <div className="task-foot"><small>{task.calls > 0 ? `${task.calls} 次模型调用 · ${task.tokens.toLocaleString()} tokens` : task.demo ? '演示流程 · 未调用模型' : '团队将按需安排成员'}</small>{active(task) && <button className="text-button" onClick={() => action(`/tasks/${task.id}/cancel`)}>停止任务</button>}{['failed', 'cancelled'].includes(task.status) && <button className="text-button" onClick={() => action(`/tasks/${task.id}/retry`)}>重试</button>}</div>
  </div>
}

export function PersonalApp() {
  const [state, setState] = useState<State | null>(null)
  const [view, setView] = useState<View>('chat')
  const [selected, setSelected] = useState<string | null>(() => localStorage.getItem('personal.conversation'))
  const [settings, setSettings] = useState<PublicSettings | null>(null)
  const [availableSkills, setAvailableSkills] = useState<SkillEntry[]>([])
  const [connected, setConnected] = useState(false)
  const [loading, setLoading] = useState(true)
  const [login, setLogin] = useState(false)
  const [access, setAccess] = useState('')
  const [epoch, setEpoch] = useState(0)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [menu, setMenu] = useState(false)
  const [input, setInput] = useState('')
  const [mode, setMode] = useState<'team' | 'chat'>('team')
  const [demo, setDemo] = useState(false)
  const [sending, setSending] = useState(false)
  const [files, setFiles] = useState<Attachment[]>([])
  const [taskFilter, setTaskFilter] = useState<'all' | 'running' | 'completed'>('all')
  const [draftModel, setDraftModel] = useState({ baseUrl: '', model: '', apiKey: '', apiStyle: 'chat' as 'chat' | 'responses' })
  const [draftProfile, setDraftProfile] = useState({ about: '', preferences: '' })
  const [draftAgents, setDraftAgents] = useState<Agent[]>([])
  const [saving, setSaving] = useState(false)
  const [checking, setChecking] = useState(false)
  const end = useRef<HTMLDivElement>(null)
  const textarea = useRef<HTMLTextAreaElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const conversation = state?.conversations.find(item => item.id === selected)
  const conversationTasks = state?.tasks.filter(task => task.conversationId === selected) || []
  const busyCount = state?.tasks.filter(active).length || 0

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true); setError('')
    void (async () => {
      try {
        const status = await api<{ authRequired: boolean }>('/status')
        const [initial, config, catalog] = await Promise.all([api<State>('/state'), api<PublicSettings>('/settings'), api<{ skills: SkillEntry[] }>('/skills').catch(() => ({ skills: [] }))])
        if (controller.signal.aborted) return
        setLogin(false); setState(initial); setSettings(config)
        setAvailableSkills(catalog.skills)
        setDraftModel({ baseUrl: config.baseUrl, model: config.model, apiKey: '', apiStyle: config.apiStyle })
        setDraftProfile(initial.profile); setDraftAgents(initial.agents)
        void subscribe(controller.signal, setState, setConnected)
        if (status.authRequired) setAccess('')
      } catch (cause) {
        if (controller.signal.aborted) return
        const message = cause instanceof Error ? cause.message : '连接服务失败'
        setError(message); if (message.includes('访问码')) setLogin(true)
      } finally { if (!controller.signal.aborted) setLoading(false) }
    })()
    return () => controller.abort()
  }, [epoch])
  useEffect(() => {
    if (!state) return
    if (!state.conversations.some(item => item.id === selected)) setSelected(state.conversations[0]?.id || null)
  }, [state?.conversations, selected])
  useEffect(() => { if (selected) localStorage.setItem('personal.conversation', selected) }, [selected])
  useEffect(() => { end.current?.scrollIntoView({ behavior: 'smooth', block: 'end' }) }, [conversation?.messages.length, selected])
  useEffect(() => { if (!notice) return; const timer = setTimeout(() => setNotice(''), 4500); return () => clearTimeout(timer) }, [notice])
  const navigate = (target: View) => { setView(target); setMenu(false); setError('') }
  const action = async (path: string) => { try { await api(path, 'POST') } catch (cause) { setError((cause as Error).message) } }
  const newConversation = async () => {
    try { const value = await api<Conversation>('/conversations', 'POST', {}); setSelected(value.id); navigate('chat'); setInput(''); setFiles([]); textarea.current?.focus() }
    catch (cause) { setError((cause as Error).message) }
  }
  const submit = async () => {
    if (!input.trim() || sending) return
    if (!settings?.hasApiKey && !demo) { setError('请先配置模型服务，或开启演示体验。'); return }
    setSending(true); setError('')
    try {
      let conversationId = selected
      if (!conversationId) { const value = await api<Conversation>('/conversations', 'POST', {}); conversationId = value.id; setSelected(value.id) }
      await api('/tasks', 'POST', { conversationId, message: input, mode, attachments: files, demo })
      setInput(''); setFiles([])
    } catch (cause) { setError((cause as Error).message) }
    finally { setSending(false) }
  }
  const attach = async (list: FileList | null) => {
    if (!list) return
    try {
      if (files.length + list.length > 4) throw new Error('每次最多 4 份资料')
      const loaded: Attachment[] = []
      for (const file of Array.from(list)) {
        if (file.size > 200_000) throw new Error('单份文本资料最多 200 KB')
        if (!/\.(txt|md|csv|json|log|py|js|ts|tsx|go|java|html|css|yaml|yml|xml|sql|sh|rs|c|cpp|h)$/i.test(file.name)) throw new Error('请附加文本、代码、Markdown 或 CSV 文件')
        const content = await file.text()
        if (content.includes('\u0000')) throw new Error('资料包含二进制内容，请使用文本文件')
        loaded.push({ name: file.name, text: content })
      }
      setFiles(current => [...current, ...loaded])
    } catch (cause) { setError((cause as Error).message) }
    if (fileInput.current) fileInput.current.value = ''
  }
  const saveModel = async () => {
    setSaving(true); setError('')
    try { const config = await api<PublicSettings>('/settings', 'PUT', draftModel); setSettings(config); setDraftModel(current => ({ ...current, apiKey: '' })); setDemo(false); setNotice('模型配置已保存，可以开始真实协作。') }
    catch (cause) { setError((cause as Error).message) } finally { setSaving(false) }
  }
  const saveTeam = async () => {
    setSaving(true); setError('')
    try { await api('/agents', 'PUT', { agents: draftAgents }); await api('/profile', 'PUT', draftProfile); setNotice('团队与个人偏好已保存，后续任务会采用新设置。') }
    catch (cause) { setError((cause as Error).message) } finally { setSaving(false) }
  }
  const checkModel = async () => {
    setChecking(true); setError('')
    try { await api('/settings/check', 'POST', {}); setNotice('模型连接成功。') } catch (cause) { setError((cause as Error).message) } finally { setChecking(false) }
  }
  const chooseSkill = (skillId: string) => {
    if (!skillId) return
    const ids = [...input.matchAll(/@skill:([A-Za-z0-9][A-Za-z0-9._-]*)/g)].map(match => match[1].toLowerCase())
    if (ids.includes(skillId.toLowerCase())) return
    if (new Set(ids).size >= 3) { setError('每次最多指定 3 个技能，请选择最相关的技能。'); return }
    setInput(current => `@skill:${skillId} ${current}`)
    textarea.current?.focus()
  }
  const deleteConversation = async () => {
    if (!selected || !window.confirm('删除这段对话和其中的任务记录？')) return
    try { await api(`/conversations/${selected}`, 'DELETE'); setSelected(null); setNotice('对话已删除。') } catch (cause) { setError((cause as Error).message) }
  }

  if (login) return <div className="entry-screen"><div className="entry-card"><span className="brand-mark">✳</span><h1>连接你的 Agent 团队</h1><p>输入服务启动时显示的个人访问码，手机和 PC 使用同一个访问码。</p><form onSubmit={event => { event.preventDefault(); setToken(access); setEpoch(current => current + 1) }}><label>个人访问码<input autoFocus type="password" value={access} onChange={event => setAccess(event.target.value)} autoComplete="current-password" /></label><button className="primary" disabled={!access.trim()}>连接团队</button></form>{error && <p className="error-text">{error}</p>}</div></div>
  if (loading || !state) return <div className="entry-screen"><div className="entry-card"><span className="brand-mark">✳</span><h1>我的 Agent 团队</h1><p>{loading ? '正在连接个人助手…' : '暂时无法连接服务。请确认个人助手服务已经启动。'}</p>{error && <p className="error-text">{error}</p>}{!loading && <button className="primary" onClick={() => setEpoch(current => current + 1)}>重新连接</button>}</div></div>

  return <div className="app-shell">
    {menu && <button className="menu-backdrop" aria-label="关闭侧栏" onClick={() => setMenu(false)} />}
    <aside className={`sidebar ${menu ? 'open' : ''}`}>
      <button className="brand" onClick={() => navigate('chat')}><span className="brand-mark">✳</span><span>我的团队<small>PERSONAL AGENTS</small></span></button>
      <button className="new-chat" onClick={() => void newConversation()}><span>＋</span>新建对话<span className="shortcut">NEW</span></button>
      <nav className="main-nav"><button className={view === 'chat' ? 'selected' : ''} onClick={() => navigate('chat')}><span>◌</span>聊天</button><button className={view === 'tasks' ? 'selected' : ''} onClick={() => navigate('tasks')}><span>▤</span>任务{busyCount > 0 && <b>{busyCount}</b>}</button><button className={view === 'team' ? 'selected' : ''} onClick={() => navigate('team')}><span>◈</span>团队设置</button></nav>
      <div className="section-label">最近对话</div><div className="conversation-list">{state.conversations.length === 0 && <p className="empty-small">你的第一件事，从这里开始。</p>}{state.conversations.map(item => <button key={item.id} className={item.id === selected && view === 'chat' ? 'selected' : ''} onClick={() => { setSelected(item.id); navigate('chat') }}><span>{item.title}</span><small>{when(item.updatedAt)}</small></button>)}</div>
      <div className="sidebar-footer"><span className={`connection-dot ${connected ? 'online' : ''}`} /><span>{connected ? '团队已连接' : '正在重新连接'}<small>技术工作 · 日常生活</small></span></div>
    </aside>
    <main className="main-panel">
      <header className="topbar"><button className="menu-button" aria-label="打开导航" onClick={() => setMenu(true)}>☰</button><div><h1>{view === 'chat' ? conversation?.title || '今天，想完成什么？' : view === 'tasks' ? '我的任务' : '团队与个人设置'}</h1><p>{view === 'chat' ? '一句话交代目标，团队一起帮你完成。' : view === 'tasks' ? '查看分工、进度和交付结果。' : '共用一个模型服务，让团队了解你的偏好。'}</p></div><div className="topbar-right"><span className="model-label">{settings?.hasApiKey ? settings.model : '待配置模型'}</span>{view === 'chat' && conversation && <button className="icon-button" title="删除当前对话" onClick={() => void deleteConversation()} aria-label="删除当前对话">⌫</button>}</div></header>
      {error && <div className="alert error" role="alert">{error}<button aria-label="关闭提示" onClick={() => setError('')}>×</button></div>}
      {notice && <div className="alert notice" role="status">{notice}<button aria-label="关闭提示" onClick={() => setNotice('')}>×</button></div>}
      {!connected && <div className="connection-banner">实时连接暂时断开，正在自动重连。已提交的任务继续由服务处理。</div>}

      {view === 'chat' && <>
        <div className="chat-scroll">
          {(!conversation || conversation.messages.length === 0) ? <div className="welcome"><div className="welcome-emblem">✳</div><span className="eyebrow">YOUR SMALL, CAPABLE TEAM</span><h2>把一件事，交给团队。</h2><p>排查一个问题、学会一项技术，<br />或者把生活安排得更从容。</p><div className="team-preview">{state.agents.filter(agent => agent.enabled).map(agent => <div key={agent.id}><Avatar agent={agent} /><span>{agent.name}</span></div>)}</div><div className="example-grid">{examples.map(example => <button key={example.title} onClick={() => { setInput(example.text); textarea.current?.focus() }}><span>{example.icon}</span><strong>{example.title}</strong><small>{example.text}</small><b>↗</b></button>)}</div></div> : <div className="transcript">{conversation.messages.map(message => {
            const task = conversationTasks.find(item => item.id === message.taskId)
            return <div key={message.id} className={`message ${message.role}`}><div className="message-label">{message.role === 'user' ? <span className="user-avatar">我</span> : <Avatar agent={state.agents.find(agent => agent.id === 'captain')!} />}<strong>{message.role === 'user' ? '你' : '团队交付'}</strong><small>{when(message.createdAt)}</small>{task?.demo && <span className="pill demo">演示</span>}</div><div className="message-body"><Markdown text={message.body} />{message.attachments?.length ? <div className="attachment-labels">{message.attachments.map(file => <span key={file.name}>▧ {file.name}</span>)}</div> : null}</div>{message.role === 'user' && task && <TaskCard task={task} agents={state.agents} action={path => void action(path)} />}</div>
          })}<div ref={end} /></div>}
        </div>
        <div className="composer-area">
          {!settings?.hasApiKey && <div className="setup-callout"><span>首次使用：配置模型后开始真实协作。</span><button onClick={() => navigate('team')}>配置模型 ↗</button><button onClick={() => { setDemo(true); setNotice('已开启演示：只展示分工流程，不处理实际任务。') }}>先体验演示</button></div>}
          {demo && <div className="demo-banner">演示体验：不会调用模型，输出仅为示例。<button onClick={() => setDemo(false)}>退出演示</button></div>}
          <div className="composer">
            {files.length > 0 && <div className="file-chips">{files.map((file, index) => <span key={`${file.name}-${index}`}>▧ {file.name}<button aria-label={`移除 ${file.name}`} onClick={() => setFiles(current => current.filter((_, i) => i !== index))}>×</button></span>)}</div>}
            <textarea ref={textarea} value={input} onChange={event => setInput(event.target.value)} onKeyDown={event => {
              if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing && !window.matchMedia('(pointer: coarse)').matches) { event.preventDefault(); void submit() }
            }} placeholder={mode === 'team' ? '告诉团队你想完成什么，也可以附上代码或资料…' : '和协调员聊聊，问一个技术或生活问题…'} rows={3} aria-label="任务或聊天内容" />
            <div className="composer-bottom">
              <div className="composer-tools">
                <div className="mode-switch"><button className={mode === 'team' ? 'active' : ''} onClick={() => setMode('team')}>✳ 团队协作</button><button className={mode === 'chat' ? 'active' : ''} onClick={() => setMode('chat')}>◌ 聊天</button></div>
                {availableSkills.length > 0 && <select className="skill-select" aria-label="选择技能" value="" onChange={event => chooseSkill(event.target.value)}>
                  <option value="">技能 ＋</option>
                  {[...new Set(availableSkills.map(skill => skill.category))].map(category => <optgroup key={category} label={category}>
                    {availableSkills.filter(skill => skill.category === category).map(skill => <option key={skill.id} value={skill.id}>{skill.id}</option>)}
                  </optgroup>)}
                </select>}
                <button className="attach-button" onClick={() => fileInput.current?.click()} title="附加文本或代码资料" aria-label="附加文本或代码资料">＋</button>
                <input ref={fileInput} type="file" multiple hidden onChange={event => void attach(event.target.files)} accept=".txt,.md,.csv,.json,.log,.py,.js,.ts,.tsx,.go,.java,.html,.css,.yaml,.yml,.xml,.sql,.sh,.rs,.c,.cpp,.h" />
              </div>
              <button className="send-button" onClick={() => void submit()} disabled={!input.trim() || sending} aria-label="发送任务">{sending ? '···' : '↑'}</button>
            </div>
          </div>
          <p className="composer-hint">{mode === 'team' ? '按需分工 → 独立检查 → 一份最终结果' : '简单问题，一次模型调用直接回答'}<span>Enter 发送 · Shift + Enter 换行</span></p>
        </div>
      </>}

      {view === 'tasks' && <div className="content-scroll"><div className="task-summary"><div><span>正在处理</span><strong>{busyCount}</strong></div><div><span>已经完成</span><strong>{state.tasks.filter(task => task.status === 'completed' && task.mode === 'team').length}</strong></div><div><span>团队成员</span><strong>{state.agents.filter(agent => agent.enabled).length}</strong></div></div><div className="filter-tabs">{([['all', '全部'], ['running', '进行中'], ['completed', '已完成']] as const).map(([key, label]) => <button className={taskFilter === key ? 'active' : ''} key={key} onClick={() => setTaskFilter(key)}>{label}</button>)}</div><div className="task-list">{state.tasks.filter(task => task.mode === 'team' && (taskFilter === 'all' || (taskFilter === 'running' ? active(task) : task.status === 'completed'))).slice().reverse().map(task => <article key={task.id}><div className="task-title"><h2>{task.title}</h2><button className="text-button" onClick={() => { setSelected(task.conversationId); navigate('chat') }}>打开对话 ↗</button></div><p className="task-request">{task.request}</p><TaskCard task={task} agents={state.agents} action={path => void action(path)} />{task.result && <details className="result-detail"><summary>查看最终结果</summary><Markdown text={task.result} /><button className="text-button" onClick={() => { const blob = new Blob([task.result!], { type: 'text/markdown;charset=utf-8' }); const url = URL.createObjectURL(blob); const link = document.createElement('a'); link.href = url; link.download = `团队交付-${task.id.slice(0, 8)}.md`; link.click(); URL.revokeObjectURL(url) }}>下载 Markdown</button></details>}</article>)}</div>{state.tasks.filter(task => task.mode === 'team').length === 0 && <div className="empty-page"><span>▤</span><h2>还没有团队任务</h2><p>在聊天里选择“团队协作”，交代你的第一个目标。</p><button className="primary" onClick={() => navigate('chat')}>开始一件事</button></div>}</div>}

      {view === 'team' && <div className="content-scroll settings-page"><section className="settings-section"><div className="section-heading"><span className="number">01</span><div><h2>一个模型，整个团队共用</h2><p>填写支持 OpenAI 兼容协议的模型服务。API Key 仅保存在服务端。</p></div><span className={`pill ${settings?.hasApiKey ? 'ready' : ''}`}>{settings?.hasApiKey ? '已配置' : '待配置'}</span></div><div className="form-grid"><label className="wide">服务地址<input value={draftModel.baseUrl} onChange={event => setDraftModel(current => ({ ...current, baseUrl: event.target.value }))} placeholder="https://api.openai.com/v1" /><small>填写 API 基地址，不包含 /chat/completions 或 /responses。</small></label><label>模型名称<input value={draftModel.model} onChange={event => setDraftModel(current => ({ ...current, model: event.target.value }))} placeholder="填写服务商提供的模型名" /></label><label>API 协议<select value={draftModel.apiStyle} onChange={event => setDraftModel(current => ({ ...current, apiStyle: event.target.value as 'chat' | 'responses' }))}><option value="chat">Chat Completions（兼容服务常用）</option><option value="responses">Responses（OpenAI 新接口）</option></select></label><label className="wide">API Key<input type="password" autoComplete="off" value={draftModel.apiKey} onChange={event => setDraftModel(current => ({ ...current, apiKey: event.target.value }))} placeholder={settings?.hasApiKey ? '已保存，留空保留原 Key' : '输入 API Key'} /></label></div><div className="form-actions"><button className="primary" disabled={saving} onClick={() => void saveModel()}>{saving ? '保存中…' : '保存模型配置'}</button><button className="secondary" disabled={checking || !settings?.hasApiKey} onClick={() => void checkModel()}>{checking ? '正在连接…' : '检查已保存的连接'}</button></div></section>
        <section className="settings-section"><div className="section-heading"><span className="number">02</span><div><h2>让团队了解你</h2><p>这些信息会作为每次任务的背景，你可以随时修改。</p></div></div><label>关于我<textarea rows={3} value={draftProfile.about} onChange={event => setDraftProfile(current => ({ ...current, about: event.target.value }))} placeholder="例如：常用 Windows，正在学习 Go，周末喜欢轻松的短途活动。只填写你愿意提供的信息。" /></label><label>回答偏好<textarea rows={3} value={draftProfile.preferences} onChange={event => setDraftProfile(current => ({ ...current, preferences: event.target.value }))} /></label></section>
        <section className="settings-section"><div className="section-heading"><span className="number">03</span><div><h2>你的小团队</h2><p>协调员负责安排与汇总，其他成员按任务需要加入。</p></div></div><div className="agent-settings">{draftAgents.map(agent => <div className="agent-setting" key={agent.id}><div className="agent-setting-head"><Avatar agent={agent} /><div><strong>{agent.name}</strong><p>{agent.role}</p></div><label className="enable-agent"><input type="checkbox" checked={agent.enabled} disabled={agent.id === 'captain'} onChange={event => setDraftAgents(current => current.map(item => item.id === agent.id ? { ...item, enabled: event.target.checked } : item))} />启用</label></div><details><summary>调整名字与职责</summary><label>名字<input value={agent.name} onChange={event => setDraftAgents(current => current.map(item => item.id === agent.id ? { ...item, name: event.target.value } : item))} /></label><label>职责说明<textarea rows={4} value={agent.prompt} onChange={event => setDraftAgents(current => current.map(item => item.id === agent.id ? { ...item, prompt: event.target.value } : item))} /></label></details></div>)}</div><div className="form-actions"><button className="primary" disabled={saving} onClick={() => void saveTeam()}>{saving ? '保存中…' : '保存团队与偏好'}</button></div></section>
        <section className="settings-note"><strong>这一版可以帮你做什么？</strong><p>分析代码与资料、写代码、解释技术、设计自动化方案、制定学习与生活计划、比较购买选择。当前交付以文字、代码和 Markdown 为主；网页实时查询、电脑执行、预订购买和系统提醒需要后续接入相应工具。</p><p>所有对话保存在运行服务的电脑上。手机访问同一服务，可查看同一份历史和任务。</p></section>
      </div>}
      <nav className="mobile-nav"><button className={view === 'chat' ? 'active' : ''} onClick={() => navigate('chat')}>◌<span>聊天</span></button><button className={view === 'tasks' ? 'active' : ''} onClick={() => navigate('tasks')}>▤<span>任务{busyCount ? ` · ${busyCount}` : ''}</span></button><button className={view === 'team' ? 'active' : ''} onClick={() => navigate('team')}>◈<span>团队</span></button></nav>
    </main>
  </div>
}
