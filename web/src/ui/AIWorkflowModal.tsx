import { useCallback, useEffect, useRef, useState } from 'react'
import { ExternalLink, NotebookPen, ShieldAlert, Sparkles, Square } from 'lucide-react'
import { api, ApiError, type AIScreenResult } from '../api'
import { reasonKindLabel, screenLevel } from '../aiWorkflow'
import { openAIFullscreen } from '../aiChat'
import { safeHref } from './markdownModel'
import { AIMessages, AINotConfiguredHint, AI_SETTINGS_HREF, saveAINote } from './AIChatView'
import { SafeMarkdown } from './SafeMarkdown'
import { useAIChat } from './useAIChat'
import { useToast } from './Feedback'
import { Modal } from './Modal'

// P10-C2：场景工作流弹窗（按需懒加载）。
//   stream：个股体检 / 复盘医生 / 回测挑刺，流式展示并落会话，可存笔记或在“问 AI”全屏里接着这个会话追问（v5 W11）；
//   screen：调仓提案排雷，规则版无需 AI，可选附带模型点评。只读，不修改任何委托。

export type AIWorkflowRequest =
  | { mode: 'stream'; title: string; path: string; body: Record<string, unknown>; prompt: string; noteTarget: string }
  | { mode: 'screen'; title: string; codes: string[] }

export default function AIWorkflowModal({ request, onClose }: { request: AIWorkflowRequest; onClose: () => void }) {
  // WP-10：改用共享 ui/Modal（原生 <dialog>：Esc / 点遮罩关闭、焦点陷阱、关闭后焦点归还、toast 不被遮罩压住）。
  // 正文不整体滚动：各 Body 自带滚动区，底部操作区固定。
  return (
    <Modal
      size="3xl"
      scrollBody={false}
      icon={request.mode === 'screen' ? <ShieldAlert className="h-4 w-4" /> : <Sparkles className="h-4 w-4" />}
      title={request.title}
      closeLabel={`关闭「${request.title}」`}
      onClose={onClose}
    >
      {request.mode === 'stream' ? <StreamBody request={request} onClose={onClose} /> : <ScreenBody codes={request.codes} />}
    </Modal>
  )
}

