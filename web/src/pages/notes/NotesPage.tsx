import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { ExternalLink, Plus, Search, Trash2, X } from 'lucide-react'
import { api, type ResearchNote, type SecurityHit } from '../../api'
import { SecName } from '../../ui/SecName'
import { bjDateTime } from '../../fmt'
import { useConfirm, useToast } from '../../ui/Feedback'
import { EmptyState, ErrorState } from '../../ui/StateViews'
import { PageHeader } from '../../ui/PageHeader'
import { cryptoNoteHits, NOTE_TEMPLATE, targetCategory, targetLink, type NoteCategory } from '../../notesTargets'
import { pairLabel } from '../../cryptoListModel'
import { mergeSavedNote, savedDraft, type NoteDraft, type NoteEditor } from './noteDraft'
import { useLatest } from '../../hooks/useLatest'

type Category = NoteCategory

/**
 * v7-W3：笔记的绑定对象用证券搜索下拉选（和快捷下单同一个搜索接口），不再手敲 stock:600519。
 * 存进去的格式不变（stock: / fund: / ofund: 加代码；不绑定时是 general）。组合、预测市场、美股页写的笔记保留原绑定，只能解除。
 * v8-G2：也能选到加密页配置的交易对（存成 crypto:BTCUSDT，不带交易所），排在证券后面；没开加密时下拉里没有。
 */
function NoteTargetPicker({ target, onChange }: { target: string; onChange: (target: string) => void }) {
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<SecurityHit[]>([])
  const [open, setOpen] = useState(false)
  const [names, setNames] = useState<Record<string, string>>({})
  const [pairs, setPairs] = useState<string[] | null>(null) // v8-G2：加密交易对，第一次输入时取一次
  const pairHits = pairs ? cryptoNoteHits(q, pairs) : []
  const any = hits.length + pairHits.length > 0
  const listId = useId()
  useEffect(() => {
    const kw = q.trim()
    if (!kw) { setHits([]); setOpen(false); return }
    const timer = setTimeout(() => api.searchSecurities(kw).then((r) => { setHits(r.items.slice(0, 8)); setOpen(true) }, () => { setHits([]); setOpen(true) }), 220)
    return () => clearTimeout(timer)
  }, [q])
  const wantPairs = pairs === null && q.trim() !== ''
  useEffect(() => {
    if (!wantPairs) return
    let live = true
    api.crypto().then((s) => { if (live) setPairs(s.configured ? s.symbols ?? [] : []) }, () => { if (live) setPairs([]) })
    return () => { live = false }
  }, [wantPairs])
  const pickPair = (symbol: string) => {
    onChange(`crypto:${symbol}`)
    setQ(''); setHits([]); setOpen(false)
  }
  const pick = (hit: SecurityHit) => {
    const next = `${hit.kind}:${hit.code}`
    setNames((all) => ({ ...all, [next]: hit.name }))
    onChange(next)
    setQ(''); setHits([]); setOpen(false)
  }
  const bound = target && target !== 'general'
  const sep = target.indexOf(':')
  const kind = sep > 0 ? target.slice(0, sep) : ''
  const code = sep > 0 ? target.slice(sep + 1) : ''
  const security = kind === 'stock' || kind === 'fund' || kind === 'ofund'
  return (
    <div className="relative flex min-w-0 items-center gap-1.5" data-note-target="">
      {bound ? <span className="tag tag-cold inline-flex max-w-56 items-center gap-1" title={target}>
        {security && names[target] ? <SecName code={code} name={names[target]} kind={kind} /> : <span className="truncate">{targetLink(target)?.label ?? target}</span>}
        <button type="button" className="text-[var(--ink-3)] hover:text-[var(--ink)]" aria-label="解除绑定" onClick={() => onChange('general')}><X className="h-3 w-3" /></button>
      </span> : <span className="muted shrink-0 text-xs">不绑定</span>}
      <div className="relative">
        <Search className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
        <input
          className="h-8 w-44 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] pr-2 pl-8 text-xs text-[var(--ink)]"
          placeholder={bound ? '换一只证券或交易对' : '绑定证券：代码 / 名称 / 交易对'}
          aria-label="绑定证券" aria-expanded={open && any} aria-controls={listId} role="combobox"
          value={q}
          onFocus={() => any && setOpen(true)}
          onBlur={() => window.setTimeout(() => setOpen(false), 150)}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && hits[0]) { e.preventDefault(); pick(hits[0]) } else if (e.key === 'Enter' && pairHits[0]) { e.preventDefault(); pickPair(pairHits[0]) }
            if (e.key === 'Escape') setOpen(false)
          }}
        />
        {open && any && <ul id={listId} role="listbox" className="absolute top-full left-0 z-30 mt-1 max-h-64 w-64 list-none overflow-y-auto rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-1.5 shadow-[var(--shadow-md)]">
          {hits.map((h) => <li key={h.kind + h.code} role="option" aria-selected={false}>
            <button type="button" className="flex w-full items-center rounded-lg px-2.5 py-1.5 text-left text-sm text-[var(--ink)] hover:bg-[var(--panel-2)]" onMouseDown={(e) => e.preventDefault()} onClick={() => pick(h)}>
              <SecName className="min-w-0" code={h.code} name={h.name} kind={h.kind} />
            </button>
          </li>)}
          {pairHits.map((s) => <li key={`crypto:${s}`} role="option" aria-selected={false}>
            <button type="button" className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm text-[var(--ink)] hover:bg-[var(--panel-2)]" onMouseDown={(e) => e.preventDefault()} onClick={() => pickPair(s)}>
              <span className="mono">{pairLabel(s)}</span><span className="tag tag-muted">加密</span>
            </button>
          </li>)}
        </ul>}
      </div>
    </div>
  )
}

