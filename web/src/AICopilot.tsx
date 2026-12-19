import { useEffect } from 'react'
import { Download, NotebookPen, Sparkles } from 'lucide-react'
import { bjDateTime } from './fmt'
import { PRESET_CARDS, conversationMarkdown, noteTarget } from './aiChat'
import { useAIConfigState } from './ui/useAIConfig'
import { AIComposer, AIMessages, AISessionList, AISetupGuide, saveAINote, useAISessions } from './ui/AIChatView'
import { useAIChat, type ChatMessage } from './ui/useAIChat'
import { useToast } from './ui/Feedback'
import { AIInsightCard } from './ui/AIInsight'

// P10-C1：全屏「AI 投研副驾」工作台（#/ai，可带 ?session=ID 打开指定会话）。
// v5 W9：同样的能力已搬进“问 AI”抽屉的全屏模式（历史会话在抽屉里），这一页在 W11 改为跳转之前照常可用；
// 历史会话列表与没配模型时的一行引导和抽屉共用（ui/AIChatView）。

function hashSession(): number {
  const id = Number(new URLSearchParams(location.hash.split('?')[1] ?? '').get('session'))
  return Number.isInteger(id) && id > 0 ? id : 0
}

function downloadText(filename: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export default function AICopilot() {
  const toast = useToast()
  const config = useAIConfigState()
  const sessionsState = useAISessions()
  const sessions = sessionsState.sessions ?? []
  const refreshList = sessionsState.refresh
  const chat = useAIChat({ onSaved: refreshList })
  const { load, reset } = chat

  useEffect(() => {
    const open = () => {
      const id = hashSession()
      if (id) void load(id)
    }
    open()
    window.addEventListener('hashchange', open)
    return () => window.removeEventListener('hashchange', open)
  }, [load])

  const current = sessions.find((s) => s.id === chat.sessionId)
  const title = current?.title ?? (chat.messages[0]?.content.slice(0, 30) || 'AI 投研对话')

  const openSession = (id: number) => {
    if (id === chat.sessionId) return
    history.replaceState(history.state, '', `#/ai?session=${id}`)
    void load(id)
  }
  const newChat = () => {
    history.replaceState(history.state, '', '#/ai')
    reset()
  }
  const onDeleted = (id: number) => {
    if (id === chat.sessionId) newChat()
    refreshList()
  }
  const saveMessage = async (message: ChatMessage, index: number) => {
    const question = chat.messages[index - 1]?.role === 'user' ? chat.messages[index - 1].content : title
    try {
      await saveAINote(`AI：${question}`, message.content, noteTarget(current?.context))
      toast.success('已存入研究笔记')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  const finished = chat.messages.filter((m) => !m.streaming && !m.error && !m.stopped && m.content)
  const exportMarkdown = () => downloadText(`ai-${chat.sessionId ?? 'chat'}.md`, conversationMarkdown(title, finished, `${bjDateTime(Date.now())}（北京时间）`))
  const saveConversation = async () => {
    try {
      await saveAINote(`AI 对话：${title}`, conversationMarkdown(title, finished), noteTarget(current?.context))
      toast.success('整段对话已存入研究笔记')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  const empty = chat.messages.length === 0

  return (
    <div className="grid gap-4 lg:grid-cols-[240px_minmax(0,1fr)]">
      <aside className="panel flex max-h-[calc(100vh-9rem)] flex-col p-3">
        <AISessionList sessions={sessionsState.sessions} error={sessionsState.error} activeId={chat.sessionId} onOpen={openSession} onNew={newChat} onDeleted={onDeleted} className="min-h-0 flex-1" />
      </aside>

      <section className="panel flex min-h-[calc(100vh-9rem)] min-w-0 flex-col p-4">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--line)] pb-3">
          <div className="flex min-w-0 items-center gap-2">
            <Sparkles className="h-4 w-4 text-[var(--accent)]" />
            <h2 className="truncate text-[13px] font-semibold">{empty ? 'AI 投研副驾' : title}</h2>
          </div>
          {!empty && (
            <div className="flex gap-1.5">
              <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" disabled={!finished.length || chat.busy} onClick={exportMarkdown}>
                <Download className="h-3.5 w-3.5" />导出 Markdown
              </button>
              <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" disabled={!finished.length || chat.busy} onClick={() => void saveConversation()}>
                <NotebookPen className="h-3.5 w-3.5" />整段存入笔记
              </button>
            </div>
          )}
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto pr-1">
          {/* v4 P2 示范位置：今日市场一句话（没配模型时显示规则摘要） */}
          <div className="mb-3"><AIInsightCard kind="market_brief" subject="cn" title="今日市场一句话" className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-3" /></div>
          {chat.notConfigured && !empty && <div className="mb-3"><AISetupGuide examples={[]} /></div>}
          {chat.loadError && <div className="mb-3 text-sm text-[var(--bad)]">{chat.loadError}</div>}
          {empty ? (
            <div className="py-4">
              {config === 'loading' ? (
                // v4 P13：配置状态返回前不显示可点的示例（以前先可点、配置查询返回后才变灰）。
                <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-3" aria-busy="true" aria-label="正在检查 AI 模型配置">
                  {PRESET_CARDS.map((card) => <div key={card.title} className="h-[74px] animate-pulse rounded-lg bg-[var(--panel-2)]" aria-hidden />)}
                </div>
              ) : config === 'no' || chat.notConfigured ? (
                // v5 W9：没配模型时只有一行引导加 3 个示例（不再展示 6 张能力卡）。
                <AISetupGuide examples={PRESET_CARDS.slice(0, 3).map((card) => card.prompt)} />
              ) : (
                <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
                  {PRESET_CARDS.map((card) => (
                    <button key={card.title} type="button" disabled={chat.busy}
                      className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-3 text-left transition-colors hover:border-[var(--accent)] disabled:opacity-50"
                      onClick={() => void chat.send(card.prompt, { page: 'ai' })}>
                      <div className="text-[13px] font-medium text-[var(--ink)]">{card.title}</div>
                      <div className="mt-1 line-clamp-2 text-xs text-[var(--ink-3)]">{card.prompt}</div>
                    </button>
                  ))}
                </div>
              )}
            </div>
          ) : (
            <AIMessages messages={chat.messages} onSaveNote={(m, i) => void saveMessage(m, i)} />
          )}
        </div>

        <div className="mt-3 border-t border-[var(--line)] pt-3">
          <AIComposer busy={chat.busy} disabled={config === 'no' || config === 'loading'} placeholder={config === 'no' ? '配置 AI 模型后可以提问' : undefined} onSend={(text) => void chat.send(text, chat.sessionId ? undefined : { page: 'ai' })} onStop={chat.stop} autoFocus />
          <div className="mt-1.5 text-[11px] text-[var(--ink-3)]">AI 回答基于本地数据生成，可能有误，不构成投资建议。</div>
        </div>
      </section>
    </div>
  )
}
