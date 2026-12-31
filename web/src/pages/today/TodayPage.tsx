import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { api, ApiError, type NewsItem } from '../../api'
import { strategyApi } from '../../api/endpoints'
import type { AIInsight, DataHealth, DataHealthDomain, HomeBreadthEvent, HomeIndicesEvent, HomeMarket, MarketStatus, MyDay, MyDayQuote, Overview, Situations, TdxUnusualResp, Watchworthy } from '../../api/types'
import { QUERY_KEYS, queryCache, useQuery } from '../../hooks/useQuery'
import { useJobFinished } from '../../hooks/useJobFinished'
import { useLiveStream } from '../../hooks/useLiveStream'
import { useStreamStatus } from '../../hooks/streamHub'
import { readStorage, writeStorage } from '../../safeStorage'
import { rankSpeed, speedFrame, speedKey, speedWindow, type SpeedFrame, type SpeedWindow } from './speed'
import { useUIModules } from '../../hooks/useUIModules'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { useInitQuery } from '../../hooks/useInitStatus'
import { initSettledSignature } from '../../initModel'
import { refreshOnboarding, WATCH_ADDED_EVENT } from '../../onboarding/useOnboarding'
import { InitProgress } from './InitProgress'
import { OverviewDataContext } from '../../overviewContext'
import { pageHref } from '../../navigationModel'
import { CloudMapCompact } from '../cloud/CloudCompact'
import { cloudCompactKey, cloudFixOf, COMPACT_TOP, type CloudFix } from '../cloud/cloudModel'
import ResearchBrief from '../../ResearchBrief'
import { useCoreSyncFix } from '../../useCoreSyncFix'
import { useToast } from '../../ui/Feedback'
import { DataBanner } from '../../ui/DataBanner'
import { fetchDataHealth, startHealthFix } from '../../ui/HealthDot'
import { Panel } from '../../ui/Panel'
import { LoadingState, MissingBlock } from '../../ui/StateViews'
import { RankPanel, UnusualList, WatchList, WeekEventsBlock } from './LowerPanels'
import { MarketStrip } from './MarketStrip'
import { MyDayPanel } from './MyDayPanel'
import { OvernightUSLine, useOvernightUS } from './OvernightUSCard'
import { SituationsList } from './SituationsPanel'
import { situationsReady } from './situationsModel'
import { PositionPanel } from './PositionPanel'
import { ProposalTodo } from './ProposalTodo'
import { TodayBrief } from './TodayBrief'
import { TodayNews } from './TodayNews'
import { TodoTabs } from './TodoTabs'
import { adviceBasis, applyQuotes, briefPhaseTitle, bundleData, marketConclusion, showInitProgress, todayPhase, todoTabs, weekEvents, type HomeStrategyState, type TodoTabKey } from './todayModel'
import { startBootstrap } from '../../api/bootstrap'
import { readMarketSnapshot, saveMarketSnapshot, shouldWriteMarketSnapshot, snapshotLabel } from '../../shellSnapshot'
import './today.css'

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

type HomeEvents = { home_indices: HomeIndicesEvent; home_breadth: HomeBreadthEvent }
type MyDayEvents = { myday_quotes: { items: MyDayQuote[]; asOf: string }; myday_changed: { at: string } }

/** 时段说明：放在“今日速览”时段标签的悬停里（初始化、午休、休市）。 */
const PHASE_NOTE: Record<string, string> = {
  init: '首次初始化中：已完成的部分会立刻解锁，其余区块显示进度。',
  lunch: '午间休市：数字停在 11:30，13:00 继续更新。',
  holiday: '今天休市：数据是最近一个交易日的收盘。',
}

/** 首屏 bundle 取到的、只在挂载时用一次的数据（之后各面板自己刷新）。 */
type Primed = { brief?: AIInsight | null }
/** 第二个 bundle（?part=lower）取到的右栏数据。 */
type LowerPrimed = { unusual?: TdxUnusualResp; watch?: Watchworthy; news?: NewsItem[]; situations?: Situations }

