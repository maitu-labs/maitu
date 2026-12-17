import { useCallback, useContext, useEffect, useRef, useState } from 'react'
import { api, type NewsItem } from '../../api'
import type { AIInsight, DataHealth, DataHealthDomain, HomeBreadthEvent, HomeIndicesEvent, HomeMarket, MarketStatus, MyDay, MyDayQuote, Overview, Situations, TdxTopBoardResp, TdxUnusualResp, TrackRecord, Watchworthy } from '../../api/types'
import { queryCache } from '../../hooks/useQuery'
import { useJobFinished } from '../../hooks/useJobFinished'
import { useLiveStream } from '../../hooks/useLiveStream'
import { useUIModules } from '../../hooks/useUIModules'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { InitProgress } from '../../InitProgress'
import { OverviewDataContext } from '../../overviewContext'
import { pageHref } from '../../navigationModel'
import { ImportantNewsRail } from '../news/ImportantNewsRail'
import { CloudMapCompact } from '../cloud/CloudCompact'
import { cloudCompactKey, COMPACT_TOP } from '../cloud/cloudModel'
import ResearchBrief from '../../ResearchBrief'
import { useCoreSyncFix } from '../../useCoreSyncFix'
import { useToast } from '../../ui/Feedback'
import { DATA_HEALTH_EVENT, startHealthFix } from '../../ui/HealthDot'
import { HelpTip } from '../../ui/HelpTip'
import { InsufficientState, LoadingState } from '../../ui/StateViews'
import { RankPanel, UnusualPanel, WatchworthyPanel, WeekEventsPanel } from './LowerPanels'
import { MarketStrip } from './MarketStrip'
import { MyDayPanel } from './MyDayPanel'
import { OvernightUSCard } from './OvernightUSCard'
import { SituationsPanel } from './SituationsPanel'
import { situationsReady } from './situationsModel'
import { DataStatusPanel, PositionPanel } from './PositionPanel'
import { TodayBrief } from './TodayBrief'
import { applyQuotes, bundleData, marketConclusion, PHASE_TITLE, todayPhase } from './todayModel'
import { useNearViewport } from './useNearViewport'
import { startBootstrap } from '../../api/bootstrap'
import { readMarketSnapshot, saveMarketSnapshot, shouldWriteMarketSnapshot, snapshotLabel } from '../../shellSnapshot'
import './today.css'

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

type HomeEvents = { home_indices: HomeIndicesEvent; home_breadth: HomeBreadthEvent }
type MyDayEvents = { myday_quotes: { items: MyDayQuote[]; asOf: string }; myday_changed: { at: string } }

/** 时段说明：只在需要提醒的时段显示（初始化、午休、休市）；盘前、盘中、盘后由“今日一句话”自己说清。 */
const PHASE_NOTE: Record<string, string> = {
  init: '首次初始化中：已完成的部分会立刻解锁，其余区块显示进度。',
  lunch: '午间休市：数字停在 11:30，13:00 继续更新。',
  holiday: '今天休市：数据是最近一个交易日的收盘。',
}

/** 首屏 bundle 取到的、只在挂载时用一次的数据（之后各面板自己刷新）。 */
type Primed = { brief?: AIInsight | null; track?: TrackRecord }
/** 第三行 bundle（?part=lower）取到的首屏数据。 */
type LowerPrimed = { rank?: TdxTopBoardResp; unusual?: TdxUnusualResp; watch?: Watchworthy; news?: NewsItem[]; situations?: Situations }

/**
 * V8 首页“今日”（方案第 7 节）+ v4 P8（方案 7.2）：一进来就知道今天市场怎么样、我的股票有没有事、该加仓还是减仓（这个建议靠不靠谱）、
 * 还有哪些值得看、哪些数据不对。每个面板第一行是一句结论；数据不足时写缺什么、怎么补，不用 0 和“—”冒充。
 * v4：首屏一个请求（/api/home/bundle）取齐市场带、今日一句话、我的今天、云图小图、仓位与战绩、数据状态；
 * 第三行（涨跌榜、异动、值得关注、重要资讯）进入视口后再一个请求取齐；本周事件、今日复盘进入视口时各自加载。
 */
