import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { History, Maximize2, Minimize2, RotateCcw, Sparkles, X } from 'lucide-react'
import {
  AI_CONTEXT_EVENT, AI_DRAWER_SESSION_KEY, AI_FULLSCREEN_EVENT, AI_FULLSCREEN_PENDING_KEY, aiContextLabel, aiPageContext, aiSetupExamples, noteTarget,
  parseFullscreenRequest, quickPrompts, type AIPageContext,
} from '../aiChat'
import { readStorage, removeStorage, writeStorage } from '../safeStorage'
import { AIComposer, AIMessages, AISessionList, AISetupGuide, saveAINote, useAISessions } from './AIChatView'
import { useAIChat, type ChatMessage } from './useAIChat'
import { useAIConfigState } from './useAIConfig'
import { useToast } from './Feedback'

// P10-C1：顶栏「AI 副驾」快捷抽屉（按需懒加载）。打开时感知当前页面上下文（看盘代码、模拟盘账户、加密交易对），
// 只在发送提问时建立一次 fetch 流；不保持任何常驻连接。
// v4 P13：
//   - 模型配置状态返回前不显示可点的快捷提问（先是占位条）；
//   - 抽屉第一次打开后由外壳保持挂载：切页面、关了再开都是同一个会话（会话号存 sessionStorage，刷新页面后接着聊）；
//   - ask：⌘K“问 AI …”带来的问题，模型已配置时带当前页面上下文直接发送。
// v5 W9（方案 6.7、5.3）：
//   - “全屏”是抽屉自己的全屏模式（不再跳到 AI 工作台页）：左栏历史会话、右边对话；Esc 先退出全屏，再按一次关抽屉；
//   - “历史会话”从原 AI 工作台搬进抽屉：窄抽屉里点“历史会话”切到列表，点一条接着聊；
//   - 没配模型时只显示一行“配置后可以问这些问题”加 3 个示例（AISetupGuide），不再展示能力卡。
// 全屏层挂在 body 上：顶栏有 backdrop-filter，会成为抽屉里 fixed 元素的定位容器，挂在抽屉里铺不满整屏。
// 全屏层带 role="dialog"，外壳的“点外面关闭”会放过它。

type View = 'chat' | 'sessions'

