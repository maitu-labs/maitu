import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { Bot, CheckCircle2, Loader2, MessageSquarePlus, NotebookPen, Send, SlidersHorizontal, Square, Trash2, User, Wrench, XCircle } from 'lucide-react'
import { api, type AISessionInfo } from '../api'
import { aiSessionWhen, toolLabel, type ChatTool } from '../aiChat'
import { useConfirm, useToast } from './Feedback'
import { AI_MODEL_SETTINGS_HREF } from '../settingsTab'
import { pageHref } from '../navigationModel'
import { screenerLinks } from '../screener/nlModel'
import { SafeMarkdown } from './SafeMarkdown'
import type { ChatMessage } from './useAIChat'

// P10-C1：副驾对话的共享展示组件（消息流、工具调用徽章、输入框、未配置提示）。
// AI 文本统一经 SafeMarkdown 渲染；用户输入以纯文本显示。

export const AI_SETTINGS_HREF = AI_MODEL_SETTINGS_HREF

/** 存入研究笔记（复用 POST /api/notes），标题与正文按接口上限截断。 */
export async function saveAINote(title: string, content: string, target: string) {
  const cleanTitle = title.replace(/\s+/g, ' ').trim().slice(0, 110) || 'AI 投研记录'
  const body = content.length > 19_900 ? content.slice(0, 19_900) + '\n…（已截断）' : content
  return api.saveNote({ target, title: cleanTitle, content: body, tags: 'ai' })
}

export function AINotConfiguredHint({ message, compact = false }: { message?: string; compact?: boolean }) {
  return (
    <div className={`rounded-lg border border-[var(--line-strong)] bg-[var(--panel-2)] text-[13px] text-[var(--ink-2)] ${compact ? 'p-2.5' : 'p-4'}`} role="status">
      <div className="font-medium text-[var(--ink)]">尚未配置 AI 模型</div>
      <p className="mt-1">{message || '请先在「系统设置 → AI 投研配置」中填写模型地址和模型名。'}</p>
      <a href={AI_SETTINGS_HREF} className="btn btn-primary mt-2 inline-flex h-7 px-3 text-xs no-underline">前往 AI 投研配置</a>
    </div>
  )
}

/**
 * v5 W9（方案 6.7）：没配模型时的精简引导——一行“配置后可以问这些问题”加 3 个不可点的示例，不再展示能力卡。
 * 不用卡片和面板（.panel / article），只是一行字加一个短列表。
 */
export function AISetupGuide({ examples, pending }: { examples: readonly string[]; pending?: string }) {
  return (
    <div className="grid gap-1.5 text-[13px]" role="status" data-ai-setup="">
      <p className="m-0 flex flex-wrap items-center gap-x-2 text-[var(--ink-2)]">
        <span>配置 AI 模型后可以问这些问题</span>
        <a href={AI_SETTINGS_HREF} className="font-medium text-[var(--accent)] hover:underline">去配置 →</a>
      </p>
      {pending && <p className="m-0 text-xs text-[var(--ink-3)]">配置好以后可以再问：“{pending}”</p>}
      <ul className="m-0 grid list-none gap-1 p-0 text-[var(--ink-3)]">
        {examples.slice(0, 3).map((q) => <li key={q} className="truncate before:mr-1.5 before:content-['·']" title={q}>{q}</li>)}
      </ul>
    </div>
  )
}

/** 历史会话：读 /api/ai/sessions，删除走 DELETE（只删对话记录，不涉及交易）。 */
export function useAISessions(enabled = true) {
  const [sessions, setSessions] = useState<AISessionInfo[] | null>(null)
  const [error, setError] = useState('')
  const refresh = useCallback(() => {
    api.aiSessions().then((r) => { setSessions(r.items ?? []); setError('') }, (err: Error) => setError(err.message))
  }, [])
  useEffect(() => { if (enabled) refresh() }, [enabled, refresh])
  return { sessions, error, refresh }
}

/**
 * 历史会话列表（抽屉的“历史会话”视图、全屏左栏、原 AI 工作台共用）：新建对话、点一条打开、删除（先确认）。
 * 标题是用户自己的提问，按纯文本显示。
 */