export default function NotesPage() {
  const [notes, setNotes] = useState<ResearchNote[]>([])
  const [q, setQ] = useState('')
  const [cat, setCat] = useState<Category>('all')
  const [tag, setTag] = useState('')
  const [editor, setEditor] = useState<NoteEditor | null>(null)
  const editing = editor?.draft
  const [savingId, setSavingId] = useState<number | null>(null)
  const saving = savingId !== null
  const pending = useRef(false)
  const [loadError, setLoadError] = useState('')
  const reads = useLatest()
  const [loaded, setLoaded] = useState(false)
  const confirm = useConfirm()
  const toast = useToast()

  const load = useCallback(() => {
    const read = reads.start()
    api.notes('', 300).then(list => {
      if (!read.current()) return
      setNotes(list)
      setLoaded(true)
      setLoadError('')
    }, (e: Error) => { if (read.current()) setLoadError(e.message) })
  }, [reads])

  useEffect(() => {
    load()
  }, [load])

  const allTags = useMemo(() => {
    const map = new Map<string, number>()
    for (const n of notes) {
      if (!n.tags) continue
      for (const raw of n.tags.split(/[,，]/)) {
        const t = raw.trim()
        if (t) map.set(t, (map.get(t) ?? 0) + 1)
      }
    }
    return [...map.entries()].sort((a, b) => b[1] - a[1]).slice(0, 20)
  }, [notes])

  const filtered = useMemo(() => {
    const kw = q.trim().toLowerCase()
    return notes.filter((n) => {
      if (cat !== 'all' && targetCategory(n.target) !== cat) return false
      if (tag) {
        const tags = (n.tags || '')
          .split(/[,，]/)
          .map((x) => x.trim())
          .filter(Boolean)
        if (!tags.includes(tag)) return false
      }
      if (kw) {
        const hay = `${n.title}\n${n.content}\n${n.tags}\n${n.target}`.toLowerCase()
        if (!hay.includes(kw)) return false
      }
      return true
    })
  }, [notes, q, cat, tag])

  const open = async (draft: NoteDraft | null) => {
    if (editor && editor.original !== editor.draft && !await confirm({
      title: '放弃未保存的修改？', message: '当前笔记的未保存内容将丢失。', confirmText: '放弃修改', danger: true,
    })) return
    setEditor(draft && { original: draft, draft })
  }
  const change = (patch: Partial<NoteDraft>) => {
    setEditor(cur => cur && { original: cur.original, draft: { ...cur.draft, ...patch } })
  }
  const save = async () => {
    if (!editor || !editing || pending.current) return
    if (!editing.title.trim()) {
      setEditor({ ...editor, error: '请填写标题' })
      return
    }
    pending.current = true
    setSavingId(editing.id)
    setEditor({ ...editor, error: undefined })
    try {
      const saved = await api.saveNote({
        id: editing.id,
        target: editing.target.trim() || 'general',
        title: editing.title.trim(),
        content: editing.content,
        tags: editing.tags.trim(),
      })
      setNotes(list => mergeSavedNote(list, saved))
      setEditor(cur => savedDraft(cur, editor, saved))
      toast.success('已保存提交时的笔记内容')
      load()
    } catch (e) {
      setEditor(cur => cur?.original === editor.original ? { ...cur, error: (e as Error).message } : cur)
    } finally {
      pending.current = false
      setSavingId(null)
    }
  }

  const remove = async (id: number) => {
    const ok = await confirm({ title: '删除研究笔记', message: '确认删除这条研究笔记？删除后不可恢复。', confirmText: '删除', danger: true })
    if (!ok) return
    api.deleteNote(id).then(() => {
      toast.success('已删除笔记')
      load()
    }, (e: Error) => toast.error(e.message))
  }

  const newNote = () => open({ id: 0, target: 'general', title: '', content: '', tags: '' })
  const fromTemplate = () => open({ id: 0, ...NOTE_TEMPLATE })
  // v5 W9：还没有笔记时只给空状态（一行标题 + 写第一条 + 用模板写），不摆一排用不上的检索和分类。
  const empty = loaded && notes.length === 0

  return (
    <div className="page">
      <PageHeader title="研究笔记" page="notes"
        badge={notes.length > 0 ? <span className="tag tag-muted mono">共 {notes.length} 条</span> : undefined}
        actions={<button type="button" className="btn btn-primary" onClick={newNote}><Plus className="h-4 w-4" />新建笔记</button>} />

      {loadError && <ErrorState title="研究笔记读取失败" error={loadError} onRetry={load} />}

      {editing && (
        <section className="panel flex flex-col gap-3 p-4">
          <div className="flex flex-wrap gap-2">
            <input
              className="h-8 flex-1 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-3 text-sm text-[var(--ink)]"
              placeholder="标题（如：2026Q4 市场温度校准与宽基配置思考）"
              value={editing.title}
              onChange={(e) => change({ title: e.target.value })}
            />
            <NoteTargetPicker target={editing.target} onChange={(target) => change({ target })} />
            <input
              className="h-8 w-40 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-3 text-xs text-[var(--ink)]"
              placeholder="标签（逗号分隔）"
              value={editing.tags}
              onChange={(e) => change({ tags: e.target.value })}
            />
          </div>
          <textarea
            rows={5}
            className="w-full rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] p-3 text-sm text-[var(--ink)]"
            placeholder="记录逻辑、假设、证伪条件或交易复盘…"
            value={editing.content}
            onChange={(e) => change({ content: e.target.value })}
          />
          {editor?.error && <ErrorState title="笔记保存失败" error={editor.error} onRetry={save} retryLabel="重新保存" />}
          <div className="flex justify-end gap-2">
            <button className="btn" onClick={() => open(null)}>
              取消
            </button>
            <button className="btn btn-primary" disabled={saving} onClick={save}>
              {saving ? '保存中…' : '保存笔记'}
            </button>
          </div>
        </section>
      )}

      {/* 检索与过滤条 */}
      {!empty && <section className="panel flex flex-col gap-3 p-4">
        <div className="flex flex-wrap items-center gap-3">
          <div className="relative min-w-[220px] flex-1">
            <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
            <input
              className="h-8.5 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] pr-3 pl-9 text-sm text-[var(--ink)] focus:border-[var(--accent)] focus:outline-none"
              placeholder="搜索标题、正文、标签或标的代码…"
              value={q}
              onChange={(e) => setQ(e.target.value)}
            />
          </div>
          <div className="seg">
            {(
              [
                ['all', '全部'],
                ['security', '个股 / 基金 / 美股'],
                ['pm', 'Polymarket'],
                ['portfolio', '组合'],
                ['general', '通用复盘'],
              ] as [Category, string][]
            ).map(([k, label]) => (
              <button key={k} className={cat === k ? 'on' : ''} onClick={() => setCat(k)}>
                {label}
              </button>
            ))}
          </div>
        </div>
        {allTags.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-xs text-[var(--ink-3)]">标签：</span>
            <button className={`btn btn-ghost text-xs ${tag === '' ? 'text-[var(--accent)] font-semibold' : ''}`} onClick={() => setTag('')}>
              全部
            </button>
            {allTags.map(([t, cnt]) => (
              <button
                key={t}
                className={`btn btn-ghost text-xs ${tag === t ? 'text-[var(--accent)] font-semibold' : ''}`}
                onClick={() => setTag(tag === t ? '' : t)}
              >
                #{t} <span className="mono text-[11px] text-[var(--ink-3)]">({cnt})</span>
              </button>
            ))}
          </div>
        )}
      </section>}

      {/* 笔记列表 */}
      {(loaded || notes.length > 0) && <section className="panel overflow-hidden">
        {filtered.length === 0 ? (
          notes.length === 0
            ? <EmptyState title="还没有研究笔记" hint="记下买入理由和卖出条件，复盘时对照着看。" action={{ label: '写第一条笔记', onClick: newNote }} secondary={{ label: '用模板写', onClick: fromTemplate }} />
            : <EmptyState title="没有符合条件的笔记" action={{ label: '清除筛选', onClick: () => { setQ(''); setCat('all'); setTag('') } }} />
        ) : (
          <div className="divide-y divide-[var(--line)]">
            {filtered.map((n) => {
              const link = targetLink(n.target)
              return (
                <article key={n.id} className="px-5 py-4">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <strong className="text-[13px] text-[var(--ink)]">{n.title}</strong>
                      {link ? (
                        <a href={link.href} className="tag tag-cold inline-flex items-center gap-1 no-underline hover:underline">
                          {link.label}
                          <ExternalLink className="h-3 w-3" />
                        </a>
                      ) : (
                        <span className="tag tag-muted mono">{n.target}</span>
                      )}
                      {n.tags &&
                        n.tags
                          .split(/[,，]/)
                          .map((t) => t.trim())
                          .filter(Boolean)
                          .map((t) => (
                            <button
                              key={t}
                              type="button"
                              onClick={() => setTag(t)}
                              className="tag tag-muted cursor-pointer border-0"
                            >
                              #{t}
                            </button>
                          ))}
                    </div>
                    <div className="flex items-center gap-2">
                      <span className="mono text-[11px] text-[var(--ink-3)]">
                        {n.updatedAt && bjDateTime(n.updatedAt)}
                      </span>
                      <button
                        className="btn btn-ghost text-xs"
                        disabled={savingId === n.id}
                        onClick={() => open({ id: n.id, target: n.target, title: n.title, content: n.content, tags: n.tags })}
                      >
                        编辑
                      </button>
                      <button type="button" className="btn btn-ghost text-[var(--bad)]" aria-label={`删除笔记「${n.title}」`} title="删除笔记" disabled={editing?.id === n.id || saving} onClick={() => remove(n.id)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                  {n.content && <p className="mt-2.5 whitespace-pre-wrap text-xs leading-relaxed text-[var(--ink-2)]">{n.content}</p>}
                </article>
              )
            })}
          </div>
        )}
      </section>}
    </div>
  )
}
