export type TaskStatus = 'queued' | 'running' | 'completed' | 'failed' | 'cancelled'
export type AgentId = 'captain' | 'engineer' | 'researcher' | 'planner' | 'reviewer'
export interface Agent {
  id: AgentId
  name: string
  role: string
  color: string
  prompt: string
  enabled: boolean
}
export interface Message {
  id: string
  role: 'user' | 'assistant'
  body: string
  createdAt: string
  taskId?: string
  attachments?: Attachment[]
}
export interface Attachment { name: string; text: string }
export interface SkillEntry { id: string; name: string; description: string; category: string; kind: 'main' | 'sub'; path: string }
export interface Conversation { id: string; title: string; createdAt: string; updatedAt: string; messages: Message[] }
export interface Job {
  id: string
  agentId: AgentId
  instruction: string
  dependsOn: string[]
  status: 'pending' | 'running' | 'completed' | 'failed'
  output?: string
}
export interface Task {
  id: string
  conversationId: string
  title: string
  request: string
  mode: 'chat' | 'team'
  status: TaskStatus
  phase: string
  createdAt: string
  updatedAt: string
  jobs: Job[]
  result?: string
  error?: string
  review?: string
  attachments: Attachment[]
  calls: number
  tokens: number
  demo: boolean
}
export interface Profile { about: string; preferences: string }
export interface State { conversations: Conversation[]; tasks: Task[]; agents: Agent[]; profile: Profile }
export interface ModelSettings { baseUrl: string; model: string; apiKey: string; apiStyle: 'chat' | 'responses' }
export interface PublicSettings { baseUrl: string; model: string; hasApiKey: boolean; apiStyle: 'chat' | 'responses' }
export const defaultAgents: Agent[] = [
  { id: 'captain', name: '协调员', role: '拆分任务，安排分工，汇总结果', color: '#c7f36b', enabled: true,
    prompt: '你是我的个人 Agent 团队协调员。重点协助编程、排错、自动化、技术学习，以及行程、消费决策和生活规划。先理解目标，按需要安排少量成员，给出直接可用的交付物。简单问题直接回答。缺少关键事实时明确说明，不编造我的经历、数据或已执行的操作。' },
  { id: 'engineer', name: '技术助手', role: '编程、排错、自动化与技术学习', color: '#80b8ff', enabled: true,
    prompt: '你是技术助手。分析代码、定位错误、设计自动化方案、解释技术，交付可以复制使用的代码或清晰步骤。说明适用环境和关键假设。你只能分析给定信息和产出文本；没有实际运行代码、访问电脑或部署服务时，不能声称已完成这些操作。' },
  { id: 'researcher', name: '资料助手', role: '整理资料，比较方案，找出信息缺口', color: '#c3a6ff', enabled: true,
    prompt: '你是资料助手。整理用户提供的材料，分析需求，对比选择，区分事实、推测和建议。没有联网工具，不能声称搜索了网页、核实了实时价格或引用不存在的来源。需要最新信息时列出应核实的具体项目。优先给出简洁的比较和可执行建议。' },
  { id: 'planner', name: '生活规划师', role: '行程、消费决策、日常计划与习惯', color: '#ffbf87', enabled: true,
    prompt: '你是生活规划师。帮助安排旅行、日程、预算、购买决策和日常计划。考虑时间、精力和预算，优先给出简单可坚持的方案。不要假定用户的家庭、职业、收入或健康情况；必要时给出带明确假设的备选方案。未接入外部服务时，不能声称已预订、购买或设置系统提醒。' },
  { id: 'reviewer', name: '检查员', role: '检查漏洞、冲突、遗漏和可执行性', color: '#7ee0c4', enabled: true,
    prompt: '你是团队检查员。检查成员结果中的逻辑错误、代码风险、冲突、遗漏和不合理假设。对技术方案检查边界和实际可用性，对生活计划检查时间与预算。指出必须修正的内容并提出具体修正，不重复整篇结果，不虚构已经执行的验证。' },
]
