import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../api'
import { normalizeToolCalls, stripThink, type AIPageContext, type ChatTool } from '../aiChat'
import { AIRequestError, streamAI } from '../aiChatClient'

// P10-C1：副驾对话状态（全屏工作台、顶栏抽屉与 P10-C2 场景弹窗共用）。

export type ChatMessage = {
  key: string
  id?: number
  role: 'user' | 'assistant'
  /** 显示给用户的正文（已去掉模型夹带的 <think> 思考块）。 */
  content: string
  /** 流式时收到的原始增量，思考块的标签可能跨增量，每次整体重新剥。 */
  raw?: string
  tools: ChatTool[]
  streaming?: boolean
  stopped?: boolean
  error?: string
  errorCode?: string
}

type Options = { onSaved?: (sessionId: number) => void }

let keySeq = 0

export function useAIChat(options: Options = {}) {
  const [sessionId, setSessionId] = useState<number | null>(null)
  const [messages, setMessages] = useState<ChatMessage[]>([])
  const [busy, setBusy] = useState(false)
  const [notConfigured, setNotConfigured] = useState('')
  const [loadError, setLoadError] = useState('')
  const controller = useRef<AbortController | null>(null)
  const sessionRef = useRef<number | null>(null)
  const loadRef = useRef<AbortController | null>(null)
  const optionsRef = useRef(options)
  useEffect(() => { optionsRef.current = options })
  useEffect(() => () => { controller.current?.abort(); loadRef.current?.abort() }, [])

  const patch = useCallback((key: string, fn: (m: ChatMessage) => ChatMessage) => {
    setMessages((list) => list.map((m) => (m.key === key ? fn(m) : m)))
  }, [])

  /** 发起一次流式请求（对话或场景工作流）；userText 为显示在消息流中的提问。 */
  const run = useCallback(async (path: string, body: Record<string, unknown>, userText: string) => {
    if (controller.current && !controller.current.signal.aborted) return
    const ctl = new AbortController()
    controller.current = ctl
    setBusy(true)
    setNotConfigured('')
    const seq = ++keySeq
    const key = `a${seq}`
    const update = (fn: (m: ChatMessage) => ChatMessage) => patch(key, fn)
    setMessages((list) => [...list, { key: `u${seq}`, role: 'user', content: userText, tools: [] }, { key, role: 'assistant', content: '', tools: [], streaming: true }])
    try {
      await streamAI(path, body, ctl.signal, (name, data) => {
        switch (name) {
          case 'delta':
            update((m) => {
              const raw = (m.raw ?? '') + String(data.text ?? '')
              return { ...m, raw, content: stripThink(raw, true) }
            })
            break
          case 'tool_start':
            update((m) => ({ ...m, tools: [...m.tools, { callId: String(data.callId ?? ''), step: Number(data.step) || 0, tool: String(data.tool ?? ''), args: String(data.args ?? ''), running: true }] }))
            break
          case 'tool_result':
            update((m) => ({ ...m, tools: m.tools.map((t) => (t.callId === String(data.callId ?? '') ? { ...t, running: false, ok: data.ok === true, error: String(data.error ?? ''), durationMs: Number(data.durationMs) || 0 } : t)) }))
            break
          case 'done': {
            const id = Number(data.sessionId)
            if (id > 0) {
              sessionRef.current = id
              setSessionId(id)
              optionsRef.current.onSaved?.(id)
            }
            update((m) => ({ ...m, id: Number(data.messageId) || undefined, content: typeof data.text === 'string' ? stripThink(data.text) : m.content, raw: undefined, streaming: false }))
            break
          }
          case 'error':
            update((m) => ({ ...m, streaming: false, error: String(data.error ?? 'AI 对话失败'), errorCode: String(data.code ?? '') }))
            break
        }
      })
    } catch (err) {
      if (ctl.signal.aborted) {
        update((m) => ({ ...m, streaming: false, stopped: true }))
      } else if (err instanceof AIRequestError && err.reason === 'ai_not_configured') {
        setNotConfigured(err.message)
        setMessages((list) => list.filter((m) => m.key !== `u${seq}` && m.key !== key))
      } else {
        update((m) => ({ ...m, streaming: false, error: err instanceof Error ? err.message : String(err) }))
      }
    } finally {
      update((m) => (m.streaming ? { ...m, streaming: false, error: m.error || '连接已中断，请重试' } : m))
      if (controller.current === ctl) {
        controller.current = null
        setBusy(false)
      }
    }
  }, [patch])

  const send = useCallback((text: string, context?: AIPageContext) => {
    const message = text.trim()
    if (!message) return Promise.resolve()
    return run('/api/ai/chat', { sessionId: sessionRef.current ?? undefined, message, context: context && Object.keys(context).length ? context : undefined }, message)
  }, [run])

  const stop = useCallback(() => controller.current?.abort(), [])

  const reset = useCallback(() => {
    controller.current?.abort()
    loadRef.current?.abort()
    sessionRef.current = null
    setSessionId(null)
    setMessages([])
    setLoadError('')
  }, [])

  const load = useCallback(async (id: number) => {
    controller.current?.abort()
    loadRef.current?.abort()
    const ctl = new AbortController()
    loadRef.current = ctl
    setLoadError('')
    try {
      const detail = await api.aiSession(id, ctl.signal)
      if (ctl.signal.aborted) return
      sessionRef.current = id
      setSessionId(id)
      setMessages(detail.messages.map((m) => ({ key: `m${m.id}`, id: m.id, role: m.role, content: m.role === 'assistant' ? stripThink(m.content) : m.content, tools: normalizeToolCalls(m.toolCalls) })))
    } catch (err) {
      if (!ctl.signal.aborted) setLoadError(err instanceof Error ? err.message : String(err))
    }
  }, [])

  return { sessionId, messages, busy, notConfigured, loadError, send, run, stop, reset, load }
}