/**
 * v5 首页“今日”（方案 6.1、D3）：按“我的 / 市场 / 该做什么”三栏，1440×900 首屏不滚动回答三问——
 * 哪些股票有情况（左栏）、哪些数据不对（顶部横幅，有问题才出现）、今天该看什么（右栏：仓位建议、本周事件、重要资讯等标签）。
 * 取数沿用两个 bundle：/api/home/bundle（市场带、速览、我的、云图小图、仓位与它在用的策略、数据健康）和 ?part=lower
 * （异动、值得关注、重要资讯、涨停连板）；本周事件取自“我的”里的事件原因，不另发请求。
 * 数据健康和顶栏状态胶囊共用一份缓存（QUERY_KEYS.dataHealth），bundle 回来时直接填进去，横幅不再单独请求。
 */
export default function TodayPage() {
  const { setData: publishOverview } = useContext(OverviewDataContext)
  const [status, setStatus] = useState<MarketStatus | null>(null)
  const [market, setMarket] = useState<HomeMarket | null>(null)
  // v4 P16 首屏快照：上一次成功的市场带先显示（标“上次的数据（x 分钟前）· 更新中”），只在确认已登录后显示。
  const [marketSnap] = useState(() => readMarketSnapshot<HomeMarket>())
  const [snapAllowed, setSnapAllowed] = useState(false)
  const [marketFailed, setMarketFailed] = useState(false)
  const snapWrittenAt = useRef(0)
  const [myday, setMyDay] = useState<MyDay | null>(null)
  const [minutes, setMinutes] = useState(() => speedWindow(readStorage(speedKey)))
  const [frame, setFrame] = useState<SpeedFrame | null>(null)
  const connected = useStreamStatus() === 'connected'
  const speedTimer = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(speedTimer.current), [])
  const selectWindow = (n: SpeedWindow) => {
    setMinutes(n)
    writeStorage(speedKey, String(n))
    setFrame((f) => f && rankSpeed(f, n))
  }
  const [mydayError, setMyDayError] = useState('')
  const [overview, setOverview] = useState<Overview>()
  const [overviewError, setOverviewError] = useState('')
  const [homeStrategy, setHomeStrategy] = useState<HomeStrategyState>({ status: 'loading' })
  const [fixing, setFixing] = useState('')
  const [primed, setPrimed] = useState<Primed | null>(null)
  const [lower, setLower] = useState<LowerPrimed | null>(null)
  // 云图画不出、需要先同步行业板块时（首次初始化），中栏写清缺什么并给“同步”按钮，而不是空白骨架。
  const [cloudFix, setCloudFix] = useState<CloudFix | null>(null)
  const retryCloud = useCallback(() => api.marketCloudTop(COMPACT_TOP).then((c) => {
    const fix = cloudFixOf(c)
    if (!fix) queryCache.set(cloudCompactKey(), c)
    setCloudFix(fix)
  }, () => {}), [])
  const [todoTab, setTodoTab] = useState<TodoTabKey>('news')
  const coreFix = useCoreSyncFix()
  const toast = useToast()
  const mydayTimer = useRef<number | undefined>(undefined)
  // 涨跌榜与盘中异动可在设置里隐藏（模块键 tdxTopBoard / tdxUnusual，默认显示）。
  const { modules } = useUIModules()
  // 数据健康：与顶栏状态胶囊、数据横幅同一份共享缓存（外壳已在取，bundle 回来时直接填入）。
  const health = useQuery<DataHealth>(QUERY_KEYS.dataHealth, fetchDataHealth, { staleMs: 60_000 }).data
  const { installed: hasUS, summary: overnight } = useOvernightUS()

  const loadStatus = useCallback(() => api.marketStatus().then(setStatus, () => {}), [])
  const loadMarket = useCallback(() => api.homeMarket().then((m) => { setMarket(m); setMarketFailed(false) }, () => setMarketFailed(true)), [])
  const mineSeq = useRef(0)
  const loadMyDay = useCallback(() => {
    const seq = ++mineSeq.current
    return api.homeMyDay().then((d) => {
      if (seq === mineSeq.current) { setMyDay(d); setMyDayError('') }
    }, (e) => { if (seq === mineSeq.current) setMyDayError(errText(e)) })
  }, [])
  useEffect(() => {
    const refresh = () => { void loadMyDay() }
    window.addEventListener(WATCH_ADDED_EVENT, refresh)
    return () => window.removeEventListener(WATCH_ADDED_EVENT, refresh)
  }, [loadMyDay])
  // 仓位卡只用近 60 个交易日（研究页的估值走势照常取全量）。
  const loadOverview = useCallback(() => api.overviewRecent(60).then((d) => { setOverview(d); publishOverview(d); setOverviewError('') }, (e) => setOverviewError(errText(e))), [publishOverview])
  // 仓位建议的依据：首页在用的那条策略，和策略库同一份数据。404 是首页参数没有对应的策略，不写依据。
  const loadStrategy = useCallback(() => strategyApi.home().then((item) => setHomeStrategy({ status: 'ok', item }),
    (e) => setHomeStrategy((s) => (e instanceof ApiError && e.status === 404 ? { status: 'missing' } : { ...s, status: 'failed' }))), [])
  const reloadAll = useCallback(() => {
    void loadMarket()
    void loadMyDay()
    void loadOverview()
    void loadStrategy()
    queryCache.invalidate(QUERY_KEYS.dataHealth)
  }, [loadMarket, loadMyDay, loadOverview, loadStrategy])

  // 旧首页的 tab 书签（#/today?tab=brief 等）现在在研究区“估值与温度计”。
  useEffect(() => {
    const query = new URLSearchParams(location.hash.split('?')[1] ?? '')
    if (['market', 'trend', 'brief', 'model'].includes(query.get('tab') ?? '')) location.replace(pageHref('valuation', Object.fromEntries(query)))
  }, [])

  // 首屏：一个请求取齐；哪一项失败就单独再取那一项（不拖垮整页）。bundle 整个失败时退回逐项请求。
  useEffect(() => {
    const ctrl = new AbortController()
    let alive = true
    const seq = mineSeq.current
    api.homeBundle(ctrl.signal).then((b) => {
      if (!alive) return
      const it = b.items ?? {}
      const st = bundleData(it.status)
      if (st) setStatus(st)
      else void loadStatus()
      const mk = bundleData(it.market)
      if (mk) setMarket(mk)
      else void loadMarket()
      const md = bundleData(it.myday)
      if (seq === mineSeq.current) {
        if (md) { setMyDay(md); setMyDayError('') } else void loadMyDay()
      }
      const ov = bundleData(it.overview)
      if (ov) { setOverview(ov); publishOverview(ov); setOverviewError('') } else void loadOverview()
      const sg = bundleData(it.strategy)
      if (sg) setHomeStrategy({ status: 'ok', item: sg })
      else if (it.strategy?.status === 404) setHomeStrategy({ status: 'missing' })
      else void loadStrategy()
      const hl = bundleData(it.health)
      if (hl) queryCache.set(QUERY_KEYS.dataHealth, hl)
      // 云图小图与云图页共用同一个缓存 key（同一接口、同一参数的完整数据），挂载时不再取一次。
      const cloud = bundleData(it.cloud)
      if (cloud) queryCache.set(cloudCompactKey(), cloud)
      setCloudFix(cloudFixOf(cloud))
      setPrimed({ brief: bundleData(it.brief) ?? null })
    }, () => {
      if (!alive) return
      void loadStatus()
      reloadAll()
      setPrimed({ brief: null })
    })
    return () => { alive = false; ctrl.abort() }
  }, [loadStatus, loadMarket, loadMyDay, loadOverview, loadStrategy, reloadAll, publishOverview])
  useEffect(() => () => window.clearTimeout(mydayTimer.current), [])
  // 已登录才显示快照（bootstrap 确认）；会话过期时外壳直接回登录页，快照不露出来。
  useEffect(() => {
    if (!marketSnap) return
    let alive = true
    void startBootstrap().then((p) => { if (alive && p?.auth?.authenticated) setSnapAllowed(true) })
    return () => { alive = false }
  }, [marketSnap])
  // 有报价的市场带才存快照（还在扫描的占位不存），30 秒最多写一次。
  useEffect(() => {
    if (!market || !(market.indices ?? []).some((q) => q.price > 0)) return
    const now = Date.now()
    if (!shouldWriteMarketSnapshot(snapWrittenAt.current, now)) return
    snapWrittenAt.current = now
    saveMarketSnapshot(market, now)
  }, [market])
  // 任何后台同步结束（初始化阶段、修复、收盘同步）都刷新首页；云图原来缺行业板块时看看现在能不能画了。
  useJobFinished(({ kind }) => {
    reloadAll()
    if (['sync', 'sync-fast', 'backfill', 'breadth-backfill', 'gapfill'].includes(kind)) refreshOnboarding()
    if (cloudFix) void retryCloud()
  })
  // v9 L13-C：行业分类由后台单独同步，没有任务结束事件：缺的时候定时看，进度随之更新，取完自动换成云图。
  useVisibilityPoll(() => retryCloud(), cloudFix ? cloudFix.pollMs : null)
  useVisibilityPoll(() => loadStatus(), 60_000)
  // 仓位和依据只在同一版参数下一起显示。对不上时两样都立刻重取一次，还不行就每 30 秒再取；收盘同步后回测在后台重算，也这样等它算完。
  const basis = adviceBasis(overview?.paramsVersion, homeStrategy)
  const mismatch = overview && homeStrategy.item && homeStrategy.item.specVersion !== overview.paramsVersion ? `${overview.paramsVersion}|${homeStrategy.item.specVersion}` : ''
  useEffect(() => {
    if (!mismatch) return
    void loadOverview()
    void loadStrategy()
  }, [mismatch, loadOverview, loadStrategy])
  useVisibilityPoll(() => {
    if (mismatch) void loadOverview()
    return loadStrategy()
  }, basis.retry || homeStrategy.item?.pending ? 30_000 : null)

  const live = !!status?.live || status?.phase === 'auction' || status?.phase === 'preopen'
  // 推送：指数 3 秒一跳、每轮全市场扫描后的家数；断线时每 12 秒兜底拉一次。
  useLiveStream<HomeEvents>('home', {
    home_indices: (ev) => setMarket((m) => (m ? { ...m, indices: ev.indices, indicesAsOf: ev.asOf, indicesError: ev.error } : m)),
    home_breadth: (ev) => setMarket((m) => (m ? { ...m, ...ev, sufficient: true, reason: undefined, stale: false, staleReason: undefined, restored: false, snapshotLabel: undefined, note: undefined } : m)),
  }, async () => { await loadMarket(); return {} })
  useLiveStream<MyDayEvents>('myday', {
    myday_quotes: (ev) => {
      setMyDay((d) => (d ? applyQuotes(d, ev.items ?? []) : d))
      const ttl = (live ? 15_000 : 75_000) - (Date.now() - Date.parse(ev.asOf))
      window.clearTimeout(speedTimer.current)
      if (!(ttl > 0)) { setFrame(null); return }
      setFrame((f) => speedFrame(f, minutes, ev.items ?? [], ev.asOf))
      speedTimer.current = window.setTimeout(() => setFrame(null), Math.min(ttl, 75_000))
    },
    myday_changed: () => {
      window.clearTimeout(mydayTimer.current)
      mydayTimer.current = window.setTimeout(() => { void loadMyDay() }, 800)
    },
  }, async () => { await loadMyDay(); return {} }, { onReconnect: () => setFrame(null) })
  // 首轮推送可能早于 bundle 返回。只在尚未拿到本次启动的行情时兜底，失败原因也能及时显示。
  useVisibilityPoll(() => loadMarket(), market && (!market.sufficient || market.restored) ? 10_000 : null)

  const fixDomain = useCallback(async (domain: DataHealthDomain) => {
    setFixing(domain.domain)
    try {
      toast.success(await startHealthFix(domain))
      if (domain.domain === 'boards.industry') void retryCloud() // 马上换成同步进度
    } catch (e) {
      toast.error(errText(e))
    } finally {
      setFixing('')
    }
  }, [toast, retryCloud])
  const fixByKey = useCallback((key: string) => {
    const domain = health?.domains.find((d) => d.domain === key)
    if (domain) void fixDomain(domain)
    else location.hash = pageHref('data')
  }, [health, fixDomain])

  // 右栏：首屏数据回来之后用 /api/home/bundle?part=lower 一次取齐（右栏在首屏，默认标签就是重要资讯）；失败时各标签自己取。
  const ready = primed !== null
  useEffect(() => {
    if (!ready) return
    const ctrl = new AbortController()
    let alive = true
    api.homeBundleLower(ctrl.signal).then((b) => {
      if (alive) setLower({ unusual: bundleData(b.items?.unusual), watch: bundleData(b.items?.watchworthy), news: bundleData(b.items?.news), situations: bundleData(b.items?.situations) })
    }, () => { if (alive) setLower({}) })
    return () => { alive = false; ctrl.abort() }
  }, [ready])

  // 装了专题数据插件且同步成功时，“涨停连板”替换“盘中异动”；否则照旧（不出现提供方名称、空表或 0）。
  const dropSituations = useCallback(() => setLower((l) => (l ? { ...l, situations: undefined } : l)), [])
  // 插件刚装好或服务刚启动、还没同步过（pending）时每 30 秒再取一次，同步好了就换成新标签；没装插件时不轮询。
  useVisibilityPoll(() => api.homeSituations().then((d) => setLower((l) => (l ? { ...l, situations: d } : l)), () => {}),
    lower?.situations?.pending && !situationsReady(lower.situations) ? 30_000 : null)
  const { data: init, error: initError } = useInitQuery(health?.initializing)
  const settled = useRef<string | null>(null)
  useEffect(() => {
    if (!init) return
    const signature = initSettledSignature(init)
    if (settled.current !== null && signature !== settled.current) {
      reloadAll()
      refreshOnboarding()
    }
    settled.current = signature
  }, [init, reloadAll])
  const phase = todayPhase(status, init ? init.state === 'running' : !!health?.initializing)
  const today = status?.date ?? ''
  // 保持打开时跨过日线定稿时间，也要重新核对预备截面。沿用市场时钟，不另开轮询。
  const cutoff = today + (status?.now && status.now.slice(11, 16) >= '15:30' ? ':close' : '')
  const lastCutoff = useRef('')
  useEffect(() => {
    if (lastCutoff.current && cutoff && cutoff !== lastCutoff.current) refreshOnboarding()
    lastCutoff.current = cutoff
  }, [cutoff])
  const suggested = overview?.position ? overview.position.weight : null
  const events = useMemo(() => weekEvents(myday?.rows ?? [], today), [myday, today])
  const conclusion = market?.stale ? '' : marketConclusion(market)
  const note = [market?.note ? `${market.note}。` : '', PHASE_NOTE[phase] ?? ''].filter(Boolean).join(' ')
  const hasSituations = situationsReady(lower?.situations)
  const tabs = todoTabs({ situations: hasSituations, unusual: modules?.tdxUnusual !== false, phase })
  // v7 W1：右栏页签由页面记，市场带上点“涨停 n”时切到“涨停连板”（或“盘中异动”）并把它滚进视口。
  const openLimit = tabs.some((t) => t.key === 'limit') ? () => {
    setTodoTab('limit')
    requestAnimationFrame(() => {
      const tab = document.getElementById('today-tab-limit')
      tab?.scrollIntoView({ block: 'nearest' })
      tab?.focus({ preventScroll: true })
    })
  } : undefined
  const renderTab = (key: TodoTabKey) => {
    if (!lower) return <LoadingState rows={3} label="正在加载…" className="px-3 py-3" />
    switch (key) {
      case 'news': return <TodayNews initial={lower.news} />
      case 'watch': return <WatchList initial={lower.watch} />
      case 'limit': return hasSituations
        ? <SituationsList initial={lower.situations!} live={live} onUnavailable={dropSituations} />
        : <UnusualList live={live} initial={lower.unusual} />
      case 'brief': return <div className="p-3" data-ux-block="brief"><ResearchBrief /></div>
    }
  }
  return (
    <div className="page today-page" data-phase={phase}>
      <h1 className="sr-only">今日</h1>
      {init && showInitProgress(!!health?.initializing, init)
        ? <InitProgress variant={overview?.last ? 'compact' : 'full'} status={init} />
        : (init || initError) ? <DataBanner className="today-banner" /> : null}
      <MarketStrip data={market ?? (snapAllowed && marketSnap ? marketSnap.market : null)} today={today}
        snapshot={!market && snapAllowed && marketSnap ? snapshotLabel(marketSnap.at, marketFailed) : undefined} onLimit={openLimit} />
      <div className={`today-lines ${hasUS ? 'has-us' : ''}`}>
        <TodayBrief holdings={myday?.holdings} initial={primed ? primed.brief : undefined} phaseTitle={briefPhaseTitle(status, phase)} fallback={conclusion} note={note || undefined} market={market} today={today} />
        {hasUS && <OvernightUSLine data={overnight} />}
      </div>
      <div className="today-cols">
        <MyDayPanel data={myday} error={mydayError} onRetry={() => void loadMyDay()} suggested={suggested} today={today}
          minutes={minutes} onWindow={selectWindow} frame={connected && frame?.day === today ? frame : null} />
        <div className="today-col today-market">
          {primed && cloudFix ? (
            <Panel title="行业云图" helpKey="cloud-compact" data-ux-block="cloud-compact" className="today-cloud"
              actions={<a className="text-xs text-[var(--accent)]" href={pageHref('cloud')}>全屏云图 →</a>}>
              <MissingBlock className="m-3" reason={cloudFix.text}
                action={cloudFix.canSync ? { label: fixing === 'boards.industry' ? '正在开始…' : '立即同步', onClick: () => fixByKey('boards.industry'), disabled: !!fixing } : null} />
            </Panel>
          ) : primed ? <CloudMapCompact className="today-cloud" />
            : <section className="panel today-cloud" aria-label="行业云图" aria-busy="true"><LoadingState rows={4} label="正在加载行业云图…" className="p-3" /></section>}
          {modules?.tdxTopBoard !== false && lower && <RankPanel market={market} live={live} />}
        </div>
        <div className="today-col today-todo">
          <ProposalTodo items={myday?.proposals ?? []} onChanged={() => void loadMyDay()} />
          <PositionPanel data={overview} error={overviewError} strategy={basis.item} strategyNote={basis.note} onFix={() => { void coreFix.start().then(() => queryCache.invalidate(QUERY_KEYS.dataHealth)) }} fixBusy={coreFix.busy} fixMessage={coreFix.message} />
          <WeekEventsBlock events={events} />
          <TodoTabs tabs={tabs} render={renderTab} picked={todoTab} onPick={setTodoTab} />
        </div>
      </div>
      {/* 合规与授权（常驻白名单，每页一次）：一句声明，完整说明在悬停里；隔夜美股在时再写它的授权说明（来自接口）。 */}
      <p className="disclaimer">
        <span title="指标只客观反映市场在历史中的冷热与估值位置，候选与战绩都是历史统计，不构成买卖建议。">不构成投资建议</span>
        {overnight && <span title={overnight.dataNote ? `美股插件说明：${overnight.dataNote}` : '免费公开源，非交易所授权'}> · 美股{overnight.dataLicense ?? '非交易所授权数据'}</span>}
      </p>
    </div>
  )
}