export default function TodayPage() {
  const { setData: publishOverview } = useContext(OverviewDataContext)
  const [status, setStatus] = useState<MarketStatus | null>(null)
  const [market, setMarket] = useState<HomeMarket | null>(null)
  // v4 P16 首屏快照：上一次成功的市场带先显示（标“上次的数据（x 分钟前）· 更新中”），只在确认已登录后显示；
  // 它不进 market 状态（推送只合并到新数据上，时段与“实时”也只看新数据），新数据一到就不再显示。
  const [marketSnap] = useState(() => readMarketSnapshot<HomeMarket>())
  const [snapAllowed, setSnapAllowed] = useState(false)
  const [marketFailed, setMarketFailed] = useState(false)
  const snapWrittenAt = useRef(0)
  const [myday, setMyDay] = useState<MyDay | null>(null)
  const [mydayError, setMyDayError] = useState('')
  const [overview, setOverview] = useState<Overview>()
  const [overviewError, setOverviewError] = useState('')
  const [health, setHealth] = useState<DataHealth | null>(null)
  const [healthError, setHealthError] = useState('')
  const [fixing, setFixing] = useState('')
  const [primed, setPrimed] = useState<Primed | null>(null)
  const [lower, setLower] = useState<LowerPrimed | null>(null)
  // 云图画不出、需要先同步行业板块时（首次初始化），首页写清缺什么并给“同步”按钮，而不是空白骨架。
  const [cloudFix, setCloudFix] = useState('')
  const coreFix = useCoreSyncFix()
  const toast = useToast()
  const mydayTimer = useRef<number | undefined>(undefined)
  const r3 = useRef<HTMLDivElement>(null)
  const r4 = useRef<HTMLDivElement>(null)
  // 涨跌榜与盘中异动可在设置里隐藏（模块键 tdxTopBoard / tdxUnusual，默认显示）。
  const { modules } = useUIModules()

  const loadStatus = useCallback(() => api.marketStatus().then(setStatus, () => {}), [])
  const loadMarket = useCallback(() => api.homeMarket().then((m) => { setMarket(m); setMarketFailed(false) }, () => setMarketFailed(true)), [])
  const loadMyDay = useCallback(() => api.homeMyDay().then((d) => { setMyDay(d); setMyDayError('') }, (e) => setMyDayError(errText(e))), [])
  // 仓位卡只画近 60 个交易日的股债利差（研究页的估值走势照常取全量）。
  const loadOverview = useCallback(() => api.overviewRecent(60).then((d) => { setOverview(d); publishOverview(d); setOverviewError('') }, (e) => setOverviewError(errText(e))), [publishOverview])
  const loadHealth = useCallback(() => api.dataHealth().then((d) => { setHealth(d); setHealthError('') }, (e) => setHealthError(errText(e))), [])
  const reloadAll = useCallback(() => {
    void loadMarket()
    void loadMyDay()
    void loadOverview()
    void loadHealth()
  }, [loadMarket, loadMyDay, loadOverview, loadHealth])

  // 旧首页的 tab 书签（#/today?tab=brief 等）现在在研究区“估值与温度计”。
  useEffect(() => {
    const query = new URLSearchParams(location.hash.split('?')[1] ?? '')
    if (['market', 'trend', 'brief', 'model'].includes(query.get('tab') ?? '')) location.replace(pageHref('valuation', Object.fromEntries(query)))
  }, [])

  // 首屏：一个请求取齐；哪一项失败就单独再取那一项（不拖垮整页）。bundle 整个失败时退回逐项请求。
  useEffect(() => {
    const ctrl = new AbortController()
    let alive = true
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
      if (md) { setMyDay(md); setMyDayError('') } else void loadMyDay()
      const ov = bundleData(it.overview)
      if (ov) { setOverview(ov); publishOverview(ov); setOverviewError('') } else void loadOverview()
      const hl = bundleData(it.health)
      if (hl) { setHealth(hl); setHealthError('') } else void loadHealth()
      // 云图小图与云图页共用同一个缓存 key（同一接口、同一参数的完整数据），挂载时不再取一次。
      const cloud = bundleData(it.cloud)
      if (cloud) queryCache.set(cloudCompactKey(), cloud)
      setCloudFix(cloud && !cloud.available && cloud.fix ? cloud.reason || '还没有同步通达信行业板块' : '')
      setPrimed({ brief: bundleData(it.brief) ?? null, track: bundleData(it.track) })
    }, () => {
      if (!alive) return
      void loadStatus()
      reloadAll()
      setPrimed({ brief: null })
    })
    return () => { alive = false; ctrl.abort() }
  }, [loadStatus, loadMarket, loadMyDay, loadOverview, loadHealth, reloadAll, publishOverview])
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
  useJobFinished(() => {
    reloadAll()
    if (cloudFix) {
      void api.marketCloudTop(COMPACT_TOP).then((c) => {
        if (c.available || !c.fix) { queryCache.set(cloudCompactKey(), c); setCloudFix('') }
      }, () => {})
    }
  })
  useEffect(() => {
    const onHealth = () => { void loadHealth() }
    window.addEventListener(DATA_HEALTH_EVENT, onHealth)
    return () => window.removeEventListener(DATA_HEALTH_EVENT, onHealth)
  }, [loadHealth])
  useVisibilityPoll(() => { void loadStatus(); void loadHealth() }, 60_000)

  const live = !!status?.live || status?.phase === 'auction' || status?.phase === 'preopen'
  // 推送：指数 3 秒一跳、每轮全市场扫描后的家数；断线时每 12 秒兜底拉一次。
  useLiveStream<HomeEvents>('home', {
    home_indices: (ev) => setMarket((m) => (m ? { ...m, indices: ev.indices, indicesAsOf: ev.asOf, indicesError: ev.error } : m)),
    home_breadth: (ev) => setMarket((m) => (m ? { ...m, ...ev, sufficient: true, reason: undefined, stale: false, note: undefined } : m)),
  }, async () => { await loadMarket(); return {} })
  useLiveStream<MyDayEvents>('myday', {
    myday_quotes: (ev) => setMyDay((d) => (d ? applyQuotes(d, ev.items ?? []) : d)),
    myday_changed: () => {
      window.clearTimeout(mydayTimer.current)
      mydayTimer.current = window.setTimeout(() => { void loadMyDay() }, 800)
    },
  }, async () => { await loadMyDay(); return {} })
  // 还没扫完全市场时每 10 秒看一次（推送到了会直接更新）。
  useVisibilityPoll(() => loadMarket(), market && !market.sufficient ? 10_000 : null)

  const fixDomain = useCallback(async (domain: DataHealthDomain) => {
    setFixing(domain.domain)
    try {
      toast.success(await startHealthFix(domain))
      void loadHealth()
    } catch (e) {
      toast.error(errText(e))
    } finally {
      setFixing('')
    }
  }, [toast, loadHealth])
  const fixByKey = useCallback((key: string) => {
    const domain = health?.domains.find((d) => d.domain === key)
    if (domain) void fixDomain(domain)
    else location.hash = pageHref('data')
  }, [health, fixDomain])

  // 第三行起：首屏数据回来之后、进入视口才加载。第三行（涨跌榜、异动、值得关注、重要资讯）用 /api/home/bundle?part=lower
  // 一次取齐，失败时各面板自己取；本周事件、今日复盘进入视口时各自加载。
  const showR3 = useNearViewport(r3, primed !== null, '0px')
  const showR4 = useNearViewport(r4, primed !== null, '0px')
  useEffect(() => {
    if (!showR3) return
    const ctrl = new AbortController()
    let alive = true
    api.homeBundleLower(ctrl.signal).then((b) => {
      if (alive) setLower({ rank: bundleData(b.items?.rank), unusual: bundleData(b.items?.unusual), watch: bundleData(b.items?.watchworthy), news: bundleData(b.items?.news), situations: bundleData(b.items?.situations) })
    }, () => { if (alive) setLower({}) })
    return () => { alive = false; ctrl.abort() }
  }, [showR3])

  // T2：装了专题数据插件且同步成功时，“今天哪些股票有情况”替换“盘中异动”；否则照旧（不出现提供方名称、空表或 0）。
  const dropSituations = useCallback(() => setLower((l) => (l ? { ...l, situations: undefined } : l)), [])
  // 插件刚装好或服务刚启动、还没同步过（pending）时每 30 秒再取一次，同步好了就换成新卡片；没装插件时不轮询。
  useVisibilityPoll(() => api.homeSituations().then((d) => setLower((l) => (l ? { ...l, situations: d } : l)), () => {}),
    lower?.situations?.pending && !situationsReady(lower.situations) ? 30_000 : null)
  const phase = todayPhase(status, !!health?.initializing)
  const today = status?.date ?? ''
  const suggested = overview?.position ? overview.position.weight : null
  const mineCodes = (myday?.rows ?? []).filter((r) => r.kind === 'stock').map((r) => r.code)
  const mineNames = Object.fromEntries((myday?.rows ?? []).map((r) => [r.code, r.name]))
  const conclusion = marketConclusion(market)
  const note = [market?.note ? `${market.note}。` : '', PHASE_NOTE[phase] ?? ''].filter(Boolean).join(' ')
  return (
    <div className="page today-page" data-phase={phase}>
      <h1 className="sr-only">今日</h1>
      {phase === 'init' && <InitProgress variant={overview?.last ? 'compact' : 'full'} onPhaseSettled={reloadAll} />}
      <MarketStrip data={market ?? (snapAllowed && marketSnap ? marketSnap.market : null)} today={today}
        snapshot={!market && snapAllowed && marketSnap ? snapshotLabel(marketSnap.at, marketFailed) : undefined} />
      <TodayBrief initial={primed ? primed.brief : undefined} phaseTitle={status ? PHASE_TITLE[phase] : '今日'} fallback={conclusion} note={note || undefined} />
      <OvernightUSCard />
      <div className="today-r2">
        <MyDayPanel data={myday} error={mydayError} onRetry={() => void loadMyDay()} suggested={suggested} today={today} />
        {primed && cloudFix ? <section className="panel today-cloud" aria-label="行业云图" data-ux-block="cloud-compact">
          <div className="panel-head border-b border-[var(--line)]">
            <h2 className="m-0 text-base font-semibold">行业云图</h2>
            <HelpTip helpKey="cloud-compact" label="行业云图" />
            <a className="ml-auto text-xs text-[var(--accent)]" href={pageHref('cloud')}>全屏云图 →</a>
          </div>
          <div className="p-3">
            <InsufficientState compact title="行业云图暂时画不出" missing={cloudFix}
              impact="看不到今天钱往哪些行业走、哪个行业拖累最大"
              remedy="同步通达信行业板块成分（后台进行，约 3 分钟），同步完自动画出"
              eta="约 3 分钟"
              action={{ label: fixing === 'boards.industry' ? '正在开始…' : '同步行业板块', onClick: () => fixByKey('boards.industry'), disabled: !!fixing }} />
          </div>
        </section>
          : primed ? <CloudMapCompact className="today-cloud" height={392} />
          : <section className="panel today-cloud" aria-label="行业云图" aria-busy="true"><LoadingState rows={4} label="正在加载行业云图…" className="p-3" /></section>}
        <div className="today-side">
          <PositionPanel data={overview} error={overviewError} track={primed?.track} onFix={() => { void coreFix.start().then(() => loadHealth()) }} fixBusy={coreFix.busy} fixMessage={coreFix.message} />
          <DataStatusPanel health={health} error={healthError} fixing={fixing} onFix={(d) => void fixDomain(d)} />
        </div>
      </div>
      <div className="today-r3" ref={r3}>
        {showR3 && lower ? <>
          {modules?.tdxTopBoard !== false && <RankPanel breadth={market?.sufficient ? market.breadth : undefined} live={live} initial={lower.rank} />}
          {modules?.tdxUnusual !== false && (situationsReady(lower.situations)
            ? <SituationsPanel initial={lower.situations} live={live} onUnavailable={dropSituations} />
            : <UnusualPanel live={live} initial={lower.unusual} />)}
          <WatchworthyPanel initial={lower.watch} />
          <ImportantNewsRail initial={lower.news} />
        </> : <>
          <section className="panel today-lazy" aria-hidden="true" />
          <section className="panel today-lazy" aria-hidden="true" />
          <section className="panel today-lazy" aria-hidden="true" />
          <section className="panel today-lazy" aria-hidden="true" />
        </>}
      </div>
      <div className="today-r4" ref={r4}>
        {showR4 && primed ? <>
          <WeekEventsPanel codes={mineCodes} names={mineNames} />
          <section className="panel" aria-label="今日复盘" data-ux-block="brief">
            <div className="panel-head border-b border-[var(--line)]">
              <h2 className="m-0 text-base font-semibold">今日复盘</h2>
              <HelpTip helpKey="brief" label="今日复盘" />
              {(phase === 'post' || phase === 'holiday') && <span className="muted text-xs">盘后投研简报</span>}
            </div>
            {(phase === 'post' || phase === 'holiday')
              ? <div className="p-3"><ResearchBrief /></div>
              : <p className="muted m-0 p-3 text-xs">收盘后（15:00 之后）这里显示今天的盘后投研简报；往日简报在<a href="#/research/valuation?tab=brief">估值与复盘</a>。</p>}
          </section>
        </> : <>
          <section className="panel today-lazy" aria-hidden="true" />
          <section className="panel today-lazy" aria-hidden="true" />
        </>}
      </div>
      <p className="disclaimer">指标只客观反映市场在历史中的冷热与估值位置，候选与战绩都是历史统计，不构成买卖建议。</p>
    </div>
  )
}
