import type { ResearchNote } from '../../api'

export type NoteDraft = Pick<ResearchNote, 'id' | 'target' | 'title' | 'content' | 'tags'>
export type NoteEditor = { original: NoteDraft; draft: NoteDraft; error?: string }

// 每次打开都创建独立的原稿，每次输入都创建新的草稿。两条新笔记的 id 都可能是 0。
export function savedDraft(current: NoteEditor | null, sent: NoteEditor, saved: NoteDraft): NoteEditor | null {
  if (!current || current.original !== sent.original) return current
  if (current.draft === sent.draft) return null
  return { original: saved, draft: { ...current.draft, id: saved.id } }
}