export default function AIDrawer({ onClose, open = true, ask }: { onClose: () => void; open?: boolean; ask?: { question: string; seq: number } | null }) {
  const toast = useToast()
  const [ctx, setCtx] = useState<AIPageContext>(() => aiPageContext(location.hash))
  const config = useAIConfigState(open)
  const [view, setView] = useState<View>('chat')
  const [full, setFull] = useState(false)
  const showSessions = open && (full || view === 'sessions')
  const sessionsState = useAISessions(showSessions)
  const { refresh: refreshSessions } = sessionsState
  const chat = useAIChat({ onSaved: (id) => { writeStorage(AI_DRAWER_SESSION_KEY, String(id), 'session'); refreshSessions() } })
  const { load, send: sendChat, busy } = chat
  const root = useRef<HTMLDivElement>(null)
  const fullRoot = useRef<HTMLDivElement>(null)
  const [pending, setPending] = useState('')

  useEffect(() => {
    const onHash = () => setCtx(aiPageContext(location.hash))
    window.addEventListener('hashchange', onHash)
    // v7：页面发布的上下文变了（美股、加密页切股、切周期）也刷新顶部标签
    window.addEventListener(AI_CONTEXT_EVENT, onHash)
    return () => { window.removeEventListener('hashchange', onHash); window.removeEventListener(AI_CONTEXT_EVENT, onHash) }
  }, [])

  // 刷新页面后接着上一次的抽屉会话。
  useEffect(() => {
    const id = Number(readStorage(AI_DRAWER_SESSION_KEY, 'session'))
    if (Number.isInteger(id) && id > 0) void load(id)
  }, [load])

  // 接不上的旧会话（已在别处删掉等）不再反复去取。
  useEffect(() => { if (chat.loadError) removeStorage(AI_DRAWER_SESSION_KEY, 'session') }, [chat.loadError])

  const openSession = useCallback((id: number) => {
    writeStorage(AI_DRAWER_SESSION_KEY, String(id), 'session')
    void load(id)
    setView('chat')
  }, [load])

  // 从别处请求全屏（openAIFullscreen，可带会话号）：抽屉懒加载，所以挂载时和收到事件时都去取一次。
  useEffect(() => {
    const take = () => {
      const request = parseFullscreenRequest(readStorage(AI_FULLSCREEN_PENDING_KEY, 'session'))
      if (request === null) return
      removeStorage(AI_FULLSCREEN_PENDING_KEY, 'session')
      setFull(true)
      if (request > 0) openSession(request)
    }
    take()
    window.addEventListener(AI_FULLSCREEN_EVENT, take)
    return () => window.removeEventListener(AI_FULLSCREEN_EVENT, take)
  }, [openSession])

  // 关上抽屉时退出全屏，下次打开回到窄抽屉。
  useEffect(() => { if (!open) setFull(false) }, [open])

  // 重新打开、切换全屏、配置确认可用时把焦点放回输入框；进入全屏时输入框不可用（没配模型）就把焦点放在全屏层上，
  // 退出全屏时还给“全屏”按钮，键盘用户不会丢焦点。
  const fullButton = useRef<HTMLButtonElement>(null)
  const wasFull = useRef(false)
  useEffect(() => {
    if (!open) return
    const host = full ? fullRoot.current : root.current
    const input = config !== 'loading' && config !== 'no' ? host?.querySelector<HTMLTextAreaElement>('textarea:not(:disabled)') : null
    if (input) input.focus({ preventScroll: true })
    else if (full) fullRoot.current?.focus({ preventScroll: true })
    else if (wasFull.current) fullButton.current?.focus({ preventScroll: true })
    wasFull.current = full
  }, [open, config, full, view])

  // Esc 的层次：确认框 → 全屏 → 抽屉。都在 window 捕获阶段处理并 preventDefault：外壳在冒泡阶段的 Esc 监听看到 defaultPrevented
  // 就不再关抽屉，不管焦点此刻在全屏层里还是还在抽屉的按钮上。
  //   - 焦点在共享确认框（删除会话等，role="alertdialog" 的原生 dialog）里：只关确认框——拦下默认动作，再给它派一个 cancel 事件，
  //     走它自己的“取消”逻辑；不然外壳会把整个抽屉（连同全屏）一起关掉。
  //   - 全屏时：退出全屏。其他原生 dialog（如命令面板）里的 Esc 不管。
  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      const target = event.target instanceof Element ? event.target : null
      const confirmBox = target?.closest('dialog[open][role="alertdialog"]')
      if (confirmBox) {
        event.preventDefault()
        confirmBox.dispatchEvent(new Event('cancel', { cancelable: true }))
        return
      }
      if (!full || target?.closest('dialog[open]')) return
      event.preventDefault()
      setFull(false)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [open, full])

  // ⌘K 带来的问题：配置确认后再发（读取中先等着，没配置就留在提示里）。
  const handled = useRef(0)
  useEffect(() => {
    if (!ask || ask.seq === handled.current) return
    if (config === 'loading' || busy) return
    handled.current = ask.seq
    if (config === 'no') {
      setPending(ask.question)
      return
    }
    setPending('')
    setView('chat')
    void sendChat(ask.question, aiPageContext(location.hash))
  }, [ask, config, busy, sendChat])

  const contextText = aiContextLabel(ctx)
  const send = (text: string) => void sendChat(text, aiPageContext(location.hash))
  const reset = () => {
    removeStorage(AI_DRAWER_SESSION_KEY, 'session')
    chat.reset()
    setView('chat')
  }
  const onDeleted = (id: number) => {
    if (id === chat.sessionId) reset()
    refreshSessions()
  }
  const saveMessage = async (message: ChatMessage, index: number) => {
    const question = chat.messages[index - 1]?.content ?? 'AI 副驾'
    try {
      await saveAINote(`AI：${question}`, message.content, noteTarget(ctx))
      toast.success('已存入研究笔记')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  const notConfigured = config === 'no' || Boolean(chat.notConfigured)

  // 对话正文（窄抽屉和全屏共用）。
  const conversation = (
    <>
      {chat.loadError && chat.messages.length === 0 && <p className="mb-2 text-xs text-[var(--ink-3)]">上次的对话没有接上，可以直接开始新的提问。</p>}
      {chat.messages.length > 0 ? (
        <AIMessages messages={chat.messages} onSaveNote={(m, i) => void saveMessage(m, i)} />
      ) : config === 'loading' ? (
        <div className="flex flex-col gap-1.5 py-1" aria-busy="true">
          <div className="text-xs text-[var(--ink-3)]">正在检查 AI 模型配置…</div>
          {[0, 1, 2].map((i) => <div key={i} className="h-8 animate-pulse rounded-lg bg-[var(--panel-2)]" aria-hidden />)}
        </div>
      ) : notConfigured ? (
        <AISetupGuide examples={aiSetupExamples(ctx)} pending={pending} />
      ) : (
        <div className="flex flex-col gap-1.5 py-1">
          <div className="text-xs text-[var(--ink-3)]">针对当前页面快速提问：</div>
          {quickPrompts(ctx).map((prompt) => (
            <button key={prompt} type="button" disabled={chat.busy}
              className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-2.5 py-1.5 text-left text-sm text-[var(--ink-2)] hover:border-[var(--accent)] disabled:opacity-50"
              onClick={() => send(prompt)}>
              {prompt}
            </button>
          ))}
        </div>
      )}
      {notConfigured && chat.messages.length > 0 && <div className="mt-2"><AISetupGuide examples={[]} pending={pending} /></div>}
    </>
  )
  const composer = (
    <AIComposer busy={chat.busy} disabled={config === 'no' || config === 'loading'} onSend={send} onStop={chat.stop} autoFocus
      placeholder={config === 'no' ? '配置 AI 模型后可以提问' : '问问当前页面…（Enter 发送）'} />
  )
  const sessionList = (className: string) => (
    <AISessionList sessions={sessionsState.sessions} error={sessionsState.error} activeId={chat.sessionId} onOpen={openSession} onNew={reset} onDeleted={onDeleted} className={className} />
  )

  return (
    <div ref={root} className="flex max-h-[calc(100vh-5.5rem)] min-h-0 flex-col">
      <div className="mb-2 flex shrink-0 items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <Sparkles className="h-4 w-4 text-[var(--accent)]" />
          <strong className="text-[13px]">AI 副驾</strong>
          {contextText && <span className="chip truncate text-[11px]" title="当前页面上下文会随提问一起发送">{contextText}</span>}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {chat.messages.length > 0 && (
            <button type="button" className="btn btn-ghost h-7 px-2 text-xs" title="开始新对话" aria-label="开始新对话" onClick={reset} disabled={chat.busy}>
              <RotateCcw className="h-3.5 w-3.5" />
            </button>
          )}
          <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" aria-pressed={view === 'sessions'} onClick={() => setView(view === 'sessions' ? 'chat' : 'sessions')}>
            <History className="h-3.5 w-3.5" aria-hidden />历史会话
          </button>
          <button ref={fullButton} type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" data-ux-block="ai-fullscreen" aria-label="全屏" aria-pressed={full} title="全屏（左栏是历史会话）" onClick={() => setFull(true)}>
            <Maximize2 className="h-3.5 w-3.5" aria-hidden />全屏
          </button>
          <button type="button" className="btn btn-ghost h-7 px-2 text-xs" aria-label="关闭 AI 副驾" onClick={onClose}>
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {full ? (
        <p className="m-0 py-2 text-xs text-[var(--ink-3)]" role="status">已在全屏中打开。</p>
      ) : view === 'sessions' ? (
        sessionList('min-h-[12rem] flex-1')
      ) : (
        <>
          <div className="min-h-0 flex-1 overflow-y-auto pr-1">{conversation}</div>
          <div className="mt-2 shrink-0 border-t border-[var(--line)] pt-2">{composer}</div>
        </>
      )}

      {open && full && createPortal(
        <div ref={fullRoot} role="dialog" aria-modal="true" aria-label="问 AI（全屏）" data-ai-fullscreen="" tabIndex={-1}
          className="fixed inset-0 z-[70] grid grid-cols-1 bg-[var(--bg)] outline-none md:grid-cols-[260px_minmax(0,1fr)]">
          <aside className="hidden min-h-0 flex-col border-r border-[var(--line)] bg-[var(--panel)] p-3 md:flex">
            {sessionList('min-h-0 flex-1')}
          </aside>
          <section className="flex min-h-0 min-w-0 flex-col">
            <header className="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--line)] px-4 py-2.5">
              <div className="flex min-w-0 items-center gap-1.5">
                <Sparkles className="h-4 w-4 text-[var(--accent)]" />
                <strong className="truncate text-[13px]">AI 副驾</strong>
                {contextText && <span className="chip truncate text-[11px]" title="当前页面上下文会随提问一起发送">{contextText}</span>}
              </div>
              <div className="flex shrink-0 items-center gap-1">
                <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs md:hidden" aria-pressed={view === 'sessions'} onClick={() => setView(view === 'sessions' ? 'chat' : 'sessions')}>
                  <History className="h-3.5 w-3.5" aria-hidden />历史会话
                </button>
                <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" onClick={() => setFull(false)} title="退出全屏（Esc）">
                  <Minimize2 className="h-3.5 w-3.5" aria-hidden />退出全屏
                </button>
                <button type="button" className="btn btn-ghost h-7 px-2 text-xs" aria-label="关闭 AI 副驾" onClick={onClose}>
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </header>
            {/* 窄屏没有左栏：点“历史会话”在这里切到列表。 */}
            {view === 'sessions' && <div className="flex min-h-0 flex-1 flex-col p-3 md:hidden">{sessionList('min-h-0 flex-1')}</div>}
            <div className={`mx-auto min-h-0 w-full max-w-4xl flex-1 flex-col px-4 py-3 ${view === 'sessions' ? 'hidden md:flex' : 'flex'}`}>
              <div className="min-h-0 flex-1 overflow-y-auto pr-1">{conversation}</div>
              <div className="mt-3 shrink-0 border-t border-[var(--line)] pt-3">
                {composer}
                <div className="mt-1.5 text-[11px] text-[var(--ink-3)]">AI 回答基于本地数据生成，可能有误，不构成投资建议。</div>
              </div>
            </div>
          </section>
        </div>,
        document.body,
      )}
    </div>
  )
}
