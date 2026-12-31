import { useEffect, useEffectEvent, useId, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from 'react'
import { ArrowRight, Bot, Clock, Search, X } from 'lucide-react'
import { api, type AlertTarget, type CryptoSymbolItem, type SecurityHit, type StrategyIndex } from './api'
import { paletteStrategyCache } from './paletteStrategyCache'
import { quoteHash, readRecentSecurities } from './quoteTargets'
import { cryptoHash, readPaletteVisits, rememberPaletteVisit, type PaletteVisit } from './paletteRoutes'
import { resolveHash } from './navigationModel'
import { aiPageContext, openAIDrawer } from './aiChat'
import {
  actionEntries, arrangePalette, askAIEntry, askAIQuestion, cryptoAddEntries, filterByMarket, rankPaletteSecurities, matchScore, nextPaletteMarket, normalizeQuery, palettePageEntries,
  pageShortcutEntries, paletteMarkets, PALETTE_MARKET_LABEL, securityTag, settingEntries, strategyDraftEntry, strategyEntries, targetLabel, tryChips, type PaletteEntry, type PaletteMarket,
  watchSearchEntries, type PalettePage, type PaletteStrategy, type PaletteTarget,
} from './paletteActions'
import { watchAdded } from './onboarding/useOnboarding'
import { followAdd, markCryptoBackfill, undoFollow } from './cryptoListModel'
import { useConfigPatch } from './hooks/useConfigPatch'
import './ui/shell.css'
import { useAIConfigState } from './ui/useAIConfig'
import { useUSMarket } from './hooks/useUSMarket'
import { visibleSettingItems } from './settings/settingsIndex'
import { useConfirm, useToast } from './ui/Feedback'
import { PALETTE_QUOTE_DELAY, paletteFeedItems, paletteFeedKey, paletteQuoteStale, paletteQuoteText, parsePaletteFeedKey } from './paletteQuotes'
import { useStreamStatus } from './hooks/streamHub'
import { quoteKey, useQuoteFeed, useQuoteSnap } from './hooks/quoteStore'
import { engineCode, hasRealtime } from './pages/watch/liveModel'
import { secAttr } from './ui/secNameModel'

/** App 提供的快捷指令（同步、简报、主题等），归入“动作”组。 */
export type PaletteAction = { key: string; title: string; search: string; run: () => void }

const kinds: Record<string, string> = { stock: '股票', fund: '场内 ETF', ofund: '场外基金', index: '指数', crypto: '加密交易对', us: '美股' }
/** 交易所状态前缀的说明（与 ui/SecName 的小标签同一套文字）。 */
const SEC_TAG_TITLE: Record<string, string> = { XD: '除息日（XD）', XR: '除权日（XR）', DR: '除权除息日（DR）', N: '上市首日（N）', C: '上市后前 5 个交易日（C）' }
const coinNames: Record<string, string> = { BTC: '比特币 Bitcoin', ETH: '以太坊 Ethereum', SOL: '索拉纳 Solana', XRP: '瑞波币 Ripple' }
const coinName = (symbol: string) => coinNames[symbol.replace(/(USDT|USDC|FDUSD|USD)$/, '')] ?? ''

/** v7-W2：证券行右侧的现价与今日涨跌（读 quoteStore；订阅在面板里统一做）。取不到不显示；A 股红涨绿跌。 */
function PaletteQuoteCell({ kind, code }: { kind: string; code: string }) {
  const realtime = hasRealtime(kind, code)
  const snap = useQuoteSnap(realtime ? quoteKey(kind, engineCode(kind, code)) : null)
  const stream = useStreamStatus()
  const text = realtime ? paletteQuoteText(kind, snap) : null
  if (!text || !snap) return null
  // 推流断开：价格变灰并写停在几点（跨包约定，paletteQuotes.paletteQuoteStale）
  const stale = paletteQuoteStale(stream, snap)
  const cls = stale ? '' : text.dir === 'up' ? 'up' : text.dir === 'down' ? 'down' : 'text-[var(--ink-2)]'
  return <span className={`mono tabular-nums ${stale ? 'text-[var(--ink-3)]' : 'text-[var(--ink)]'}`} data-live-price={snap.price} data-live-sec={`${kind}:${code}`} data-stale={stale ? '' : undefined}>
    {text.price}{text.pct && <span className={`ml-1.5 ${cls}`}>{text.pct}</span>}
    {stale && <span className="ml-1.5 font-sans text-[var(--warn)]">{stale}</span>}
  </span>
}

/** 当前页面上的证券（看盘页的股票、加密页的交易对），作为“加自选”“回测这只”等动作的对象。 */
function pageTarget(): PaletteTarget | undefined {
  const ctx = aiPageContext(location.hash)
  // 美股（kind=us）不进 A 股的动作（加自选、回测这只…），也不按 A 股搜索补名称
  if (ctx.code && ctx.kind !== 'us') {
    const kind = ctx.kind ?? 'stock'
    const name = readRecentSecurities().find((s) => s.code === ctx.code && s.kind === kind)?.name ?? ''
    return { kind, code: ctx.code, name }
  }
  if (ctx.symbol) return { kind: 'crypto', code: ctx.symbol, name: '' }
  return undefined
}


/**
 * v4 P13：命令面板分五组——证券、动作、页面、设置项、问 AI（方案 6.3）。
 * v5 W2（方案 5.4）：页面名称或别名命中时页面置顶（输入“美股”第一条是美股页）；证券按市场过滤，Tab / Shift+Tab 切换；
 * 空输入时给“试搜”芯片（美股、BABA、600519、BTC，按可用的市场显示）。
 * seed：键盘精灵（V7）在页面上直接敲的字符。面板懒加载期间 App 继续往里追加，挂载时一次性取走写进搜索框。
 * 写操作（加自选）执行前二次确认；“按建议调仓”只打开模拟盘调仓预览；“问 AI”带当前页面上下文打开抽屉。
 */
export default function CommandPalette({ onClose, items, actions, seed, onAlert, watchOnly = false }: {
  watchOnly?: boolean
  onClose: () => void
  items: PalettePage[]
  actions: PaletteAction[]
  seed?: RefObject<string | null>
  onAlert: (target?: AlertTarget) => void
}) {
  const [query, setQuery] = useState(() => seed?.current ?? '')
  const [matches, setMatches] = useState<{ term: string; hits: SecurityHit[]; failed?: boolean }>({ term: '', hits: [] })
  const [indices, setIndices] = useState<StrategyIndex[]>([])
  // v6-W7：策略库里的策略（内置、我的、AI），名称命中时打开策略编辑页。
  const [strategyList, setStrategyList] = useState<PaletteStrategy[]>(() => paletteStrategyCache.peek() ?? [])
  const [symbols, setSymbols] = useState<string[]>([])
  // v5 W11：加密已配置（有关注列表）时，搜索还会查交易所的全部交易对，没关注的给“加入关注并打开”。
  const [cryptoReady, setCryptoReady] = useState(false)
  const [cryptoHits, setCryptoHits] = useState<{ term: string; items: CryptoSymbolItem[] }>({ term: '', items: [] })
  const [recent] = useState(() => [
    ...readPaletteVisits(),
    ...readRecentSecurities().map(s => ({ href: quoteHash(s), title: targetLabel(s), detail: kinds[s.kind] ?? s.kind })),
  ])
  const [target, setTarget] = useState(pageTarget)
  // 当前证券没在“最近看过”里留名称时，按代码补一次名称（动作标题写“名称 代码”）。
  const targetCode = target && !target.name && target.kind !== 'crypto' ? target.code : ''
  useEffect(() => {
    if (!targetCode) return
    const request = new AbortController()
    api.searchSecurities(targetCode, request.signal).then(({ items }) => {
      const hit = (items ?? []).find((item) => item.code === targetCode && item.kind === target?.kind)
      if (hit?.name && !request.signal.aborted) setTarget((t) => (t && t.code === targetCode ? { ...t, name: hit.name } : t))
    }, () => {})
    return () => request.abort()
  }, [targetCode, target?.kind])
  const [activeKey, setActiveKey] = useState('')
  const config = useAIConfigState()
  const confirm = useConfirm()
  const toast = useToast()
  const dialog = useRef<HTMLDialogElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const closeButton = useRef<HTMLButtonElement>(null)
  const listId = useId()
  const idFor = (index: number) => `${listId}-${index}`

  useEffect(() => {
    const el = dialog.current
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : undefined
    el?.showModal()
    input.current?.focus()
    if (seed?.current != null) {
      const typed = seed.current
      seed.current = null
      setQuery(typed)
    }
    return () => { el?.close(); before?.focus({ preventScroll: true }) }
  }, [seed])

  const cryptoEnabled = !watchOnly && items.some(item => item.path === 'crypto' && !item.off)
  const libraryEnabled = !watchOnly && items.some(item => item.path === 'library' && !item.off)
  useEffect(() => {
    if (watchOnly) return
    const request = new AbortController()
    api.customStrategies(request.signal).then(({ indices }) => {
      if (!request.signal.aborted) setIndices(indices ?? [])
    }, () => {})
    if (cryptoEnabled) api.crypto(request.signal).then(result => {
      if (!request.signal.aborted && result.configured) { setSymbols(result.symbols); setCryptoReady(true) }
    }, () => {})
    return () => request.abort()
  }, [cryptoEnabled, watchOnly])

  const q = normalizeQuery(query)
  // v6-W7：策略名搜索的列表只在有输入时取，并在本次页面会话里缓存（paletteStrategyCache；换页时失效）。
  const wantStrategies = libraryEnabled && q !== ''
  useEffect(() => {
    if (!wantStrategies) return
    let alive = true
    paletteStrategyCache.get().then((list) => { if (alive) setStrategyList(list) }, () => {})
    return () => { alive = false }
  }, [wantStrategies])
  // “问 AI …”是提问，不拿去搜证券。
  const securityQuery = askAIQuestion(query).explicit ? '' : q
  useEffect(() => {
    if (!securityQuery) return
    const request = new AbortController()
    const timer = window.setTimeout(() => {
      api.searchSecurities(securityQuery, request.signal, watchOnly || /^\d{1,6}$/.test(securityQuery)).then(({ items }) => {
        if (!request.signal.aborted) setMatches({ term: securityQuery, hits: items ?? [] })
      }, () => { if (!request.signal.aborted) setMatches({ term: securityQuery, hits: [], failed: true }) })
    }, 150)
    return () => { request.abort(); window.clearTimeout(timer) }
  }, [securityQuery, watchOnly])

  // v5 W11：交易所交易对搜索（只读，免费公开接口经服务端缓存）；失败时静默，不出“加入关注”结果。
  useEffect(() => {
    if (!securityQuery || !cryptoReady || securityQuery.length < 2) return
    const request = new AbortController()
    const timer = window.setTimeout(() => {
      api.cryptoSymbols({ q: securityQuery, limit: 8 }, request.signal).then(({ items }) => {
        if (!request.signal.aborted) setCryptoHits({ term: securityQuery, items: items ?? [] })
      }, () => { if (!request.signal.aborted) setCryptoHits({ term: securityQuery, items: [] }) })
    }, 200)
    return () => { request.abort(); window.clearTimeout(timer) }
  }, [securityQuery, cryptoReady])

  // 方案 U2：装了美股插件时，证券组附上美股（打开美股看盘）；没装时不搜、不出现。
  const { installed } = useUSMarket()
  const usInstalled = installed && !watchOnly
  const [usMatches, setUSMatches] = useState<{ term: string; hits: { code: string; name: string; kind: 'us' }[] }>({ term: '', hits: [] })
  useEffect(() => {
    if (!securityQuery || !usInstalled) return
    const request = new AbortController()
    const timer = window.setTimeout(() => {
      api.usSearch(securityQuery, request.signal).then(({ items }) => {
        if (!request.signal.aborted) setUSMatches({ term: securityQuery, hits: (items ?? []).map((h) => ({ code: h.code, name: h.name, kind: 'us' as const })) })
      }, () => { if (!request.signal.aborted) setUSMatches({ term: securityQuery, hits: [] }) })
    }, 200)
    return () => { request.abort(); window.clearTimeout(timer) }
  }, [securityQuery, usInstalled])

  const env = useMemo(() => ({ pages: new Set(items.filter((item) => !item.off).map((item) => item.path)) }), [items])
  // v5 W2：证券的市场过滤（只有 A 股时不显示）。
  const markets = useMemo(() => paletteMarkets({ us: usInstalled, crypto: cryptoEnabled }), [usInstalled, cryptoEnabled])
  const [market, setMarket] = useState<PaletteMarket>('all')
  const activeMarket: PaletteMarket = markets.includes(market) ? market : 'all'
  const chips = useMemo(() => tryChips({ us: usInstalled, crypto: cryptoEnabled }), [usInstalled, cryptoEnabled])

  const commands = useMemo((): PaletteEntry[] => {
    if (watchOnly) return securityQuery && matches.term === securityQuery ? watchSearchEntries(matches.hits, securityQuery) : []
    const belongsToEnabledPage = (href: string) => env.pages.has(resolveHash(href).page)
    const pages = palettePageEntries(query, items)
    const commandItems: PaletteEntry[] = actions.flatMap((action) => {
      const score = matchScore(query, action.title, action.search)
      return score === null ? [] : [{ key: `cmd:${action.key}`, section: '动作' as const, title: action.title, detail: '', effect: { type: 'command' as const, key: action.key }, score }]
    })
    const ask = askAIEntry(query, config)

    if (!q) {
      const unique = new Map<string, PaletteVisit>()
      for (const item of recent) {
        if (belongsToEnabledPage(item.href) && !unique.has(item.href)) unique.set(item.href, item)
      }
      const recentItems: PaletteEntry[] = [...unique.values()].slice(0, 6).map((item) => ({
        key: `recent:${item.href}`, section: '最近访问', title: item.title, detail: item.detail, effect: { type: 'href', href: item.href }, score: 0,
      }))
      // 空输入：当前证券能用的动作在前（加自选、设告警…），再是快捷指令与全部页面，最后“问 AI”。
      const targetActions = target ? actionEntries('', env, target, true) : []
      return [...recentItems, ...arrangePalette({ 动作: [...targetActions, ...commandItems], 页面: pages, '问 AI': [ask] }, '')]
    }

    const securities: PaletteEntry[] = []
    const strategies: PaletteEntry[] = []
    let hitTarget: PaletteTarget | undefined
    if (securityQuery) {
      const local = matches.term === securityQuery ? matches.hits : []
      const has = (...values: (string | undefined)[]) => values.some(value => value && normalizeQuery(value).includes(securityQuery))
      const filtered = filterByMarket([
        ...indices.filter(index => has(index.code, index.name)).map(index => ({ ...index, kind: 'index' })),
        ...symbols.flatMap(code => {
          const name = coinName(code)
          return has(code, name) ? [{ code, name, kind: 'crypto' }] : []
        }),
        ...local,
        ...(usInstalled && usMatches.term === securityQuery ? usMatches.hits.slice(0, 6) : []),
      ], activeMarket)
      const securitiesByKind = rankPaletteSecurities(filtered, securityQuery, activeMarket === 'cn' ? 'stock' : target?.kind ?? 'stock')
      securities.push(...securitiesByKind.slice(0, 14).map((sec): PaletteEntry => ({
        key: `security:${sec.kind}:${sec.code}`, section: '证券', title: targetLabel(sec), tag: securityTag(sec), detail: kinds[sec.kind] ?? sec.kind, sec: { kind: sec.kind, code: sec.code },
        effect: { type: 'href', href: sec.kind === 'crypto' ? cryptoHash(sec.code) : quoteHash(sec) },
        score: normalizeQuery(sec.code) === securityQuery || normalizeQuery(sec.name).startsWith(securityQuery) ? 0 : 1,
      })))
      if (activeMarket === 'all' || activeMarket === 'crypto') {
        securities.push(...cryptoAddEntries(securityQuery, cryptoHits.term === securityQuery ? cryptoHits.items : [], symbols, coinName))
      }
      const top = securitiesByKind[0]
      if (top && (top.kind === 'stock' || top.kind === 'fund' || top.kind === 'crypto')) hitTarget = { kind: top.kind, code: top.code, name: top.name }
    }
    if (libraryEnabled) strategies.push(...strategyEntries(query, strategyList))
    // v6-W7：输入以“策略 ”开头时，第一条是“用这句话生成策略”。
    const draft = strategyDraftEntry(query, env)

    const actionItems = new Map<string, PaletteEntry>()
    for (const entry of [...(draft ? [draft] : []), ...actionEntries(query, env, target), ...(hitTarget ? actionEntries(query, env, hitTarget, true) : []), ...commandItems]) {
      if (!actionItems.has(entry.key)) actionItems.set(entry.key, entry)
    }
    return arrangePalette({
      证券: securities,
      动作: [...actionItems.values()].slice(0, 8),
      页面: [...pages, ...pageShortcutEntries(query, env.pages), ...strategies].sort((a, b) => a.score - b.score).slice(0, 10),
      设置项: settingEntries(query, visibleSettingItems({ usMarket: usInstalled })),
      '问 AI': [ask],
    }, query)
  }, [actions, activeMarket, config, cryptoHits, env, indices, items, libraryEnabled, matches, q, query, recent, securityQuery, strategyList, symbols, target, usInstalled, usMatches, watchOnly])

  // v7-W2（方案 5.3）：证券组前 6 只 A 股、ETF、指数带现价与涨跌，取价走看盘页同一条链路（useQuoteFeed / useQuoteSnap）。
  // 结果停稳 300ms 后才订阅；换词换订阅，面板关了（卸载）退订。
  const feedKey = paletteFeedKey(paletteFeedItems(commands))
  const [feedOn, setFeedOn] = useState('')
  useEffect(() => {
    const timer = window.setTimeout(() => setFeedOn(feedKey), PALETTE_QUOTE_DELAY)
    return () => window.clearTimeout(timer)
  }, [feedKey])
  const feedItems = useMemo(() => parsePaletteFeedKey(feedOn), [feedOn])
  useQuoteFeed(feedItems)

  const active = Math.max(0, commands.findIndex(item => item.key === activeKey))
  const activeID = commands.length > 0 ? idFor(active) : undefined
  useEffect(() => { if (activeID) document.getElementById(activeID)?.scrollIntoView({ block: 'nearest' }) }, [activeID])

  const dismiss = () => {
    dialog.current?.close()
    onClose()
  }
  const addToWatchlist = async (t: PaletteTarget) => {
    const label = targetLabel(t)
    const ok = await confirm({ title: '加入自选', message: `把 ${label} 加入自选？加入后可在今日“我的”查看，随时能移除。`, confirmText: '加入自选' })
    if (!ok) return
    try {
      await api.watchStock(t.kind, t.code)
      watchAdded()
      toast.success(`已加入自选：${label}`)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }
  // v5 W11：没关注的交易对“加入关注并打开”：先确认，再按最新的关注列表写 crypto.symbols（可撤销），
  // 记下要回填的交易对（加密页打开后请求一轮同步，正在同步时排队），最后打开它。
  const followPatch = useConfigPatch()
  const followCrypto = async (symbol: string) => {
    const ok = await confirm({ title: '加入关注', message: `把 ${symbol} 加入加密关注列表并打开？加入后会开始回填历史 K 线，可以在加密页左栏随时取消关注。`, confirmText: '加入关注并打开' })
    if (!ok) return
    let current: string[]
    try {
      const state = await api.crypto()
      current = state.configured ? state.symbols : []
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
      return
    }
    if (!current.includes(symbol)) {
      const next = followAdd(current, symbol)
      const saved = await followPatch({
        path: 'crypto.symbols', value: next, previous: current, undoValue: () => undoFollow(next, { kind: 'add', symbol }),
        label: '关注的交易对', valueText: `加入 ${symbol}`,
      })
      if (!saved) return
      markCryptoBackfill(symbol)
    }
    location.hash = cryptoHash(symbol)
  }
  const select = (item: PaletteEntry) => {
    dismiss()
    const effect = item.effect
    switch (effect.type) {
      case 'href':
        if (item.section === '页面' || item.section === '证券' || item.section === '最近访问') rememberPaletteVisit({ href: effect.href, title: item.title, detail: item.detail })
        location.hash = effect.href
        break
      case 'watch-add':
        void addToWatchlist(effect.target)
        break
      case 'alert': {
        const t = effect.target
        onAlert(t && (t.kind === 'stock' || t.kind === 'fund' || t.kind === 'crypto') ? { kind: t.kind, code: t.code, name: t.name || t.code } : undefined)
        break
      }
      case 'ask-ai':
        openAIDrawer(effect.question)
        break
      case 'command':
        actions.find((action) => action.key === effect.key)?.run()
        break
      case 'crypto-add':
        void followCrypto(effect.symbol)
        break
    }
  }
  // 输入六位代码后立即回车时，本地搜索可能还在防抖。只等本次代码的结果，不执行临时占首位的其他动作。
  const waiting = useRef('')
  const openExact = useEffectEvent(() => {
    const hit = commands.find(item => item.sec?.code === securityQuery)
    if (hit) select(hit)
  })
  useEffect(() => {
    if (waiting.current && waiting.current === matches.term && matches.term === securityQuery) {
      waiting.current = ''
      openExact()
    }
  }, [matches, securityQuery])
  const keyboard = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.nativeEvent.isComposing) return
    waiting.current = ''
    if (event.key === 'Tab') {
      event.preventDefault()
      // v5 W2：搜索框里按 Tab 切换证券的市场过滤（Shift+Tab 反向）；只有 A 股时 Tab 在搜索框与关闭按钮之间切换。
      if (document.activeElement === input.current && markets.length > 1) {
        setMarket(nextPaletteMarket(activeMarket, markets, event.shiftKey))
        setActiveKey('')
        return
      }
      if (document.activeElement === input.current) closeButton.current?.focus()
      else input.current?.focus()
    }
    if (event.target !== input.current) return
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      if (!commands.length) return
      const next = (active + (event.key === 'ArrowDown' ? 1 : -1) + commands.length) % commands.length
      setActiveKey(commands[next].key)
    }
    if (event.key === 'Enter' && !activeKey && /^\d{6}$/.test(securityQuery) && matches.term !== securityQuery && (activeMarket === 'all' || activeMarket === 'cn')) {
      event.preventDefault()
      waiting.current = securityQuery
      return
    }
    if (event.key === 'Enter' && commands[active]) {
      event.preventDefault()
      select(commands[active])
    }
  }
  const searching = Boolean(securityQuery) && matches.term !== securityQuery

  return <dialog ref={dialog} aria-label="投研命令面板" aria-modal="true" onKeyDown={keyboard}
    onCancel={event => { event.preventDefault(); dismiss() }} onClick={event => { if (event.target === dialog.current) dismiss() }}
    className="mx-auto mt-[min(10vh,5rem)] mb-0 w-[min(38rem,calc(100%-1.5rem))] max-w-none overflow-hidden rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-0 text-[var(--ink)] shadow-[var(--shadow-md)] backdrop:bg-black/55 backdrop:backdrop-blur-xs">
    <div className="flex items-center gap-3 border-b border-[var(--line)] px-4 py-3">
      <Search aria-hidden className="h-4 w-4 shrink-0 text-[var(--ink-2)]" />
      <input ref={input} value={query} role="combobox" aria-label={watchOnly ? '搜索股票加入自选' : '搜索证券、动作、页面、设置项，或问 AI'} aria-expanded="true" aria-controls={listId} aria-autocomplete="list" aria-activedescendant={activeID}
        onChange={event => { waiting.current = ''; setQuery(event.target.value); setActiveKey('') }} placeholder={watchOnly ? '输入股票名称、代码或拼音首字母' : '搜代码、名称、拼音、动作、页面、设置项，或输入“问 AI …”'}
        className="w-full border-0 bg-transparent text-sm text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:outline-none" />
      <button ref={closeButton} type="button" className="btn btn-ghost" aria-label="关闭命令面板" onClick={dismiss}><X size={16} /></button>
    </div>
    {markets.length > 1 && (
      <div className="palette-markets" role="group" aria-label="证券市场过滤（Tab 切换）">
        {markets.map((key) => (
          <button key={key} type="button" className="palette-chip" aria-pressed={activeMarket === key} tabIndex={-1}
            onMouseDown={event => event.preventDefault()} onClick={() => { waiting.current = ''; setMarket(key); setActiveKey(''); input.current?.focus() }}>
            {PALETTE_MARKET_LABEL[key]}
          </button>
        ))}
        <span className="ml-auto">Tab 切换市场</span>
      </div>
    )}
    {!watchOnly && !q && chips.length > 0 && (
      <div className="palette-try" role="group" aria-label="试搜">
        <span>试搜</span>
        {chips.map((chip) => (
          <button key={chip} type="button" className="palette-chip" tabIndex={-1} onMouseDown={event => event.preventDefault()}
            onClick={() => { setQuery(chip); setActiveKey(''); input.current?.focus() }}>{chip}</button>
        ))}
      </div>
    )}
    <div className="max-h-[min(60dvh,28rem)] overflow-y-auto p-2">
      <ul id={listId} role="listbox" aria-label="命令结果" className="m-0 list-none space-y-0.5 p-0">
        {commands.map((item, index) => <li key={item.key} role="presentation">
          {(index === 0 || commands[index - 1].section !== item.section) && <div className="px-3 pt-2 pb-1 text-[11px] font-medium text-[var(--ink-3)]">{item.section}</div>}
          <div id={idFor(index)} role="option" aria-selected={index === active} data-sec={item.sec ? secAttr(item.sec.code, item.sec.kind) : undefined} onMouseMove={() => setActiveKey(item.key)} onMouseDown={event => event.preventDefault()} onClick={() => select(item)}
            className={`flex cursor-pointer items-center justify-between gap-3 rounded-lg px-3 py-2 text-sm ${index === active ? 'bg-[var(--accent-soft)] text-[var(--accent)]' : 'text-[var(--ink)] hover:bg-[var(--panel-2)]'}`}>
            <span className="flex min-w-0 items-center gap-2">
              {item.section === '问 AI' && <Bot size={14} className="shrink-0 text-[var(--accent)]" aria-hidden />}
              {item.tag && <span className="sec-prefix" title={SEC_TAG_TITLE[item.tag]}>{item.tag}</span>}
              <span className="truncate font-medium">{item.title}</span>
              {item.section === '最近访问' && <Clock size={12} className="shrink-0 muted" aria-hidden />}
            </span>
            <span className="flex shrink-0 items-center gap-2 text-xs text-[var(--ink-2)]">{item.sec && <PaletteQuoteCell kind={item.sec.kind} code={item.sec.code} />}{item.detail}{index === active && <ArrowRight size={14} aria-hidden />}</span>
          </div>
        </li>)}
      </ul>
      {searching && <div className="px-3 py-2 text-xs muted" role="status">正在搜索证券…</div>}
      {watchOnly && q && !searching && !commands.length && <div className="px-3 py-2 text-xs muted" role="status">
        {matches.failed ? '搜索暂时失败，请稍后再试' : '没有找到对应的股票或场内基金'}
      </div>}
    </div>
    <div className="border-t border-[var(--line)] bg-[var(--bg-subtle)] px-4 py-2 text-[11px] text-[var(--ink-3)]">{watchOnly ? '选中股票或场内基金，确认后加入自选' : <>↑↓ 选择 · Enter 执行 · Esc 关闭{markets.length > 1 ? ' · Tab 切换市场' : ''} · 输入“问 AI …”直接提问</>}</div>
  </dialog>
}
