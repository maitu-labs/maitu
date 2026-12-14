import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, ChevronUp } from 'lucide-react'
import { api, type NewsItem } from '../../api'
import { bjClock } from '../../fmt'
import { pageHref } from '../../navigationModel'
import { newsHeadline } from '../../newsLogic'
import { useNews } from '../../newsStore'
import { categoryLabel, importanceLabel, securityNewsHref } from '../../notifyRules'
import { readStorage, writeStorage } from '../../safeStorage'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { ErrorState, LoadingState } from '../../ui/StateViews'

const COLLAPSE_KEY = 'mt-home-news-collapsed'

/**
 * V11 首页“重要资讯”窄栏（方案 0.2 / 5 节）：只显示重要度 ≥2 的最新 5 条（同一事件合并），可收起；
 * 完整的快讯流在资讯页。新的重要资讯经 SSE 到达时自动刷新。
 */
export function ImportantNewsRail({ initial }: { initial?: NewsItem[] } = {}) {
  const { subscribe, readVersion } = useNews()
  // v4 P8：首页第三行的 bundle 已取到同一查询的结果时直接用，第一次不再请求（之后照常随已读与新资讯刷新）。
  const [items, setItems] = useState<NewsItem[] | null>(initial ?? null)
  const primed = useRef(!!initial)
  const [error, setError] = useState('')
  const [collapsed, setCollapsed] = useState(() => readStorage(COLLAPSE_KEY) === '1')
  const timer = useRef<number | null>(null)
  const load = useCallback(() => {
    api.news({ category: 'all', minImportance: 2, collapse: 'cluster', limit: 5 }).then(data => { setItems(data); setError('') }, (err: Error) => setError(err.message || '资讯加载失败'))
  }, [])
  useEffect(() => {
    if (primed.current) { primed.current = false; return }
    load()
  }, [load, readVersion])
  useEffect(() => subscribe(item => {
    if (item.importance < 2 || timer.current !== null) return
    timer.current = window.setTimeout(() => { timer.current = null; load() }, 1500)
  }), [subscribe, load])
  useEffect(() => () => { if (timer.current !== null) window.clearTimeout(timer.current) }, [])
  const toggle = () => setCollapsed(value => { writeStorage(COLLAPSE_KEY, value ? '0' : '1'); return !value })
  const unreadCount = items?.filter(item => !item.read).length ?? 0
  return (
    <section className="panel news-rail" aria-label="重要资讯" data-ux-block="important-news">
      <div className="panel-head">
        <strong>重要资讯</strong>
        <HelpTip helpKey="important-news" label="重要资讯" />
        <span className="muted text-xs">{items ? (items.length ? `重要及紧急 · 最新 ${items.length} 条${unreadCount ? ` · ${unreadCount} 条未读` : ''}` : '最近没有重要资讯') : '重要度 ≥2 的最新 5 条'}</span>
        <span className="ml-auto flex items-center gap-1">
          <a className="btn btn-ghost h-6 px-2 text-[11px] no-underline" href={pageHref('news', { category: 'all' })}>全部资讯 →</a>
          <button type="button" className="btn btn-ghost h-6 w-6 justify-center px-0" aria-expanded={!collapsed} aria-label={collapsed ? '展开重要资讯' : '收起重要资讯'} onClick={toggle}>
            {collapsed ? <ChevronDown className="h-3.5 w-3.5" aria-hidden /> : <ChevronUp className="h-3.5 w-3.5" aria-hidden />}
          </button>
        </span>
      </div>
      {!collapsed && (
        <div className="px-4 pb-3">
          {items === null && !error ? <LoadingState rows={3} label="正在加载重要资讯" />
            : error && !items ? <ErrorState error={error} onRetry={load} />
              : items && items.length === 0 ? <p className="muted m-0 text-xs">最近没有重要度 ≥2 的资讯。普通快讯在资讯页；有重要资讯时右下角会弹出通知。</p>
                : <ul className="m-0 grid list-none gap-2 p-0">{(items ?? []).map(item => <RailRow key={item.id} item={item} />)}</ul>}
        </div>
      )}
    </section>
  )
}

function RailRow({ item }: { item: NewsItem }) {
  const codes = item.codes.filter(code => /^\d{6}$/.test(code)).slice(0, 2)
  const time = bjClock(item.ts, false)
  return (
    <li className={`text-xs ${item.read ? 'opacity-70' : ''}`}>
      <div className="flex items-start gap-2">
        <time className="mono shrink-0 text-[var(--ink-3)]">{time}</time>
        <span className={`tag shrink-0 ${item.importance >= 3 ? 'tag-bad' : 'tag-warn'}`}>{importanceLabel(item.importance)}</span>
        <a className="line-clamp-2 min-w-0 flex-1 text-[var(--ink)] no-underline hover:underline" href={`#/news/${encodeURIComponent(item.id)}?category=all`} title={item.title || item.content}>{newsHeadline(item).headline}</a>
      </div>
      <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 pl-[3.25rem] text-[11px] text-[var(--ink-3)]">
        <span>{item.mine ? '与我相关' : categoryLabel(item.category)}</span>
        {codes.map(code => <SecName key={code} code={code} name={item.names?.[code]} href={securityNewsHref(code, item.id)} />)}
      </div>
    </li>
  )
}