export function AISessionList({ sessions, error, activeId, onOpen, onNew, onDeleted, className = '' }: {
  sessions: AISessionInfo[] | null
  error: string
  activeId: number | null
  onOpen: (id: number) => void
  onNew: () => void
  onDeleted: (id: number) => void
  className?: string
}) {
  const confirm = useConfirm()
  const toast = useToast()
  const remove = async (item: AISessionInfo) => {
    const ok = await confirm({ title: '删除会话', message: `确认删除「${item.title}」及其全部消息？删除后不可恢复。`, confirmText: '删除', danger: true })
    if (!ok) return
    try {
      await api.deleteAISession(item.id)
      onDeleted(item.id)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  return (
    <nav className={`flex min-h-0 flex-col ${className}`} aria-label="历史会话">
      <div className="mb-1.5 flex items-center justify-between gap-2">
        <span className="text-[11px] font-semibold tracking-wider text-[var(--ink-3)]">历史会话</span>
        <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" onClick={onNew}>
          <MessageSquarePlus className="h-3.5 w-3.5" aria-hidden />新建对话
        </button>
      </div>
      {error && <div className="text-xs text-[var(--bad)]" role="alert">{error}</div>}
      {!sessions && !error && <div className="text-xs text-[var(--ink-3)]">正在读取…</div>}
      {sessions?.length === 0 && <div className="py-2 text-xs text-[var(--ink-3)]" data-empty="">还没有会话，提一个问题就会出现在这里</div>}
      <ul className="-mx-1 m-0 min-h-0 flex-1 list-none overflow-y-auto p-0">
        {sessions?.map((item) => (
          <li key={item.id} className={`group flex items-center gap-1 rounded-lg px-1 ${item.id === activeId ? 'bg-[var(--accent-soft)]' : 'hover:bg-[var(--panel-2)]'}`}>
            <button type="button" className="min-w-0 flex-1 py-1.5 pl-1.5 text-left" title={item.title} aria-current={item.id === activeId ? 'true' : undefined} onClick={() => onOpen(item.id)}>
              <span className="block truncate text-[13px] text-[var(--ink)]">{item.title}</span>
              <span className="mono block text-[11px] text-[var(--ink-3)]">{aiSessionWhen(item.updatedAt)}</span>
            </button>
            <button type="button" className="rounded p-1 text-[var(--ink-3)] opacity-60 hover:text-[var(--bad)] group-hover:opacity-100 focus:opacity-100" aria-label={`删除会话 ${item.title}`} onClick={() => void remove(item)}>
              <Trash2 className="h-3.5 w-3.5" aria-hidden />
            </button>
          </li>
        ))}
      </ul>
    </nav>
  )
}

function ToolBadges({ tools }: { tools: ChatTool[] }) {
  if (!tools.length) return null
  const running = tools.some((t) => t.running)
  return (
    <details className="mb-2 rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-2.5 py-1.5 text-sm">
      <summary className="flex cursor-pointer list-none flex-wrap items-center gap-1.5 text-[var(--ink-2)]">
        <Wrench className="h-3.5 w-3.5 text-[var(--ink-3)]" />
        <span>{running ? '正在查询本地数据…' : `查询了 ${tools.length} 次本地数据`}</span>
        {tools.map((t) => (
          <span key={t.callId} className={`chip inline-flex items-center gap-1 text-[11px] ${t.ok === false && !t.running ? 'text-[var(--bad)]' : ''}`}>
            {t.running ? <Loader2 className="h-3 w-3 animate-spin" /> : t.ok ? <CheckCircle2 className="h-3 w-3 text-[var(--ok)]" /> : <XCircle className="h-3 w-3" />}
            {toolLabel(t.tool)}
          </span>
        ))}
      </summary>
      <ul className="mt-1.5 space-y-1">
        {tools.map((t) => (
          <li key={t.callId} className="text-[var(--ink-3)]">
            <span className="text-[var(--ink-2)]">{toolLabel(t.tool)}</span>
            <span className="mono ml-1">{t.tool}</span>
            {!t.running && <span className="ml-1">· {t.durationMs ?? 0} ms</span>}
            {t.error && <span className="ml-1 text-[var(--bad)]">· {t.error}</span>}
            {t.args && t.args !== '{}' && <div className="mono mt-0.5 break-all text-[11px]">{t.args}</div>}
          </li>
        ))}
      </ul>
    </details>
  )
}

function ErrorLine({ message }: { message: ChatMessage }) {
  if (message.stopped) return <div className="mt-1 text-xs text-[var(--ink-3)]">已停止生成（本轮未保存）</div>
  if (!message.error) return null
  const configLink = message.errorCode === 'ai_not_configured' || message.errorCode === 'daily_limit'
  return (
    <div className="mt-1 text-xs text-[var(--bad)]" role="alert">
      {message.error}
      {configLink && <a href={AI_SETTINGS_HREF} className="ml-1.5 text-[var(--accent)] underline">打开 AI 投研配置</a>}
    </div>
  )
}

export function AIMessages({ messages, onSaveNote }: { messages: ChatMessage[]; onSaveNote?: (message: ChatMessage, index: number) => void }) {
  const endRef = useRef<HTMLDivElement>(null)
  const last = messages[messages.length - 1]
  const lastLength = last ? last.content.length + last.tools.length : 0
  useEffect(() => {
    endRef.current?.scrollIntoView({ block: 'nearest' })
  }, [messages.length, lastLength])
  return (
    <div className="flex flex-col gap-3">
      {messages.map((m, i) =>
        m.role === 'user' ? (
          <div key={m.key} className="flex justify-end gap-2">
            <div className="max-w-[85%] rounded-xl rounded-tr-sm bg-[var(--accent-soft)] px-3 py-2 text-[13px] whitespace-pre-wrap break-words text-[var(--ink)]">{m.content}</div>
            <User className="mt-1 h-4 w-4 shrink-0 text-[var(--ink-3)]" aria-hidden />
          </div>
        ) : (
          <div key={m.key} className="flex gap-2">
            <Bot className="mt-1 h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden />
            <div className="min-w-0 flex-1 rounded-xl rounded-tl-sm border border-[var(--line)] bg-[var(--panel)] px-3 py-2">
              <ToolBadges tools={m.tools} />
              {m.content ? <SafeMarkdown text={m.content} /> : m.streaming ? <div className="flex items-center gap-1.5 text-xs text-[var(--ink-3)]"><Loader2 className="h-3.5 w-3.5 animate-spin" />思考中…</div> : null}
              {m.streaming && m.content && <span className="ml-0.5 inline-block h-3.5 w-1.5 animate-pulse bg-[var(--accent)] align-middle" aria-hidden />}
              {!m.streaming && screenerLinks(m.tools).map((link) => (
                <a key={link.query} href={pageHref('screener', link.query)} className="btn btn-ghost mt-1.5 h-auto min-h-7 max-w-full justify-start gap-1.5 px-2 py-1 text-xs no-underline" data-screener-link="">
                  <SlidersHorizontal className="h-3.5 w-3.5 shrink-0" aria-hidden /><span className="min-w-0 text-left break-words whitespace-normal">在选股页打开：{link.label || '全部股票'}</span>
                </a>
              ))}
              <ErrorLine message={m} />
              {onSaveNote && !m.streaming && m.content && !m.error && !m.stopped && (
                <div className="mt-1.5 flex justify-end">
                  <button type="button" className="btn btn-ghost h-6 gap-1 px-2 text-[11px]" onClick={() => onSaveNote(m, i)}>
                    <NotebookPen className="h-3 w-3" />存入研究笔记
                  </button>
                </div>
              )}
            </div>
          </div>
        ),
      )}
      <div ref={endRef} />
    </div>
  )
}

export function AIComposer({ busy, onSend, onStop, placeholder = '向 AI 副驾提问（Enter 发送，Shift+Enter 换行）', autoFocus = false, disabled = false }: {
  busy: boolean
  onSend: (text: string) => void
  onStop: () => void
  placeholder?: string
  autoFocus?: boolean
  disabled?: boolean
}) {
  const [text, setText] = useState('')
  const submit = () => {
    const value = text.trim()
    if (!value || busy || disabled) return
    onSend(value)
    setText('')
  }
  const onKey = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
      event.preventDefault()
      submit()
    }
  }
  return (
    <div className="flex items-end gap-2">
      <textarea
        className="input min-h-[42px] flex-1 resize-y py-2 text-[13px]"
        rows={2}
        maxLength={4000}
        value={text}
        autoFocus={autoFocus}
        disabled={disabled}
        placeholder={placeholder}
        aria-label="AI 提问"
        onChange={(event) => setText(event.target.value)}
        onKeyDown={onKey}
      />
      {busy ? (
        <button type="button" className="btn h-[42px] gap-1 px-3 text-xs" onClick={onStop} aria-label="停止生成">
          <Square className="h-3.5 w-3.5" />停止
        </button>
      ) : (
        <button type="button" className="btn btn-primary h-[42px] gap-1 px-3 text-xs" onClick={submit} disabled={!text.trim() || disabled} aria-label="发送提问">
          <Send className="h-3.5 w-3.5" />发送
        </button>
      )}
    </div>
  )
}
