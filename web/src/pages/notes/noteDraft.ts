import type { ResearchNote } from '../../api'

export type NoteDraft = Pick<ResearchNote, 'id' | 'target' | 'title' | 'content' | 'tags'>
export type NoteEditor = { original: NoteDraft; draft: NoteDraft; error?: string }

// 每次打开都创建独立的原稿，每次输入都创建新的草稿。两条新笔记的 id 都可能是 0。
export function savedDraft(current: NoteEditor | null, sent: NoteEditor, saved: NoteDraft): NoteEditor | null {
  if (!current || current.original !== sent.original) return current
  if (current.draft === sent.draft) return null
  return { original: saved, draft: { ...current.draft, id: saved.id } }
}

// 保存回包先于列表刷新到达。立即替换旧正文，让下次编辑基于刚保存的内容。
export function mergeSavedNote(notes: ResearchNote[], saved: ResearchNote) {
  return [saved, ...notes.filter(note => note.id !== saved.id)]
}
