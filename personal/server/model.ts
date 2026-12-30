import type { ModelSettings } from '../shared/types.js'
export interface ModelResult { text: string; tokens: number }
export async function complete(config: ModelSettings, system: string, user: string, signal: AbortSignal): Promise<ModelResult> {
  if (!config.apiKey) throw new Error('请先在团队设置中填写模型 API Key，或选择演示体验。')
  const base = config.baseUrl.replace(/\/+$/, '')
  const responses = config.apiStyle === 'responses'
  const body = responses ? {
    model: config.model, instructions: system, input: user, max_output_tokens: 6000,
  } : {
    model: config.model, messages: [{ role: 'system', content: system }, { role: 'user', content: user }],
    max_completion_tokens: 6000,
  }
  const response = await fetch(`${base}/${responses ? 'responses' : 'chat/completions'}`, {
    method: 'POST', headers: { authorization: `Bearer ${config.apiKey}`, 'content-type': 'application/json' },
    body: JSON.stringify(body), signal: AbortSignal.any([signal, AbortSignal.timeout(180_000)]),
  })
  if (!response.ok) {
    let detail = ''
    try { const error = await response.json() as { error?: { message?: string } }; detail = error.error?.message || '' } catch { /* only display structured provider errors */ }
    if (detail) detail = detail.split(config.apiKey).join('[隐藏]')
    throw new Error(`模型请求失败（${response.status}）${detail ? `：${detail.slice(0, 400)}` : '，请检查服务地址、模型和 API Key。'}`)
  }
  const value = await response.json() as {
    choices?: { message?: { content?: string | { text?: string }[] } }[]
    output_text?: string
    output?: { type?: string; content?: { type?: string; text?: string }[] }[]
    usage?: { total_tokens?: number; input_tokens?: number; output_tokens?: number }
  }
  const content = value.choices?.[0]?.message?.content
  const text = responses
    ? value.output_text || value.output?.flatMap(item => item.content?.map(part => part.text || '') || []).join('\n') || ''
    : typeof content === 'string' ? content : content?.map(part => part.text || '').join('\n') || ''
  if (!text.trim()) throw new Error('模型没有返回文本，请检查模型及 API 协议设置。')
  return { text, tokens: value.usage?.total_tokens ?? ((value.usage?.input_tokens || 0) + (value.usage?.output_tokens || 0)) }
}
