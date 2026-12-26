import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowUp, ExternalLink, Search, Settings2, X } from 'lucide-react'
import { api, type NewsAIResp, type NewsItemWithAI } from '../../api'
import { bjDateTime } from '../../fmt'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { queryCache, useQuery } from '../../hooks/useQuery'
import { resolveHash } from '../../navigationModel'
import { newsHeadline, newsLLMLabel, safeExternalURL } from '../../newsLogic'
import { sourceLabel, useNews } from '../../newsStore'
import { CATEGORY_FILTERS, CATEGORY_HINT, CATEGORY_LABEL, NEWS_CATEGORIES, categoryLabel, clusterKey, codeKind, importanceLabel, securityNewsHref, sourceCount, type NewsCategoryFilter } from '../../notifyRules'
import { Modal } from '../../ui/Modal'
import { PageHeader } from '../../ui/PageHeader'
import { noTrade } from '../../quoteChange'
import { SecName } from '../../ui/SecName'
import { cleanSecName } from '../../ui/secNameModel'
import { EmptyState, ErrorState, LoadingState } from '../../ui/StateViews'
import { TrackRecordChip } from '../../ui/TrackRecordChip'
import { hashHref } from '../../ui/stateViewsModel'
import { useToast } from '../../ui/Feedback'
import { NotifySettings } from './NotifySettings'
import { NewsActions } from './NewsActions'
import { NewsAIDigest } from './NewsAIDigest'
import { TodayTopStrip } from './TodayTopStrip'
import { HelpTip } from '../../ui/HelpTip'
import { aiStatusTag, digestView, trackShort } from './newsAIModel'
import { quoteKey, useQuoteFeed, useQuoteSnap } from '../../hooks/quoteStore'
import { useStreamStatus } from '../../hooks/streamHub'
import { QuoteChange, type Quote } from './QuoteChange'
import { publishedAt, LEVEL_OPTIONS, NEWS_CATEGORY_KEY, canMergeNow, storedNewsCategory, streamQuoteUsable, withRememberedCategory, detailCodes, effectiveSelection, groupByTime, matchesFeed, mergeHead, newsListCacheKey, newsRouteHash, newsTabHash, parseNewsRoute, parseNewsTab, stepSelection, type NewsPageState, type NewsTab } from './newsPageModel'
import { useNewsPrefs } from '../../hooks/useNewsPrefs'
import { readStorage, writeStorage } from '../../safeStorage'
import './news.css'

/**
 * V11 资讯页（方案 9.1）：左栏筛选（分类、级别、来源、只看未读、搜索），中栏按时间分组的列表，右栏详情。
 * 快捷键：J / K 上下条，M 标记已读 / 未读，/ 搜索（说明在 L3 帮助抽屉，见 help/news.ts）。资讯一律按纯文本渲染，外链只放行 http/https。
 * v5 W7（方案 6.5）：页头“资讯 ｜ 日历”两个分段，日历是原事件日历（#/news?tab=calendar）；没选中时右侧默认显示第一条。
 */

const EventCalendar = lazy(() => import('./EventCalendar'))

const PAGE = 50

