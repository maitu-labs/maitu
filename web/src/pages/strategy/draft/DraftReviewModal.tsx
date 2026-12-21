import { useEffect, useMemo } from 'react'
import { ExternalLink, NotebookPen, Sparkles, Square, Wand2 } from 'lucide-react'
import { openAIFullscreen } from '../../../aiChat'
import { AIMessages, AINotConfiguredHint, saveAINote } from '../../../ui/AIChatView'
import { useToast } from '../../../ui/Feedback'
import { Modal } from '../../../ui/Modal'
import { useAIChat } from '../../../ui/useAIChat'
import { reviewSuggestions } from './draftModel'

export type DraftReviewRequest = { body: Record<string, unknown>; prompt: string }

/**
 * v7-W5：草稿页的“AI 挑刺”弹窗。流式评审和原来的场景弹窗一样（同一个 /api/ai/review/backtest，落会话，可存笔记、可在副驾追问）；
 * 评审写完后把“修改建议”一节的每一条做成“按这条改”按钮：点了关掉弹窗，把这句话填进“再改一句”并提交，得到下一版。
 * 建议是模型写的不可信文本：只当一句修改要求交给草稿接口（照常经过规则解析、模型和服务端校验），纯文本显示。
 */
export default function DraftReviewModal({ request, onClose, onApply }: {
  request: DraftReviewRequest
  onClose: () => void
  onApply: (suggestion: string) => void
}) {
  const toast = useToast()
  const chat = useAIChat()
  const { run } = chat
  const { body, prompt } = request
  useEffect(() => {
    void run('/api/ai/review/backtest', body, prompt) // request 在打开期间引用稳定，只发起一次
  }, [run, body, prompt])
  const answer = chat.messages.filter((m) => m.role === 'assistant').at(-1)
  const done = !!answer && !answer.streaming && !answer.error && !answer.stopped && !!answer.content
  const suggestions = useMemo(() => (done && answer ? reviewSuggestions(answer.content) : []), [done, answer])
  const title = 'AI 挑刺 · 草稿策略'
  const save = async () => {
    if (!answer) return
    try {
      await saveAINote(title, answer.content, 'general')
      toast.success('已存入研究笔记')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  return (
    <Modal size="3xl" scrollBody={false} icon={<Sparkles className="h-4 w-4" />} title={title} closeLabel={`关闭「${title}」`} onClose={onClose}>
      <div className="min-h-[160px] flex-1 overflow-y-auto pr-1">
        {chat.notConfigured ? <AINotConfiguredHint message={chat.notConfigured} /> : <AIMessages messages={answer ? [answer] : []} />}
      </div>
      {suggestions.length > 0 && (
        <div className="draft-review-apply mt-3 flex shrink-0 flex-col gap-1.5 border-t border-[var(--line)] pt-3" data-ux-block="draft-review-suggestions">
          <span className="text-xs text-[var(--ink-2)]">按建议改一版（等于把这句话填进“再改一句”）：</span>
          {suggestions.map((s) => (
            <div key={s} className="flex items-center gap-2 text-sm">
              <span className="min-w-0 flex-1 truncate" title={s}>{s}</span>
              <button type="button" className="btn btn-sm shrink-0 inline-flex items-center gap-1" data-action="apply-suggestion" onClick={() => onApply(s)}>
                <Wand2 size={13} aria-hidden="true" />按这条改
              </button>
            </div>
          ))}
        </div>
      )}
      <div className="mt-3 flex shrink-0 flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-3">
        <span className="text-[11px] text-[var(--ink-3)]">基于本地只读数据生成，不构成投资建议。</span>
        <div className="flex gap-1.5">
          {chat.busy && <button type="button" className="btn h-8 gap-1 px-3 text-xs" onClick={chat.stop}><Square className="h-3.5 w-3.5" />停止</button>}
          {done && <button type="button" className="btn h-8 gap-1 px-3 text-xs" onClick={() => void save()}><NotebookPen className="h-3.5 w-3.5" />存入研究笔记</button>}
          {done && chat.sessionId && <button type="button" className="btn h-8 gap-1 px-3 text-xs" onClick={() => { const id = chat.sessionId ?? undefined; onClose(); openAIFullscreen(id) }}><ExternalLink className="h-3.5 w-3.5" />在 AI 副驾继续追问</button>}
        </div>
      </div>
    </Modal>
  )
}
