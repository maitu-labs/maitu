// P10-C1：AI 副驾流式请求。不走 request()（其 180 秒超时与 res.json() 不适合长流）；
// 只在发送提问时建立流，结束或 AbortController 中止即释放连接。
import { ApiError, notifyUnauthorized } from './api/endpoints'
import { rawRequest } from './api/rawRequest'
import { createSSEParser } from './aiChat'

export class AIRequestError extends ApiError {
  reason: string
  settingsHref: string
  constructor(status: number, message: string, reason = '', settingsHref = '') {
    super(status, message)
    this.reason = reason
    this.settingsHref = settingsHref
  }
}

export type AIStreamHandler = (name: string, data: Record<string, unknown>) => void

/** POST 并按 SSE 读取事件；非流式响应（未配置、参数错误、限流等）抛出 AIRequestError。 */
export async function streamAI(path: string, body: unknown, signal: AbortSignal, onEvent: AIStreamHandler): Promise<void> {
  const res = await rawRequest(path, { method: 'POST', json: body, accept: 'text/event-stream', signal })
  const type = res.headers.get('Content-Type') ?? ''
  if (!res.ok || !type.includes('text/event-stream') || !res.body) {
    const data = (await res.json().catch(() => null)) as { error?: string; reason?: string; settingsHref?: string } | null
    if (res.status === 401) notifyUnauthorized()
    throw new AIRequestError(res.status, data?.error ?? `HTTP ${res.status}`, data?.reason ?? '', data?.settingsHref ?? '')
  }
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  const parser = createSSEParser(onEvent)
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      parser.push(decoder.decode(value, { stream: true }))
    }
    parser.push(decoder.decode())
    parser.end()
  } finally {
    reader.releaseLock()
  }
}