function useRoute(hasMine: boolean): [NewsPageState, (next: Partial<NewsPageState>) => void] {
  const read = useCallback(() => {
    const route = resolveHash(location.hash)
    return parseNewsRoute(route.rest, withRememberedCategory(route.rest, route.query, storedNewsCategory(readStorage(NEWS_CATEGORY_KEY))), hasMine)
  }, [hasMine])
  const [state, setState] = useState(read)
  useEffect(() => {
    const onHash = () => { if (resolveHash(location.hash).page === 'news') setState(read()) }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [read])
  const update = useCallback((next: Partial<NewsPageState>) => {
    setState(current => {
      const merged = { ...current, ...next }
      if (merged.id !== current.id) delete merged.fromCode
      const hash = newsRouteHash(merged)
      // 只改地址不新增历史（选中、筛选都是页内状态）；replaceState 不触发 hashchange。
      try { history.replaceState(history.state, '', hash) } catch { /* 嵌入环境禁止改写历史时照常工作 */ }
      return merged
    })
  }, [])
  return [state, update]
}

/** 关联证券的实时涨跌（只取当前列表与详情里出现的代码，30 秒刷新一次，后台暂停）。 */
function useNewsQuotes(codes: string[]): Record<string, Quote> {
  const [quotes, setQuotes] = useState<Record<string, Quote>>({})
  const key = codes.join(',')
  useVisibilityPoll(async ctx => {
    if (!key) return
    try {
      const next = await api.newsQuotes(key.split(','))
      if (ctx.active()) setQuotes(current => ({ ...current, ...next }))
    } catch { /* 行情源失败时只是不显示涨跌 */ }
  }, 30_000, { immediate: true, key })
  return quotes
}

/** 级别标签：普通（0）不打标签，列表里只有紧急、重要、一般三种。 */
function levelTag(importance: number) {
  if (importance <= 0) return null
  return <span className={`tag mr-1.5 ${importance >= 3 ? 'tag-bad' : importance === 2 ? 'tag-warn' : 'tag-muted'}`}>{importanceLabel(importance)}</span>
}

/** 当前分段（跟着地址变）。 */
function useNewsTab(): NewsTab {
  const read = () => parseNewsTab(resolveHash(location.hash).query)
  const [tab, setTab] = useState<NewsTab>(read)
  useEffect(() => {
    const onHash = () => { if (resolveHash(location.hash).page === 'news') setTab(parseNewsTab(resolveHash(location.hash).query)) }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  return tab
}

const TABS: { key: NewsTab; label: string }[] = [{ key: 'news', label: '资讯' }, { key: 'calendar', label: '日历' }]

export default function NewsPage() {
  const tab = useNewsTab()
  const tabs = (
    <nav className="seg news-tabs" aria-label="资讯分段" data-news-tabs="">
      {TABS.map(t => <a key={t.key} href={hashHref(newsTabHash(t.key))} aria-current={tab === t.key ? 'page' : undefined}>{t.label}</a>)}
    </nav>
  )
  return (
    <div className="page news-page" data-letter-hotkeys={tab === 'news' ? '' : undefined}>
      <PageHeader title="资讯" page="news" badge={tabs} />
      {tab === 'calendar'
        ? <Suspense fallback={<LoadingState rows={4} label="正在打开日历" className="p-3" />}><EventCalendar /></Suspense>
        : <NewsFeed />}
    </div>
  )
}

function NewsFeed() {
  const { counts, markRead, markUnread, markAllRead, readVersion, subscribe, sources: enabledSources } = useNews()
  const hasMine = (counts?.mine.total ?? 0) > 0
  const [route, setRoute] = useRoute(hasMine)
  const [items, setItems] = useState<NewsItemWithAI[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  // 新到的资讯：关掉“自动刷新新资讯”时累计条数（点小条重新加载）；打开时，列表在顶部就直接并入，
  // 往下翻看时只累计条数（pending，浮在列表上方的小条），回到顶部或点小条再并入，阅读位置不动。
  const [fresh, setFresh] = useState(0)
  const [pending, setPending] = useState(0)
  const [highlight, setHighlight] = useState<ReadonlySet<string>>(() => new Set())
  // 没有显式选中时右侧显示的那一条：并入新资讯前钉住，避免详情跟着换成新来的第一条（v7 N1）。
  const [pinned, setPinned] = useState('')
  const [prefs] = useNewsPrefs()
  const autoRefresh = prefs.autoRefresh
  const [detailItem, setDetailItem] = useState<NewsItemWithAI | null>(null)
  // v4 P10：资讯 AI 是否生效与方向判断战绩（摘要位、3 件事、列表方向标签共用，进页读一次）。
  // 读不到时摘要位按规则版显示。
  const aiState: NewsAIResp | null = useQuery('news-ai', () => api.newsAI(), { staleMs: 60_000 }).data ?? null
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [query, setQuery] = useState(route.q)
  const searchRef = useRef<HTMLInputElement>(null)
  const listRef = useRef<HTMLDivElement>(null)
  const generation = useRef(0)
  const toast = useToast()
  const routeRef = useRef(route)
  useEffect(() => { routeRef.current = route }, [route])
  // 地址里没写分类时：有自选或持仓相关资讯就默认看“与我相关”（计数读到后切一次，用户选过分类后不再自动切）。
  // v7 N2：记住了上次停留的分类时不再自动切换（useRoute 已带上那个分类）。
  const autoCategory = useRef(!new URLSearchParams(resolveHash(location.hash).query).has('category') && !route.id && !storedNewsCategory(readStorage(NEWS_CATEGORY_KEY)))
  useEffect(() => {
    if (!autoCategory.current || !counts) return
    autoCategory.current = false
    if (counts.mine.total > 0 && routeRef.current.category === 'all') setRoute({ category: 'mine' })
  }, [counts, setRoute])

  const { category, level, unread, q } = route
  const sourcesKey = route.sources.join(',')
  const requestOptions = useCallback((before?: NewsItemWithAI) => ({
    category, minImportance: level || undefined, unread: unread || undefined, q: q || undefined,
    collapse: 'cluster' as const, limit: PAGE, before: before ? `${before.ts},${before.id}` : undefined,
    sources: sourcesKey ? sourcesKey.split(',') : undefined,
  }), [category, level, unread, q, sourcesKey])
  const requestRef = useRef(requestOptions)
  useEffect(() => { requestRef.current = requestOptions }, [requestOptions])
  const itemCount = useRef(0)

  // 地址里没写分类时，先等计数（决定默认看“与我相关”还是“全部”）再拉列表，避免先拉一遍“全部”再切换；最多等 2.5 秒。
  const [categoryReady, setCategoryReady] = useState(() => !autoCategory.current)
  useEffect(() => {
    if (categoryReady) return
    if (counts) { setCategoryReady(true); return }
    const timer = window.setTimeout(() => setCategoryReady(true), 2500)
    return () => window.clearTimeout(timer)
  }, [categoryReady, counts])
  // v4 P18（复评 P2-2）：列表按请求参数进共享缓存。再次进入（或切回刚看过的筛选）先显示上次的结果，后台刷新后再换上，
  // 不再每次都等一个往返；第一次进入时悬停顶栏“资讯”已预取同一个地址（hooks/prefetchCore.ts firstApiFor）。
  const listKey = useMemo(() => newsListCacheKey(requestOptions()), [requestOptions])
  const listKeyRef = useRef(listKey)
  useEffect(() => { listKeyRef.current = listKey }, [listKey])
  useEffect(() => { if (items.length) queryCache.set(listKeyRef.current, items) }, [items])
  const load = useCallback(async () => {
    const gen = ++generation.current
    const key = newsListCacheKey(requestOptions())
    const cached = queryCache.get<NewsItemWithAI[]>(key).data
    if (cached) {
      setItems(cached)
      setHasMore(cached.length >= PAGE)
      setLoading(false)
    } else {
      setLoading(true)
    }
    setError('')
    setFresh(0)
    setPending(0)
    setPinned('')
    try {
      const data = await api.news(requestOptions())
      if (gen !== generation.current) return
      setItems(data)
      queryCache.set(key, data)
      setHasMore(data.length >= PAGE)
    } catch (err) {
      // 有上次的结果时不清空列表，只在刷新失败时提示
      if (gen === generation.current && !cached) setError(err instanceof Error ? err.message : '资讯加载失败')
    } finally {
      if (gen === generation.current) setLoading(false)
    }
  }, [requestOptions])
  useEffect(() => { if (categoryReady) void load() }, [load, categoryReady])

  // 已读状态变了（本页、铃铛或通知里标记）：静默刷新当前页的 read 标记，不打断阅读位置。
  const firstRead = useRef(true)
  useEffect(() => { itemCount.current = items.length }, [items.length])
  const itemsRef = useRef(items)
  useEffect(() => { itemsRef.current = items }, [items])
  useEffect(() => {
    if (firstRead.current) { firstRead.current = false; return }
    const gen = generation.current
    api.news({ ...requestRef.current(), limit: Math.min(200, Math.max(PAGE, itemCount.current)) }).then(data => {
      if (gen !== generation.current) return
      const read = new Map(data.map(item => [item.id, item.read]))
      setItems(list => list.map(item => read.has(item.id) ? { ...item, read: read.get(item.id) } : item))
    }, () => { /* 下次刷新再同步 */ })
  }, [readVersion])

  const loadMore = async () => {
    const last = items[items.length - 1]
    if (!last || loadingMore) return
    const gen = generation.current
    setLoadingMore(true)
    try {
      const data = await api.news(requestOptions(last))
      if (gen !== generation.current) return
      setItems(list => { const seen = new Set(list.map(item => item.id)); return [...list, ...data.filter(item => !seen.has(item.id))] })
      setHasMore(data.length >= PAGE)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载更多失败')
    } finally { setLoadingMore(false) }
  }

  // 没有显式选中时右侧默认显示第一条（只显示，不标已读，地址也不变）；J/K、M 和行高亮都按这个“生效的选中”走。
  // 自动并入新资讯后仍显示并入前的那一条（pinned），不会自己换成新来的第一条。
  const selectedID = effectiveSelection(route.id, pinned, items.map(item => item.id))
  const selectedRef = useRef(selectedID)
  useEffect(() => { selectedRef.current = selectedID }, [selectedID])

  // v7 N1：新资讯自动并入。重拉首页（服务端按当前搜索、来源、未读与同簇折叠过滤）后只把新事件插到最前面并短暂高亮；
  // 列表不在顶部时不插入，只累计条数，回到顶部或点浮出的小条再并入，所以往下翻看时列表不会跳。
  const merging = useRef(false)
  const mergeTimer = useRef<number | null>(null)
  const highlightTimer = useRef<number | null>(null)
  useEffect(() => () => {
    if (mergeTimer.current !== null) window.clearTimeout(mergeTimer.current)
    if (highlightTimer.current !== null) window.clearTimeout(highlightTimer.current)
  }, [])
  const atTop = useCallback(() => canMergeNow(listRef.current?.scrollTop ?? 0), [])
  const mergeNow = useCallback(async () => {
    if (merging.current) return
    merging.current = true
    const gen = generation.current
    try {
      const head = await api.news({ ...requestRef.current(), limit: PAGE })
      if (gen !== generation.current) return
      if (!atTop()) { setPending(value => Math.max(value, 1)); return }
      const { items: merged, added, replaced } = mergeHead(itemsRef.current, head, PAGE)
      setPending(0)
      if (replaced) {
        // 新来的超过一页、和当前列表接不上：整表换成首页（在顶部才会走到这里，不影响阅读位置），更早的用“加载更早”取。
        itemsRef.current = merged
        setItems(merged)
        setHasMore(true)
        return
      }
      if (added.length === 0) return
      itemsRef.current = merged
      setItems(merged)
      if (!routeRef.current.id) setPinned(current => current || selectedRef.current)
      setHighlight(new Set(added))
      if (highlightTimer.current !== null) window.clearTimeout(highlightTimer.current)
      highlightTimer.current = window.setTimeout(() => { highlightTimer.current = null; setHighlight(new Set()) }, 6000)
    } catch { /* 并入失败时下次新资讯到达再试 */ } finally { merging.current = false }
  }, [atTop])
  // 一波资讯接连到达时合并成一次重拉。
  const scheduleMerge = useCallback(() => {
    if (mergeTimer.current !== null) return
    mergeTimer.current = window.setTimeout(() => { mergeTimer.current = null; void mergeNow() }, 1200)
  }, [mergeNow])
  const autoRefreshRef = useRef(autoRefresh)
  useEffect(() => { autoRefreshRef.current = autoRefresh }, [autoRefresh])

  useEffect(() => subscribe(item => {
    if (!matchesFeed(routeRef.current, item)) return
    // 关掉自动刷新：沿用“有 N 条新资讯 · 点击刷新”。
    if (!autoRefreshRef.current) { setFresh(value => value + 1); return }
    if (atTop()) scheduleMerge()
    else setPending(value => value + 1)
  }), [subscribe, atTop, scheduleMerge])
  // 往下翻看时累计的新资讯：滚回顶部时并入。
  const onListScroll = useCallback(() => { if (pending > 0 && atTop()) scheduleMerge() }, [pending, atTop, scheduleMerge])
  const jumpToFresh = () => {
    listRef.current?.scrollTo({ top: 0 })
    void mergeNow()
  }
  const selected = useMemo(() => {
    const article = items.find(item => item.id === selectedID) ?? (detailItem?.id === selectedID ? detailItem : null)
    return article && { ...article, codes: detailCodes(article.codes, route.fromCode) }
  }, [items, selectedID, detailItem, route.fromCode])
  // 深链打开的资讯不在当前列表里：按 id 单独取。
  useEffect(() => {
    if (!selectedID || items.some(item => item.id === selectedID) || detailItem?.id === selectedID || loading) return
    let alive = true
    api.news({ id: selectedID }).then(list => { if (alive) setDetailItem(list[0] ?? null) }, () => { if (alive) setDetailItem(null) })
    return () => { alive = false }
  }, [selectedID, items, detailItem, loading])

  const detailRef = useRef<HTMLElement>(null)
  // 从持仓动态直接打开文章时，等列表和正文加载完再把窄屏滚到详情。
  useEffect(() => {
    if (route.fromCode && selected?.id && !loading && window.matchMedia('(max-width: 1023px)').matches) {
      detailRef.current?.scrollIntoView({ block: 'start' })
    }
  }, [route.fromCode, selected?.id, loading])
  const select = useCallback((item: NewsItemWithAI) => {
    setRoute({ id: item.id })
    if (!item.read) {
      setItems(list => list.map(entry => clusterKey(entry) === clusterKey(item) ? { ...entry, read: true } : entry))
      void markRead([item.id]).catch(() => { /* 下次刷新再同步 */ })
    }
  }, [markRead, setRoute])

  /** 点列表里的一条：窄屏时正文在列表下面，滚过去，否则看不出点开了。 */
  const openRow = (item: NewsItemWithAI) => {
    select(item)
    if (window.matchMedia('(max-width: 1023px)').matches) detailRef.current?.scrollIntoView({ block: 'start' })
  }

  const toggleRead = useCallback((item: NewsItemWithAI) => {
    const next = !item.read
    setItems(list => list.map(entry => clusterKey(entry) === clusterKey(item) ? { ...entry, read: next } : entry))
    setDetailItem(current => current && clusterKey(current) === clusterKey(item) ? { ...current, read: next } : current)
    void (next ? markRead([item.id]) : markUnread([item.id])).catch(() => toast.error('标记失败，请稍后再试'))
  }, [markRead, markUnread, toast])

  // 快捷键：J/K 上下条、M 已读/未读、/ 搜索。输入框与弹窗里不响应。
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.ctrlKey || event.metaKey || event.altKey || event.isComposing) return
      const target = event.target as HTMLElement | null
      if (target?.closest('input, textarea, select, [contenteditable="true"]') || document.querySelector('dialog[open]')) return
      const key = event.key.toLowerCase()
      if (key === '/') { event.preventDefault(); searchRef.current?.focus(); return }
      if (key === 'j' || key === 'k') {
        event.preventDefault()
        const id = stepSelection(items.map(item => item.id), selectedID, key === 'j' ? 1 : -1)
        const item = items.find(entry => entry.id === id)
        if (item) {
          select(item)
          listRef.current?.querySelector(`[data-news-id="${CSS.escape(id)}"]`)?.scrollIntoView({ block: 'nearest' })
        }
        return
      }
      if (key === 'm' && selected) { event.preventDefault(); toggleRead(selected) }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [items, selectedID, selected, select, toggleRead])

  const codes = useMemo(() => [...new Set([...items.slice(0, 40), ...(selected ? [selected] : [])].flatMap(item => item.codes.filter(code => /^\d{6}$/.test(code))))].slice(0, 50), [items, selected])
  const quotes = useNewsQuotes(codes)
  const groups = useMemo(() => groupByTime(items, Date.now()), [items])
  const unreadOf = (filter: NewsCategoryFilter) => filter === 'all' ? counts?.all : filter === 'mine' ? counts?.mine : counts?.categories[filter]
  const latest = items[0]

  const submitSearch = () => setRoute({ q: query.trim(), id: '' })
  const toggleSource = (source: string) => {
    const base = route.sources.length ? route.sources : enabledSources
    const next = base.includes(source) ? base.filter(s => s !== source) : [...base, source]
    setRoute({ sources: next.length === enabledSources.length ? [] : next, id: '' })
  }

  return (
    <>
      <TodayTopStrip ai={aiState} onOpen={item => { setDetailItem(item); select(item) }} />

      <dl className="news-kpis" data-ux-block="news-kpis" data-help-key="news-kpis" aria-label="资讯概况">
        <div><dt>24 小时资讯</dt><dd className="mono">{counts ? counts.all.total : '…'}</dd></div>
        <div><dt>与我相关</dt><dd className="mono">{counts ? <>{counts.mine.total}{counts.mine.unread > 0 && <span className="news-kpi-sub">{counts.mine.unread} 未读</span>}</> : '…'}</dd></div>
        <div><dt>重要 / 紧急</dt><dd className="mono">{counts ? <>{counts.all.important}<span className="news-kpi-sep">/</span><span className={counts.all.urgent ? 'text-[var(--bad)]' : ''}>{counts.all.urgent}</span></> : '…'}</dd></div>
        <div><dt>当前列表最新一条</dt><dd className="mono">{latest ? publishedAt(latest) : '—'}{latest && <span className="news-kpi-sub">{sourceLabel(latest.source)}</span>}</dd></div>
      </dl>

      <div className="news-grid">
        <aside className="panel news-filters" aria-label="资讯筛选" data-ux-block="news-filters" data-help-key="news-filters">
          <div className="news-filters-head"><span>筛选</span><HelpTip helpKey="news-filters" label="资讯筛选" /></div>
          <form className="news-search" role="search" onSubmit={event => { event.preventDefault(); submitSearch() }}>
            <Search className="h-3.5 w-3.5 text-[var(--ink-3)]" aria-hidden />
            <input ref={searchRef} className="input h-7 w-full" type="search" placeholder="搜索标题和正文（/）" value={query} onChange={event => setQuery(event.target.value)} onBlur={() => { if (query.trim() !== route.q) submitSearch() }} aria-label="搜索资讯标题和正文" />
          </form>
          <div className="news-filter-title">分类</div>
          <ul className="news-cats" role="list">
            {CATEGORY_FILTERS.map(filter => {
              const c = unreadOf(filter)
              return (
                <li key={filter}>
                  <button type="button" className={`news-cat ${route.category === filter ? 'on' : ''}`} aria-pressed={route.category === filter} onClick={() => { writeStorage(NEWS_CATEGORY_KEY, filter); setRoute({ category: filter, id: '' }) }} title={filter === 'all' ? '全部资讯（不含与自选持仓无关的普通公告）' : CATEGORY_HINT[filter]}>
                    <span>{CATEGORY_LABEL[filter]}</span>
                    {c ? (c.unread > 0 ? <span className="news-unread mono">{c.unread} 未读</span> : <span className="muted mono text-[11px]">{c.total}</span>) : null}
                  </button>
                </li>
              )
            })}
          </ul>
          <div className="news-filter-title">级别</div>
          <div className="seg news-levels" role="group" aria-label="级别">
            {LEVEL_OPTIONS.map(option => <button key={option.value} type="button" className={route.level === option.value ? 'on' : ''} aria-pressed={route.level === option.value} onClick={() => setRoute({ level: option.value, id: '' })}>{option.label}</button>)}
          </div>
          {enabledSources.length > 0 && <>
            <div className="news-filter-title">来源</div>
            <ul className="news-sources" role="list">
              {[...new Set(enabledSources.map(sourceLabel))].map(label => {
                const group = enabledSources.filter(source => sourceLabel(source) === label)
                const checked = route.sources.length === 0 || group.some(source => route.sources.includes(source))
                return <li key={label}><label className="flex items-center gap-2"><input type="checkbox" checked={checked} onChange={() => group.forEach(toggleSource)} />{label}</label></li>
              })}
            </ul>
          </>}
          <label className="mt-3 flex items-center gap-2 text-xs"><input type="checkbox" checked={route.unread} onChange={event => setRoute({ unread: event.target.checked, id: '' })} />只看未读</label>
          <button type="button" className="btn btn-ghost mt-3 h-7 justify-start px-2 text-xs" onClick={() => setSettingsOpen(true)}><Settings2 className="h-3.5 w-3.5" aria-hidden />通知设置…</button>
        </aside>

        <section className="panel news-list" aria-label="资讯列表" data-ux-block="news-list" data-help-key="news-list">
          <header className="news-list-head">
            <strong title={route.category === 'all' ? '与自选持仓无关的普通公告不在这里，去“公司公告”看全部' : CATEGORY_HINT[route.category]}>{CATEGORY_LABEL[route.category]}</strong>
            {route.q && <span className="muted text-[11px]">搜索“{route.q}”</span>}
            <button type="button" className="btn btn-ghost ml-auto h-6 px-2 text-[11px]" disabled={(unreadOf(route.category)?.unread ?? 0) === 0} onClick={() => { void markAllRead(route.category) }}>全部标为已读</button>
            <HelpTip helpKey="news-list" label="资讯列表" />
          </header>
          {/* v7 N1：新资讯提示浮在列表上方（不占位，出现、消失时列表不移动），可关掉。 */}
          {(fresh > 0 || (autoRefresh && pending > 0)) && (
            <div className="news-fresh" role="status" data-news-fresh={fresh > 0 ? 'manual' : 'auto'}>
              {fresh > 0
                ? <button type="button" className="news-fresh-btn" onClick={() => { void load() }}>有 {fresh} 条新资讯 · 点击刷新</button>
                : <button type="button" className="news-fresh-btn" onClick={jumpToFresh}><ArrowUp className="h-3 w-3" aria-hidden />{pending} 条新资讯 · 回到顶部</button>}
              <button type="button" className="news-fresh-close" aria-label="关闭新资讯提示" onClick={() => { setFresh(0); setPending(0) }}><X className="h-3 w-3" aria-hidden /></button>
            </div>
          )}
          <div ref={listRef} className="news-list-body" onScroll={onListScroll}>
            {loading && items.length === 0 ? <LoadingState rows={6} label="正在加载资讯" className="p-3" />
              : error && items.length === 0 ? <ErrorState error={error} onRetry={() => { void load() }} className="m-3" />
                : items.length === 0 ? <EmptyState className="m-3" title={route.unread ? '这里没有未读资讯' : route.q ? '没有找到相关资讯' : '这个分类暂时没有资讯'} hint={route.unread ? '最近 24 小时的资讯都读过了；更早的资讯自动算已读。' : route.q ? '换个关键词，或切到“全部”再搜。' : route.category === 'mine' ? '自选和持仓的公告、资讯会出现在这里；还没有自选时先去“自选与看盘”添加。' : '资讯每 20–120 秒采集一次，稍后再来看看。'} action={route.unread || route.q || route.level ? { label: '清除筛选', onClick: () => { setQuery(''); setRoute({ unread: false, q: '', level: 0, sources: [], id: '' }) } } : null} />
                  : groups.map(group => (
                    <div key={group.label}>
                      <div className="news-group">{group.label}</div>
                      {group.items.map(item => <NewsRow key={item.id} item={item} simAccount={route.simAccount} selected={item.id === selectedID} fresh={highlight.has(item.id)} quotes={quotes} ai={aiState} onSelect={() => openRow(item)} />)}
                    </div>
                  ))}
            {hasMore && items.length > 0 && <div className="p-3"><button type="button" className="btn btn-ghost h-7 text-xs" disabled={loadingMore} onClick={() => { void loadMore() }}>{loadingMore ? '加载中…' : '加载更早的资讯'}</button></div>}
          </div>
        </section>

        <section ref={detailRef} className="panel news-detail" aria-label="资讯详情" data-ux-block="news-detail" data-help-key="news-detail">
          {selected ? <NewsDetail item={selected} simAccount={route.simAccount} quotes={quotes} ai={aiState} onToggleRead={() => toggleRead(selected)} />
            : <div className="p-4"><EmptyState title={loading ? '正在加载资讯' : '这里没有可显示的资讯'} action={null} /></div>}
        </section>
      </div>

      {settingsOpen && (
        <Modal title="通知设置" description="哪些资讯弹出来，其余只进资讯页和铃铛" size="xl" onClose={() => setSettingsOpen(false)}>
          <NotifySettings />
        </Modal>
      )}
    </>
  )
}

function NewsRow({ simAccount, item, selected, fresh, quotes, ai, onSelect }: { simAccount?: number; item: NewsItemWithAI; selected: boolean; fresh?: boolean; quotes: Record<string, Quote>; ai: NewsAIResp | null; onSelect: () => void }) {
  const codes = item.codes.filter(code => /^\d{6}$/.test(code)).slice(0, 3)
  const count = sourceCount(item.sources, item.source)
  const text = newsHeadline(item)
  return (
    <article className={`news-row ${selected ? 'on' : ''} ${item.read ? 'read' : ''} ${fresh ? 'news-row-new' : ''}`} data-news-id={item.id} data-news-new={fresh ? '' : undefined} data-ux-block="news-item">
      <button type="button" className="news-row-main" aria-current={selected ? 'true' : undefined} onClick={onSelect}>
        <span className={`news-dot ${item.read ? '' : 'on'}`} aria-label={item.read ? '已读' : '未读'} />
        <time className="mono news-time">{publishedAt(item)}</time>
        <span className="news-row-body">
          <span className="news-title">{levelTag(item.importance)}{text.headline}</span>
          {text.body && <span className="news-summary">{text.body}</span>}
        </span>
      </button>
      <div className="news-row-meta">
        <span className="tag tag-muted">{item.mine ? '与我相关' : categoryLabel(item.category)}</span>
        {codes.map(code => <span key={code} className="inline-flex items-baseline gap-1"><SecName code={code} name={item.names?.[code]} href={securityNewsHref(code, item.id, simAccount)} /><QuoteChange quote={quotes[code]} /></span>)}
        <span className="muted">{count > 1 ? `${count} 个来源` : sourceLabel(item.source)}</span>
        {/* v4 P10：方向判断不配色（方案 8.5），旁边紧跟战绩或“尚无战绩” */}
        {item.ai && (item.ai.direction === '利好' || item.ai.direction === '利空')
          ? <span className="tag tag-muted" title={ai?.track.text}>AI 判断：{item.ai.direction} · {trackShort(ai?.track)}</span>
          : !item.ai && newsLLMLabel(item) && <span className="tag tag-muted">{newsLLMLabel(item)}</span>}
      </div>
    </article>
  )
}

/** 当前这条的关联证券最多前 LIVE_SECS 只用实时推流（价格 + 涨跌），其余仍用列表的 30 秒报价。 */
const LIVE_SECS = 3

function DetailSecurities({ simAccount, item, codes, quotes }: { simAccount?: number; item: NewsItemWithAI; codes: string[]; quotes: Record<string, Quote> }) {
  const live = useMemo(() => codes.slice(0, LIVE_SECS).map(code => ({ kind: codeKind(code), code })), [codes])
  useQuoteFeed(live)
  // 推流断开（重连中、离线）时快照会停在最后一笔：这时 3 只都退回 30 秒刷新的报价（Fable 评审 #151 第 1 条）。
  const streaming = streamQuoteUsable(useStreamStatus())
  return (
    <div className="news-detail-secs" data-notify-avoid data-live-secs={live.length}>
      <span className="muted text-[11px]">关联证券</span>
      {codes.map((code, i) => <span key={code} className="inline-flex items-baseline gap-1">
        <SecName code={code} name={item.names?.[code]} href={securityNewsHref(code, item.id, simAccount)} />
        {i < LIVE_SECS && streaming ? <LiveQuote kind={codeKind(code)} code={code} fallback={quotes[code]} /> : <QuoteChange quote={quotes[code]} />}
      </span>)}
    </div>
  )
}

/** 推流快照有价时显示“现价 涨跌”（data-live-price 与 W3 同一约定），没到时退回 30 秒报价的涨跌。 */
function LiveQuote({ kind, code, fallback }: { kind: string; code: string; fallback?: Quote }) {
  const snap = useQuoteSnap(quoteKey(kind, code))
  if (!snap || !(snap.price > 0) || snap.suspect) return <QuoteChange quote={fallback} />
  const quote: Quote = { price: snap.price, changePct: snap.preClose > 0 ? snap.changePct : NaN, trading: snap.trading, time: snap.time, halted: snap.halted, noTrade: noTrade(snap) }
  return <>
    <span className="mono text-[11px]" data-live-price={String(snap.price)} data-live-sec={`${kind}:${code}`} title={snap.time ? `行情时间 ${snap.time}（实时推送）` : undefined}>{snap.price.toFixed(kind === 'fund' ? 3 : 2)}</span>
    <QuoteChange quote={quote} />
  </>
}

function NewsDetail({ simAccount, item, quotes, ai, onToggleRead }: { simAccount?: number; item: NewsItemWithAI; quotes: Record<string, Quote>; ai: NewsAIResp | null; onToggleRead: () => void }) {
  const toast = useToast()
  const [feedback, setFeedback] = useState('')
  const url = safeExternalURL(item.url)
  const sources = [...new Set([...(item.sources ?? []), item.source].filter(Boolean))]
  const codes = item.codes.filter(code => /^\d{6}$/.test(code))
  const firstCode = codes[0]
  const oldItem = Date.now() - (item.firstSeen || item.ts) > 24 * 3600_000
  const text = newsHeadline(item)
  const aiMode = digestView(item, ai).mode
  const aiTag = aiMode === 'ai' ? null : aiStatusTag(ai)
  const sendFeedback = (expected: string) => {
    setFeedback(expected)
    if (!expected || expected === item.category) return
    api.newsFeedback(item.id, expected).then(() => toast.success('已记录，谢谢反馈。规则调整后会更准。'), (err: Error) => toast.error(err.message))
  }
  return (
    <div className="news-detail-body">
      <div className="news-detail-meta">
        <strong>详情</strong>
        <span className="mono">{bjDateTime(item.ts)}</span>
        <span>{item.mine ? '与我相关 · ' : ''}{categoryLabel(item.category)}</span>
        <span>{sources.length} 个来源</span>
        <HelpTip helpKey="news-detail" label="资讯详情" className="ml-auto" />
      </div>
      <h2 className="news-detail-title">{levelTag(item.importance)}{text.headline || '（无标题）'}</h2>
      {/* v7 N2：常用操作上移到标题下（1440×900 首屏内）；没开 AI 摘要时原因做成直达设置那一项的小标签，不再渲染复读正文的“规则摘要”框。 */}
      <div className="news-detail-ops" data-news-ops="">
        {firstCode && <a className="btn h-7 px-2.5 text-xs no-underline" href={hashHref(securityNewsHref(firstCode, item.id, simAccount))} data-jump="news-watch">{codes.length > 1 ? `看${cleanSecName(firstCode, item.names?.[firstCode]) || firstCode}` : '去看盘页'}</a>}
        <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={oldItem && item.read} title={oldItem ? '24 小时前的资讯自动算已读' : undefined} onClick={onToggleRead}>{item.read ? '标为未读' : '标为已读'}（M）</button>
        {aiMode !== 'ai' && aiTag && (aiTag.href
          ? <a className="tag tag-muted no-underline" href={hashHref(aiTag.href)} title={aiTag.title} data-jump="ai-settings">{aiTag.label}</a>
          : <span className="tag tag-muted" title={aiTag.title}>{aiTag.label}</span>)}
      </div>
      <p className="muted m-0 text-[11px]">来源：{sources.map(sourceLabel).join('、')}{url && <> · <a href={url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-0.5">查看原文<ExternalLink className="h-3 w-3" aria-hidden /></a></>}</p>
      {aiMode === 'ai' && <NewsAIDigest simAccount={simAccount} item={item} ai={ai} />}
      {codes.length > 0 && <DetailSecurities simAccount={simAccount} item={item} codes={codes} quotes={quotes} />}
      <div className="news-content">{text.body || '这条资讯只有标题，没有正文。'}</div>
      <div className="news-history" data-ux-block="news-track-record" data-help-key="news-track-record">
        <div className="mb-1 flex items-center gap-1 text-sm font-semibold">同类事件之后发生了什么<HelpTip helpKey="news-track-record" label="同类事件之后发生了什么" /></div>
        <TrackRecordChip kind="news" horizon={5} />
        {firstCode && <div className="mt-1.5 flex flex-wrap items-center gap-2 text-[11px]"><span className="muted">只看 {cleanSecName(firstCode, item.names?.[firstCode]) || firstCode}：</span><TrackRecordChip kind="news" subject={firstCode} horizon={5} /></div>}
      </div>
      <NewsActions key={firstCode} item={item} />
      <div className="news-actions">
        <label className="flex items-center gap-1 text-[11px] text-[var(--ink-2)]">
          分类不对？
          <select className="input h-7 text-xs" value={feedback} onChange={event => sendFeedback(event.target.value)} aria-label="这条资讯应该属于哪个分类">
            <option value="">选正确的分类</option>
            {NEWS_CATEGORIES.filter(c => c !== item.category).map(c => <option key={c} value={c}>{CATEGORY_LABEL[c]}</option>)}
          </select>
        </label>
      </div>
    </div>
  )
}
