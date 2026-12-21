import { useCallback, useEffect, useRef, useState } from 'react'
import { api, type NewsItem } from '../../api'
import { bjClock } from '../../fmt'
import { pageHref } from '../../navigationModel'
import { newsHeadline } from '../../newsLogic'
import { useNews } from '../../newsStore'
import { importanceLabel, securityNewsHref } from '../../notifyRules'
import { SecName } from '../../ui/SecName'
import { LoadingState, MissingBlock } from '../../ui/StateViews'

/**
 * v5 右栏“重要资讯”标签（方案 6.1，默认标签）：重要度 ≥2 的最新 5 条（同一事件合并，与资讯页同一查询），
 * 每条一行时间 + 重要度 + 标题，涉及的证券写“名称 + 代码”。首次用首页第二个 bundle 已取到的结果，
 * 之后随已读状态与新到的重要资讯刷新。标题是外部文本，只按纯文本渲染；完整快讯流在资讯页。
 */
export function TodayNews({ initial }: { initial?: NewsItem[] }) {
  const { subscribe, readVersion } = useNews()
  const [items, setItems] = useState<NewsItem[] | null>(initial ?? null)
  const primed = useRef(!!initial)
  const [error, setError] = useState('')
  const timer = useRef<number | null>(null)
  const load = useCallback(() => {
    api.news({ category: 'all', minImportance: 2, collapse: 'cluster', limit: 5 }).then((data) => { setItems(data); setError('') }, (err: Error) => setError(err.message || '资讯加载失败'))
  }, [])
  useEffect(() => {
    if (primed.current) { primed.current = false; return }
    load()
  }, [load, readVersion])
  useEffect(() => subscribe((item) => {
    if (item.importance < 2 || timer.current !== null) return
    timer.current = window.setTimeout(() => { timer.current = null; load() }, 1500)
  }), [subscribe, load])
  useEffect(() => () => { if (timer.current !== null) window.clearTimeout(timer.current) }, [])
  return (
    <div data-ux-block="important-news" aria-label="重要资讯">
      {items === null && !error ? <LoadingState rows={3} label="正在加载重要资讯" className="px-3 py-3" />
        : error && !items ? <MissingBlock className="m-3" reason={`资讯加载失败：${error}`} action={{ label: '重试', onClick: load }} />
          : items && items.length === 0 ? <MissingBlock className="m-3" reason="最近没有重要资讯" action={{ label: '全部资讯', href: '#/news' }} />
            : <ul className="today-news">{(items ?? []).map((item) => <NewsRow key={item.id} item={item} />)}</ul>}
      <a className="today-more no-underline" href={pageHref('news', { category: 'all' })}>全部资讯 →</a>
    </div>
  )
}

function NewsRow({ item }: { item: NewsItem }) {
  const codes = item.codes.filter((code) => /^\d{6}$/.test(code)).slice(0, 1)
  return (
    <li className={item.read ? 'is-read' : ''} data-ux-block="news-item">
      <time className="mono">{bjClock(item.ts, false)}</time>
      <span className={`tag ${item.importance >= 3 ? 'tag-bad' : 'tag-warn'}`}>{importanceLabel(item.importance)}</span>
      <a className="today-news-title" href={`#/news/${encodeURIComponent(item.id)}?category=all`} title={item.title || item.content}>
        {item.mine && <span className="tag tag-info">我的</span>}{newsHeadline(item).headline}
      </a>
      {codes.map((code) => <SecName key={code} code={code} name={item.names?.[code]} href={securityNewsHref(code, item.id)} className="today-news-sec" />)}
    </li>
  )
}