function StreamBody({ request, onClose }: { request: Extract<AIWorkflowRequest, { mode: 'stream' }>; onClose: () => void }) {
  const toast = useToast()
  const chat = useAIChat()
  const { run } = chat
  const { path, body, prompt } = request
  useEffect(() => {
    void run(path, body, prompt) // request 来自按钮的状态，打开期间引用稳定，只发起一次
  }, [run, path, body, prompt])
  const answer = chat.messages.filter((m) => m.role === 'assistant').at(-1)
  const done = !!answer && !answer.streaming && !answer.error && !answer.stopped && !!answer.content
  const save = async () => {
    if (!answer) return
    try {
      await saveAINote(request.title, answer.content, request.noteTarget)
      toast.success('已存入研究笔记')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  return (
    <>
      <div className="min-h-[160px] flex-1 overflow-y-auto pr-1">
        {chat.notConfigured ? <AINotConfiguredHint message={chat.notConfigured} /> : <AIMessages messages={answer ? [answer] : []} />}
      </div>
      <div className="mt-3 flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-3">
        <span className="text-[11px] text-[var(--ink-3)]">基于本地只读数据生成，不构成投资建议。</span>
        <div className="flex gap-1.5">
          {chat.busy && <button type="button" className="btn h-8 gap-1 px-3 text-xs" onClick={chat.stop}><Square className="h-3.5 w-3.5" />停止</button>}
          {done && <button type="button" className="btn h-8 gap-1 px-3 text-xs" onClick={() => void save()}><NotebookPen className="h-3.5 w-3.5" />存入研究笔记</button>}
          {done && chat.sessionId && <button type="button" className="btn btn-primary h-8 gap-1 px-3 text-xs" onClick={() => { const id = chat.sessionId ?? undefined; onClose(); openAIFullscreen(id) }}><ExternalLink className="h-3.5 w-3.5" />在 AI 副驾继续追问</button>}
        </div>
      </div>
    </>
  )
}

function ScreenBody({ codes }: { codes: string[] }) {
  const toast = useToast()
  const [result, setResult] = useState<AIScreenResult | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const current = useRef<AbortController | null>(null)
  const load = useCallback((useLLM: boolean) => {
    current.current?.abort()
    const ctl = new AbortController()
    current.current = ctl
    setLoading(true)
    setError('')
    api.screenProposal(codes, useLLM, ctl.signal).then(
      (next) => { if (!ctl.signal.aborted) setResult(next) },
      (err: Error) => { if (!ctl.signal.aborted) setError(err instanceof ApiError ? err.message : String(err)) },
    ).finally(() => { if (current.current === ctl) setLoading(false) })
  }, [codes])
  useEffect(() => {
    load(false) // 打开即跑规则版（无需 AI）
    return () => current.current?.abort()
  }, [load])
  const save = async () => {
    if (!result) return
    try {
      await saveAINote(`调仓提案排雷 ${result.date}`, result.markdown, 'general')
      toast.success('排雷结果已存入研究笔记')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  return (
    <>
      <div className="min-h-[160px] flex-1 overflow-y-auto pr-1 text-[13px]">
        <p className="mb-2 text-xs text-[var(--ink-3)]">规则版排雷：ST/退市简称、近 30 天重要负面新闻与公告、股东减持、未来 30 天解禁、业绩预亏/预减。只做风险提示，不会修改任何委托，下单仍须通过模拟盘核心风控。</p>
        {error && <div className="mb-2 text-[var(--bad)]" role="alert">{error}</div>}
        {!result && loading && <div className="text-xs text-[var(--ink-3)]">正在排查 {codes.length} 个待买入标的…</div>}
        {result && (
          <>
            <div className="mb-2 flex flex-wrap gap-1.5 text-xs">
              {(['red', 'yellow', 'green'] as const).map((level) => <span key={level} className={`chip border ${screenLevel(level).className}`}>{screenLevel(level).dot} {screenLevel(level).label} {result.summary[level] ?? 0}</span>)}
            </div>
            <div className="flex flex-col gap-2">
              {result.items.map((item) => {
                const meta = screenLevel(item.level)
                return (
                  <div key={item.code} className="rounded-lg border border-[var(--line)] p-2.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className={`chip border text-[11px] ${meta.className}`}>{meta.dot} {meta.label}</span>
                      <span className="mono font-medium">{item.code}</span>
                      <span className="text-[var(--ink-2)]">{item.name}</span>
                    </div>
                    {item.reasons.length > 0 && (
                      <ul className="mt-1.5 space-y-1 pl-1 text-xs">
                        {item.reasons.map((reason, i) => {
                          const href = safeHref(reason.url)
                          return (
                            <li key={i} className="flex gap-1.5">
                              <span className={reason.level === 'red' ? 'text-[var(--bad)]' : 'text-[var(--warn)]'}>{reason.level === 'red' ? '●' : '○'}</span>
                              <span className="shrink-0 text-[var(--ink-3)]">{reason.date} {reasonKindLabel(reason.kind)}</span>
                              <span className="min-w-0 break-words text-[var(--ink-2)]">{href ? <a href={href} target="_blank" rel="noopener noreferrer nofollow" className="text-[var(--ink-2)] underline">{reason.text}</a> : reason.text}</span>
                            </li>
                          )
                        })}
                      </ul>
                    )}
                  </div>
                )
              })}
            </div>
            {result.llmComment && <div className="mt-3 rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-3"><div className="mb-1 text-xs font-semibold">AI 风控点评</div><SafeMarkdown text={result.llmComment} /></div>}
            {result.llmError && (
              <div className="mt-3 text-xs text-[var(--bad)]">
                AI 点评未生成：{result.llmError}
                {(result.llmReason === 'ai_not_configured' || result.llmReason === 'daily_limit') && <a href={AI_SETTINGS_HREF} className="ml-1.5 text-[var(--accent)] underline">打开 AI 投研配置</a>}
              </div>
            )}
          </>
        )}
      </div>
      <div className="mt-3 flex shrink-0 flex-wrap items-center justify-end gap-1.5 border-t border-[var(--line)] pt-3">
        <button type="button" className="btn h-8 gap-1 px-3 text-xs" disabled={loading} onClick={() => load(true)}><Sparkles className="h-3.5 w-3.5" />{loading ? '排查中…' : '附带 AI 风控点评'}</button>
        <button type="button" className="btn h-8 gap-1 px-3 text-xs" disabled={!result || loading} onClick={() => void save()}><NotebookPen className="h-3.5 w-3.5" />存入研究笔记</button>
      </div>
    </>
  )
}
