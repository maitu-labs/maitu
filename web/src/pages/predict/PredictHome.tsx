import { lazy, Suspense, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { Activity, ChevronRight, FlaskConical, Layers, Radio, RefreshCw, Scale, Search, Star, Wallet, X } from 'lucide-react'
import { api, type PMAccountView, type PMEvent, type PMState } from '../../api'
import { EventRow, PanelFallback, eventHref, usd, when } from './predictShared'
import { bjDateTime, fmtNumber } from '../../fmt'
import { useLiveStream } from '../../hooks/useLiveStream'
import { useStreamStatus } from '../../hooks/streamHub'
import { PredictSetup, PredictSyncProblem } from './PredictSetup'
import { PM_FIRST_SYNC_REFRESH_MS, pmFirstSyncing, pmSyncProblem } from '../../predictSetupModel'
import { splitUpcoming } from './predictUpcoming'
import { simTotals } from './simTotals'
import { HelpTip } from '../../ui/HelpTip'
import { PageHeader } from '../../ui/PageHeader'

// P9-B4：各 Tab 的重量级面板按需懒加载。
const ShadowPanel = lazy(() => import('./PMSim').then((m) => ({ default: m.ShadowPanel })))
const SimPanel = lazy(() => import('./PMSim').then((m) => ({ default: m.SimPanel })))
const EvalPanel = lazy(() => import('./PMEval').then((m) => ({ default: m.EvalPanel })))
const ArbAndQueuePanel = lazy(() => import('./PMArbQueue').then((m) => ({ default: m.ArbAndQueuePanel })))

type ConfiguredPM = Extract<PMState, { configured: true }>
type PMTick = {
  pmShadow?: ConfiguredPM['shadow']
  pmBook?: Extract<ConfiguredPM['book'], { configured: true }>['status']
  pmSync?: ConfiguredPM['status']
  pendingProposals?: number
  arbPositive?: number
}
type HomeTab = 'markets' | 'lab'
/** v5 W5：“策略实验”标签里的 4 个折叠区（原来是 4 个平级标签，评审：和主人买卖 A 股关系弱，合成一个）。 */
type LabSection = 'shadow' | 'eval' | 'arb' | 'sim'
export default function Home() {
  const [state, setState] = useState<PMState | null>(null)
  const [simSummary, setSimSummary] = useState<{ accounts: PMAccountView[]; globalHalt: boolean } | null>(null)
  const sseLive = useStreamStatus() === 'connected'
  const [pendingProposals, setPendingProposals] = useState(0)
  const [arbPositive, setArbPositive] = useState(0)
  const [tab, setTab] = useState<HomeTab>('markets')
  // 默认全部折叠（公式、参数和日志都在里面），点开哪个才加载哪个面板。
  const [lab, setLab] = useState<Record<LabSection, boolean>>({ shadow: false, eval: false, arb: false, sim: false })
  const openLab = (section: LabSection) => { setTab('lab'); setLab((cur) => ({ ...cur, [section]: true })) }
  const [series, setSeries] = useState('')
  const [upcoming, setUpcoming] = useState<PMEvent[]>([])
  // v7-W2：未开始的场次默认只显示下一场，其余折成一行“还有 n 场未开始”（predictUpcoming.splitUpcoming）。
  const [showFuture, setShowFuture] = useState(false)
  const [recent, setRecent] = useState<PMEvent[]>([])
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<PMEvent[] | null>(null)
  const [error, setError] = useState('')
  const searchRef = useRef<HTMLDivElement>(null)
  const lastCompletedSync = useRef<string | undefined>(undefined)

  const load = useCallback(() => {
    api.pm().then((next) => {
      setState(next)
      api.pmSim().then(setSimSummary, () => setSimSummary(null))
    }, (e: Error) => setError(e.message))
  }, [])
  const refreshAccounts = useCallback((accounts: PMAccountView[]) => {
    setSimSummary(prev => prev && { ...prev, accounts })
  }, [])
  const [refreshTick, setRefreshTick] = useState(0)
  useEffect(() => {
    load()
  }, [load])

  // SSE 实时流（P9-B1：挂在全局 StreamHub 单连接的 pm 主题上）：持续更新影子策略、盘口状态、待批提案与正套利计数，无需手工刷新
  useLiveStream<{ tick: PMTick }>('pm', {
    tick: (d) => {
      if (!d || typeof d !== 'object') return
      if (typeof d.pendingProposals === 'number') setPendingProposals(d.pendingProposals)
      if (typeof d.arbPositive === 'number') setArbPositive(d.arbPositive)
      setState((cur) => {
        if (!cur || !cur.configured) return cur
        return {
          ...cur,
          status: d.pmSync ?? cur.status,
          shadow: d.pmShadow ?? cur.shadow,
          book: cur.book.configured && d.pmBook ? { ...cur.book, status: d.pmBook as typeof cur.book.status } : cur.book,
        }
      })
    },
  }, async () => ({}))
  useEffect(() => {
    if (state?.configured && !series && state.series.length) setSeries(state.series[0])
  }, [state, series])
  const running = state?.configured && state.status.running
  const lastRun = state?.configured ? state.status.lastRun : undefined
  useEffect(() => {
    if (running || !lastRun) return
    const previous = lastCompletedSync.current
    lastCompletedSync.current = lastRun
    if (sseLive && previous && previous !== lastRun) load()
  }, [lastRun, running, load, sseLive])
  const totalEvents = state?.configured ? state.stats.reduce((a, s) => a + s.events, 0) : 0
  const firstSyncing = pmFirstSyncing(state, totalEvents)
  useVisibilityPoll(load, running && !sseLive && !firstSyncing ? 3000 : null)
  // v4 P15：首次同步时事件按页落库，边同步边刷新统计与列表（一键启用后 1 分钟内就能看到事件），不等整轮结束。
  useVisibilityPoll(() => { load(); setRefreshTick((n) => n + 1) }, firstSyncing ? PM_FIRST_SYNC_REFRESH_MS : null)
  useEffect(() => {
    if (!series) return
    api.pmEvents(series, 'upcoming', 10).then(setUpcoming, (e: Error) => setError(e.message))
    api.pmEvents(series, 'closed', 40).then(setRecent, (e: Error) => setError(e.message))
  }, [series, lastRun, refreshTick])

  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      if (searchRef.current && !searchRef.current.contains(e.target as Node)) setHits(null)
    }
    document.addEventListener('mousedown', onClick)
    return () => document.removeEventListener('mousedown', onClick)
  }, [])

  const search = () => {
    if (!q.trim()) return setHits(null)
    api.pmSearch(q.trim()).then(setHits, (e: Error) => setError(e.message))
  }

  if (state && !state.configured) {
    return (
      <div className="page">
        <PageHeader title="Polymarket 预测市场" page="predict" />
        <PredictSetup state={state} onChanged={load} />
        {!!simSummary?.accounts.length && (
          <Suspense fallback={<PanelFallback />}>
            <SimPanel offlineAccounts={simSummary.accounts} />
          </Suspense>
        )}
      </div>
    )
  }

  const syncProblem = state?.configured ? pmSyncProblem(state, totalEvents) : null
  const totalClosed = state?.configured ? state.stats.reduce((a, s) => a + s.closed, 0) : 0
  const totals = simSummary && simTotals(simSummary.accounts)
  // 没有模拟账户（且没有熔断要提示）时，权益卡换成一行入口。
  const noSimAccount = !!simSummary && simSummary.accounts.length === 0 && !simSummary.globalHalt
  const book = state?.configured ? state.book : null
  const shadow = state?.configured ? state.shadow : null
  const activeEvals = (shadow?.evals ?? []).filter((e) => e.ok).length

  return (
    <div className="page">
      {/* 顶部标题（ⓘ 悬停一句、点击打开帮助抽屉，v5 D2d：不再有独立的“这页怎么用”按钮）+ 悬浮搜索 + 同步按钮 */}
      <PageHeader title="Polymarket 预测市场" page="predict" actions={
        <>
          <div ref={searchRef} className="relative w-64 sm:w-80">
            <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
            <input
              placeholder="搜事件（如 bitcoin、fed）回车…"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') search()
                if (e.key === 'Escape') setHits(null)
              }}
              className="h-8.5 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] pr-8 pl-9 text-sm text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:ring-2 focus:ring-[var(--accent-soft)] focus:outline-none"
            />
            {q && (
              <button
                type="button"
                onClick={() => {
                  setQ('')
                  setHits(null)
                }}
                className="absolute top-1/2 right-2.5 -translate-y-1/2 text-[var(--ink-3)] hover:text-[var(--ink)]"
                aria-label="清空"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
            {hits && (
              <ul className="absolute top-full right-0 left-0 z-30 mt-1.5 max-h-96 list-none overflow-y-auto rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-1.5 shadow-[var(--shadow-md)]">
                {hits.map((e) => (
                  <li key={e.id}>
                    <a
                      href={`#/markets/predict/${encodeURIComponent(e.slug)}`}
                      onClick={() => setHits(null)}
                      className="flex items-center justify-between gap-3 rounded-lg px-3 py-2 text-sm text-[var(--ink)] no-underline hover:bg-[var(--panel-2)]"
                    >
                      <span className="truncate font-medium">{e.title}</span>
                      <span className="mono shrink-0 text-xs text-[var(--ink-2)]">
                        24h {usd(e.volume24h)} · {when(e.end)}
                      </span>
                    </a>
                  </li>
                ))}
                {hits.length === 0 && <li className="py-6 text-center text-xs text-[var(--ink-2)]">没有找到进行中的事件</li>}
              </ul>
            )}
          </div>

          {state?.configured && (
            <button
              className="btn btn-primary"
              disabled={state.status.running}
              onClick={() => api.syncPM().then(load, (e: Error) => setError(e.message))}
            >
              <RefreshCw className={`h-3.5 w-3.5 ${state.status.running ? 'animate-spin' : ''}`} />
              {state.status.running ? '同步中…' : '立即同步'}
            </button>
          )}
        </>
      } />

      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}

      {syncProblem && state?.configured && <PredictSyncProblem problem={syncProblem} state={state} onChanged={load} />}

      {/* 顶部实时遥测条（4 卡）。还没有模拟账户时不画“$0.00 · 0 个模拟账户”的空卡（方案 4.4：没有意义的 0 计数卡删掉），
          改为卡片下方的一行入口。 */}
      {state?.configured && (
        <div className={`grid grid-cols-2 gap-3.5 ${noSimAccount ? 'xl:grid-cols-3' : 'xl:grid-cols-4'}`}>
          <div className="panel p-4">
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span>盘口采集</span>
              <span className="relative flex h-2 w-2">
                {book?.configured && book.status.running && (
                  <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-[var(--ok)] opacity-60" />
                )}
                <span
                  className={`relative inline-flex h-2 w-2 rounded-full ${
                    book?.configured && book.status.running ? 'bg-[var(--ok)]' : 'bg-[var(--ink-3)]'
                  }`}
                />
              </span>
            </div>
            <div className="mt-1.5 text-xl font-bold tracking-tight mono">
              {book?.configured ? `${book.stats.books.toLocaleString()}` : '未启用'}
              {book?.configured && <span className="ml-1 text-xs font-normal text-[var(--ink-2)]">快照</span>}
            </div>
            <div className="mt-1 text-xs text-[var(--ink-3)] mono">
              {book?.configured
                ? `每 ${book.status.every} · ${book.status.targets.length} 目标 · ${book.stats.spots.toLocaleString()} 现货${
                    book.status.wsEnabled ? (book.status.wsSpotOk && book.status.wsBookOk ? ' · WS在线' : ' · REST回退') : ''
                  }`
                : '高级功能：在配置文件里开启盘口采集后重启服务'}
            </div>
          </div>

          <button
            type="button"
            onClick={() => openLab('shadow')}
            className="panel p-4 text-left transition-colors hover:border-[var(--line-strong)]"
          >
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span>影子策略</span>
              <Radio className="h-3.5 w-3.5 text-[var(--accent)]" />
            </div>
            <div className="mt-1.5 text-xl font-bold tracking-tight mono">
              {shadow ? shadow.signals : 0}
              <span className="ml-1 text-xs font-normal text-[var(--ink-2)]">条信号</span>
            </div>
            <div className="mt-1 text-xs text-[var(--ink-3)] mono">
              {shadow ? `实时监控 ${activeEvals} 个盘口 · 阈值 ≥${fmtNumber(shadow.minEdge * 100,0)}¢` : '未启用'}
            </div>
          </button>

          {!noSimAccount && <button
            type="button"
            onClick={() => openLab('sim')}
            className="panel p-4 text-left transition-colors hover:border-[var(--line-strong)]"
          >
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span>模拟盘权益</span>
              {simSummary?.globalHalt ? (
                <span className="tag tag-bad">熔断中</span>
              ) : (
                <Wallet className="h-3.5 w-3.5 text-[var(--ink-3)]" />
              )}
            </div>
            <div className="mt-1.5 flex items-baseline gap-2">
              <span className="text-xl font-bold tracking-tight mono">{totals ? `$${fmtNumber(totals.equity,2)}` : simSummary ? '估值不全' : '—'}</span>
              {totals && simSummary && simSummary.accounts.length > 0 && (
                <span className={`text-xs font-medium mono ${totals.pnl >= 0 ? 'us-up' : 'us-down'}`}>
                  {totals.pnl >= 0 ? '+' : '−'}${fmtNumber(Math.abs(totals.pnl),2)}
                </span>
              )}
            </div>
            <div className="mt-1 text-xs text-[var(--ink-3)]">
              {simSummary ? `${simSummary.accounts.length} 个模拟账户 · 点击管理` : '加载中…'}
            </div>
          </button>}

          <div className="panel p-4">
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span>系列同步</span>
              <span className={`tag ${state.status.running ? 'tag-cold' : 'tag-ok'}`}>
                {state.status.running ? '同步中' : `每 ${state.status.every}`}
              </span>
            </div>
            <div className="mt-1.5 text-xl font-bold tracking-tight mono">
              {totalEvents.toLocaleString()}
              <span className="ml-1 text-xs font-normal text-[var(--ink-2)]">事件</span>
            </div>
            <div className="mt-1 text-xs text-[var(--ink-3)] mono">
              已结算 {totalClosed.toLocaleString()} · {state.stats.length} 个系列
            </div>
          </div>
        </div>
      )}
      {state?.configured && noSimAccount && (
        <button type="button" className="btn btn-ghost h-7 self-start px-2 text-xs" onClick={() => openLab('sim')} data-pm-sim-entry="">
          <Wallet className="h-3.5 w-3.5" aria-hidden />还没有 Polymarket 模拟账户 · 新建一个 →
        </button>
      )}

      {/* 3 个清晰工作区 Tab */}
      <div className="tabs-bar" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'markets'}
          className={`tab-btn ${tab === 'markets' ? 'on' : ''}`}
          onClick={() => setTab('markets')}
        >
          <Layers className="h-4 w-4" />
          市场与事件
          {state?.configured && <span className="tag tag-muted">{state.stats.length} 系列</span>}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'lab'}
          className={`tab-btn ${tab === 'lab' ? 'on' : ''}`}
          onClick={() => setTab('lab')}
          data-ux-block="predict-lab-tab"
        >
          <FlaskConical className="h-4 w-4" />
          策略实验
          {pendingProposals > 0 && <span className="tag tag-warn">{pendingProposals} 待批</span>}
          {arbPositive > 0 && <span className="tag tag-ok">{arbPositive} 套利</span>}
        </button>
        {sseLive && (
          <span className="ml-auto hidden items-center gap-1.5 px-2 text-[11px] font-medium text-[var(--ok)] sm:inline-flex" title="SSE 实时推送已连接（每 2.5s 自动刷新）">
            <span className="h-1.5 w-1.5 rounded-full bg-[var(--ok)]" />
            SSE 实时
          </span>
        )}
      </div>

      {/* Tab 1: 市场与事件 */}
      {state?.configured && tab === 'markets' && (
        <>
          {state.watched.length > 0 && (
            <section className="panel overflow-hidden">
              <div className="panel-head border-b border-[var(--line)]">
                <Star className="h-4 w-4 text-[var(--warn)]" />
                <strong>已关注事件</strong>
                <span className="tag tag-muted">{state.watched.length}</span>
              </div>
              <table className="table">
                <tbody>
                  {state.watched.map((e) => (
                    <tr
                      key={e.slug}
                      tabIndex={0}
                      onClick={() => {
                        location.hash = eventHref(e.slug)
                      }}
                      onKeyDown={(ev) => { if (ev.key === 'Enter') location.hash = eventHref(e.slug) }}
                    >
                      <td className="font-medium"><a href={`#/markets/predict/${encodeURIComponent(e.slug)}`} tabIndex={-1} className="text-[var(--ink)] no-underline hover:text-[var(--accent)] hover:underline" onClick={(ev) => ev.stopPropagation()}>{e.title}</a></td>
                      <td className="muted nowrap text-xs">{e.closed ? '已结束' : `截止 ${when(e.end)} 北京`}</td>
                      <td className="num mono text-xs">{e.volume ? usd(e.volume) : ''}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          )}

          {/* 涨跌盘系列统计表（点击任意行切换下方进行中/已结算事件列表） */}
          <section className="panel overflow-hidden" data-ux-block="predict-series" aria-label="涨跌盘系列">
            <div className="panel-head border-b border-[var(--line)]">
              <strong className="text-sm font-semibold">涨跌盘系列</strong>
              <HelpTip helpKey="predict-series" label="涨跌盘系列" />
              {state.status.lastRun && (
                <span className="mono ml-auto text-xs text-[var(--ink-3)]">
                  上次同步 {bjDateTime(state.status.lastRun)}
                </span>
              )}
            </div>

            <div className="table-scroll">
              <table className="table">
                <thead>
                  <tr>
                    <th className="nowrap">系列</th>
                    <th className="num nowrap">事件</th>
                    <th className="num nowrap">已结算</th>
                    <th className="num nowrap">Up 胜率</th>
                    <th className="num nowrap">含价格历史</th>
                    <th className="nowrap">已结算覆盖</th>
                  </tr>
                </thead>
                <tbody>
                  {state.stats.map((s) => (
                    <tr key={s.series} className={s.series === series ? 'selected' : ''} onClick={() => setSeries(s.series)}>
                      <td className="mono nowrap font-medium text-[var(--accent)]">
                        {s.series.replace('-up-or-down-', ' · ').toUpperCase()}
                      </td>
                      <td className="num mono nowrap">{s.events.toLocaleString()}</td>
                      <td className="num mono nowrap">{s.closed.toLocaleString()}</td>
                      <td className="num mono nowrap">{s.resolved ? `${fmtNumber((s.firstWins / s.resolved) * 100,1)}%` : '—'}</td>
                      <td className="num mono nowrap">{s.withHistory.toLocaleString()}</td>
                      <td className="mono small nowrap text-[var(--ink-2)]">
                        {when(s.first)} ~ {when(s.last)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {state.stats.length === 0 && (
              <div className="muted px-4 py-3 text-xs">{firstSyncing ? '正在做第一次同步：事件按页写入本地，几秒后这里就会出现系列统计。' : '本地还没有事件，等下一轮同步或点右上角“立即同步”。'}</div>
            )}
            {state.status.log.length > 0 && !syncProblem && (
              <details className="border-t border-[var(--line)] px-4 py-2 text-xs text-[var(--ink-3)]">
                <summary className="cursor-pointer">上次同步记录{state.status.errors > 0 ? `（${state.status.errors} 项失败，下一轮自动重试）` : ''}</summary>
                <pre className="log mt-2">{state.status.log.join('\n')}</pre>
              </details>
            )}
          </section>

          {series && (
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 lg:items-start">
              <section className="panel overflow-hidden" data-ux-block="predict-events" aria-label="进行中 / 即将开始">
                <div className="panel-head border-b border-[var(--line)]">
                  <strong>进行中 / 即将开始</strong>
                  <HelpTip helpKey="predict-events" label="进行中 / 即将开始" />
                  <span className="tag tag-ok">{upcoming.length}</span>
                  <span className="tag tag-muted mono ml-auto">{series.replace('-up-or-down-', ' ').toUpperCase()}</span>
                </div>
                <table className="table">
                  <thead>
                    <tr>
                      <th title="北京时间">计价区间（北京）</th>
                      <th>Up 价</th>
                      <th className="num">成交额</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(() => {
                      const { shown, folded } = splitUpcoming(upcoming, Date.now())
                      return <>
                        {(showFuture ? upcoming : shown).map((e) => <EventRow key={e.id} e={e} />)}
                        {folded.length > 0 && (
                          <tr>
                            <td colSpan={3} className="text-xs">
                              <button type="button" className="btn btn-ghost h-6 px-2 text-xs" aria-expanded={showFuture} onClick={() => setShowFuture((v) => !v)}>
                                {showFuture ? '收起未开始的场次' : `还有 ${folded.length} 场未开始`}
                                <ChevronRight className={`h-3.5 w-3.5 transition-transform ${showFuture ? '-rotate-90' : 'rotate-90'}`} aria-hidden="true" />
                              </button>
                            </td>
                          </tr>
                        )}
                      </>
                    })()}
                    {upcoming.length === 0 && (
                      <tr>
                        <td colSpan={3} className="muted">
                          {firstSyncing ? '正在同步，几秒后出现…' : '本地暂无，等下一轮同步。'}
                        </td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </section>

              <section className="panel overflow-hidden" data-ux-block="predict-recent" aria-label="最近结算">
                <div className="panel-head border-b border-[var(--line)]">
                  <strong>最近结算</strong>
                  <HelpTip helpKey="predict-recent" label="最近结算" />
                  <span className="tag tag-muted">{recent.length}</span>
                  <span className="tag tag-muted mono ml-auto">{series.replace('-up-or-down-', ' ').toUpperCase()}</span>
                </div>
                <div className="scroll-y">
                  <table className="table">
                    <thead>
                      <tr>
                        <th title="北京时间">计价区间（北京）</th>
                        <th>结果</th>
                        <th className="num">成交额</th>
                      </tr>
                    </thead>
                    <tbody>
                      {recent.map((e) => (
                        <EventRow key={e.id} e={e} />
                      ))}
                    </tbody>
                  </table>
                </div>
              </section>
            </div>
          )}
        </>
      )}

      {/* v5 W5：策略实验——影子策略、信号评估、套利审批、模拟盘合成一个标签，各自折叠，点开才加载（公式与参数默认收起）。 */}
      {state?.configured && tab === 'lab' && (
        <div className="grid gap-3" data-ux-block="predict-lab">
          {shadow && (
            <LabSection id="shadow" open={lab.shadow} onToggle={(v) => setLab((cur) => ({ ...cur, shadow: v }))} icon={<Activity className="h-4 w-4" />}
              title="影子策略监控" badge={<span className="tag tag-cold">{activeEvals} 进行中</span>}>
              <ShadowPanel s={shadow} />
            </LabSection>
          )}
          <LabSection id="eval" open={lab.eval} onToggle={(v) => setLab((cur) => ({ ...cur, eval: v }))} icon={<FlaskConical className="h-4 w-4" />} title="信号评估与回放">
            <EvalPanel seriesList={state.series} />
          </LabSection>
          <LabSection id="arb" open={lab.arb} onToggle={(v) => setLab((cur) => ({ ...cur, arb: v }))} icon={<Scale className="h-4 w-4" />} title="套利与人工审批"
            badge={<>{pendingProposals > 0 && <span className="tag tag-warn">{pendingProposals} 待批</span>}{arbPositive > 0 && <span className="tag tag-ok">{arbPositive} 套利</span>}</>}>
            <ArbAndQueuePanel accounts={simSummary?.accounts ?? []} />
          </LabSection>
          <LabSection id="sim" open={lab.sim} onToggle={(v) => setLab((cur) => ({ ...cur, sim: v }))} icon={<Wallet className="h-4 w-4" />} title="模拟盘与风控"
            badge={simSummary ? <span className="tag tag-muted">{simSummary.accounts.length} 个账户</span> : undefined}>
            <SimPanel onRefresh={refreshAccounts} />
          </LabSection>
        </div>
      )}
    </div>
  )
}




/** 策略实验里的一个折叠区：收起时只有一行标题，展开时才挂载（懒加载）里面的面板。 */
function LabSection({ id, open, onToggle, icon, title, badge, children }: {
  id: string; open: boolean; onToggle: (open: boolean) => void; icon: ReactNode; title: string; badge?: ReactNode; children: ReactNode
}) {
  return (
    <details className="panel overflow-hidden" open={open} onToggle={(e) => onToggle(e.currentTarget.open)} data-lab={id}>
      <summary className="flex cursor-pointer list-none items-center gap-2 px-4 py-3 text-sm font-semibold text-[var(--ink)] [&::-webkit-details-marker]:hidden">
        <ChevronRight className={`h-4 w-4 text-[var(--ink-3)] transition-transform ${open ? 'rotate-90' : ''}`} aria-hidden="true" />
        {icon}
        {title}
        {badge}
      </summary>
      {open && <div className="border-t border-[var(--line)] p-3"><Suspense fallback={<PanelFallback />}>{children}</Suspense></div>}
    </details>
  )
}
