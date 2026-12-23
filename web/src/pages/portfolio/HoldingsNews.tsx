import { useEffect, useMemo, useState } from 'react'
import { Newspaper } from 'lucide-react'
import { api, type NewsItem } from '../../api'
import { bjDateTime } from '../../fmt'
import { newsCodeKind, safeExternalURL } from '../../newsLogic'
import { SecName } from '../../ui/SecName'
import { HoverTip } from '../../ui/Term'

// 持仓关键新闻 / 公告：复用 /api/news?codes=…&minImportance=1，只读本地新闻库。
// 新闻是不可信文本：一律纯文本渲染（不使用 innerHTML），外链只放行 http/https，代码点击跳转看盘。
export default function HoldingsNews({ codes, names = {}, title = '持仓关键新闻 / 公告' }: { codes: string[]; names?: Record<string, string>; title?: string }) {
  const key = useMemo(() => [...new Set(codes.filter((c) => /^\d{6}$/.test(c)))].sort().slice(0, 50).join(','), [codes])
  const [items, setItems] = useState<NewsItem[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  useEffect(() => {
    if (!key) return
    const ctrl = new AbortController()
    setLoading(true)
    setError('')
    api.news({ codes: key.split(','), minImportance: 1, limit: 20, collapse: 'cluster' }, ctrl.signal)
      .then((list) => { setItems(list) }, (e: Error) => { if (!ctrl.signal.aborted) setError(e.message) })
      .finally(() => { if (!ctrl.signal.aborted) setLoading(false) })
    return () => ctrl.abort()
  }, [key])
  if (!key) return null
  const held = new Set(key.split(','))
  return (
    <section className="panel space-y-2 p-3" aria-label={title}>
      <div className="flex flex-wrap items-center gap-2">
        <Newspaper className="h-4 w-4 text-[var(--accent)]" />
        <strong><HoverTip tip="近期关联持仓、重要度 ≥1 的新闻与公告（本地新闻库）">{title}</HoverTip></strong>
      </div>
      {error && <div className="error text-xs" role="alert">新闻加载失败：{error}</div>}
      {loading && items.length === 0 ? <div className="muted small">加载中…</div> : items.length === 0 && !error ? <div className="muted small">持仓暂无关联的重要新闻或公告</div> : (
        <ul className="m-0 grid max-h-72 list-none gap-1.5 overflow-y-auto p-0">
          {items.map((item) => {
            const url = safeExternalURL(item.url)
            return (
              <li key={item.id} className="border-b border-[var(--line)] pb-1.5 text-xs">
                <div className="flex items-start gap-2">
                  <time className="mono shrink-0 text-[var(--ink-3)]">{bjDateTime(item.ts, { year: false, seconds: false })}</time>
                  {item.importance >= 3 ? <span className="tag tag-bad">突发</span> : item.importance === 2 ? <span className="tag tag-warn">重要</span> : null}
                  <span className="min-w-0 flex-1" title={item.content || item.title}>{item.title}</span>
                </div>
                <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[var(--ink-3)]">
                  {[...new Set(item.codes.map((c) => c.replace(/^(sh|sz|bj)/i, '')))].filter((c) => held.has(c)).map((c) => (
                    <SecName key={c} code={c} name={names[c]} href={`#/quote?kind=${newsCodeKind(c)}&code=${c}`} />
                  ))}
                  {url && <a className="text-[var(--accent)]" href={url} target="_blank" rel="noopener noreferrer">查看来源</a>}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
