import { fmtNumber } from '../../fmt'
import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Ban, BookmarkPlus, CandlestickChart, ChevronLeft, ChevronRight, Download, FlaskConical, History, RefreshCw, RotateCcw, SlidersHorizontal, Star, Wallet, X } from 'lucide-react'
import { api, ApiError, type ScreenerPreset, type ScreenerResp, type ScreenerRow, type BoardWithCount } from '../../api'
import { useConfirm, useToast } from '../../ui/Feedback'
import { useCurrentJob } from '../../hooks/jobStatus'
import { marketWait } from '../../insufficientCopy'
import { useJobFinished } from '../../hooks/useJobFinished'
import { SetAlertButton } from '../../PriceAlerts'
import ScreenerFactors, { DEFAULT_FACTOR_WEIGHTS, FACTORS } from './ScreenerFactors'
import { multiFactorHref, prefillFromScreener } from '../../multiFactor'
import DataTable, { type DataColumn } from '../../ui/DataTable'
import { EmptyState, InsufficientState, LoadingState, type InsufficientStateProps } from '../../ui/StateViews'
import { useFullMarketBackfill } from '../../useFullMarketBackfill'
import { useValuationFill } from './useValuationFill'
import { currentResult, priceDigits, screenerEmptyKind, screenerPoolTooThin } from './screenerPool'
import { SCREENER_DEFAULT_TOP_N, SCREENER_INIT, readScreenerSession, writeScreenerSession, type ScreenerFilter } from '../../screenerFilters'
import { DATA_NEED_TEXT, FUNDAMENTALS_SYNC, PRESETS, VALUATION_FILL, dataGaps, findPreset, historyPendingText, type DataGap } from '../../screenerPresets'
import { useInitStatus } from '../../hooks/useInitStatus'
import { formatDuration, initHistoryPending } from '../../initModel'
import { SecName } from '../../ui/SecName'
import { secLabel } from '../../ui/secNameModel'
import { TrackRecordChip } from '../../ui/TrackRecordChip'
import { pageHref, resolveHash } from '../../navigationModel'
import { replaceHashQuery } from '../../hashRoute'
import { glossary } from '../../glossary'
import { HelpTip } from '../../ui/HelpTip'
import { PageHeader } from '../../ui/PageHeader'
import { DateField } from '../../ui/TimeDateField'
import { Term } from '../../ui/Term'
import NLQuery from '../../screener/NLQuery'
import ConditionBacktest from '../../screener/ConditionBacktest'
import '../../screener/screener.css'
import { CONDITION_GROUPS, conditionChips, filterFromParams, groupCounts, marketLabel, MARKETS, MAX_EXCLUDE, removeChip, splitList, type ConditionGroup } from '../../screener/nlModel'
import { SCREENER_TABLE_KEY, closeColumnLabel, neededColumns, neededKey, plainKey, rowNeedsQuote, sectionDay, seedScreenerHidden, type PriceMode } from '../../screener/liveModel'
import { LiveBasis, LiveChange, LiveGate, LivePrice, useScreenerLiveFeed } from '../../screener/LiveQuote'

type FilterState = ScreenerFilter

const INIT: FilterState = SCREENER_INIT

/** 条件或排序用到价格、当日涨跌：这两项盘中按实时价筛，口径句要写明时间。 */
const pricedBy = (f: FilterState) => Boolean(f.priceMin || f.priceMax || f.chgMin || f.chgMax || ['price', 'close', 'chg'].includes(f.sort))

/** 因子研究已移到研究区（V13，方案 2.6）。 */
const FACTOR_RESEARCH_HREF = pageHref('factors')

const HIST_DATES = [
  { date: '', label: '最新实时截面' },
  { date: '2024-09-18', label: '2024-09-18 行情启动前' },
  { date: '2024-02-05', label: '2024-02-05 情绪冰点日' },
  { date: '2022-10-31', label: '2022-10-31 历史低谷' },
]

const reportCalendar = new Intl.DateTimeFormat('en-US', { timeZone: 'Asia/Shanghai', year: 'numeric', month: 'numeric' })

function endedReportQuarters(now: Date) {
  const parts = reportCalendar.formatToParts(now)
  const year = Number(parts.find((p) => p.type === 'year')?.value)
  const month = Number(parts.find((p) => p.type === 'month')?.value)
  const quarterStartMonth = Math.floor((month - 1) / 3) * 3
  return Array.from({ length: 24 }, (_, i) => new Date(Date.UTC(year, quarterStartMonth - 3 * i, 0)).toISOString().slice(0, 10))
}

const inputCls =
  'h-8.5 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2.5 text-xs mono text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:ring-2 focus:ring-[var(--accent-soft)] focus:outline-none'

const fmtPct = (v: number | null | undefined) =>
  v == null ? '—' : <span className={v > 0 ? 'up' : v < 0 ? 'down' : ''}>{`${v > 0 ? '+' : ''}${fmtNumber(v * 100,1)}%`}</span>

function ValPctCell({ value, factor = false, lacking }: { value: number | null; factor?: boolean; lacking?: string }) {
  if (value === null) return lacking ? <span className="muted text-xs" title={lacking}>历史不足</span> : <span className="muted">—</span>
  const color = factor ? 'var(--accent)' : value <= 25 ? 'var(--t-cold-2)' : value >= 75 ? 'var(--t-hot-2)' : 'var(--ink-2)'
  return (
    <div className="ml-auto flex w-14 flex-col items-end gap-0.5">
      <span className="mono text-xs font-medium" style={{ color }}>
        {fmtNumber(value,0)}{!factor && '%'}
      </span>
      <div className="h-1 w-full overflow-hidden rounded-full bg-[var(--bg-subtle)]">
        <div className="h-full rounded-full" style={{ width: `${Math.min(100, Math.max(0, value))}%`, background: color }} />
      </div>
    </div>
  )
}

/** 地址参数里的选股条件；不是选股页、没带条件时为 null。 */
function linkedFilter(): FilterState | null {
  const { page, query } = resolveHash(location.hash)
  return page === 'screener' && query ? filterFromParams(Object.fromEntries(new URLSearchParams(query))) : null
}

export default function Screener() {
  // WP-8 U10：条件、选中的方案与 TopN 存在 sessionStorage，切页或刷新后恢复，“重置条件”回到默认。
  // v9：从问 AI 或别处带条件进来（#/screener?priceMin=3.5&…）时以地址里的条件为准。
  const [restored] = useState(() => {
    const linked = linkedFilter()
    return linked ? { ...readScreenerSession(), filter: linked, preset: '' } : readScreenerSession()
  })
  // v7 W4（方案 5.5）：默认列收窄到 1440 宽不横滚；第一次用 v7 的表格时写入默认隐藏列（在 DataTable 读偏好之前）。
  useState(() => seedScreenerHidden((k) => localStorage.getItem(k), (k, v) => localStorage.setItem(k, v)))
  // 是否交易时段：由 LiveGate 在状态切换时告诉本页（市场状态的时钟每秒走，不让整页跟着重绘）。
  // v9 L13-A：收盘后到零点是 close，价格列写今天的收盘价、保留“今日涨跌”，不退回上一个收盘日。
  const [price, setPrice] = useState<{ mode: PriceMode; today: string }>({ mode: '', today: '' })
  const onPriceMode = useCallback((mode: PriceMode, today: string) => setPrice({ mode, today }), [])
  const live = price.mode === 'live'
  const [f, setF] = useState<FilterState>(restored.filter)
  const [activePreset, setActivePreset] = useState<string>(restored.preset)
  const [customPresets, setCustomPresets] = useState<ScreenerPreset[]>([])
  const [savingOpen, setSavingOpen] = useState(false)
  const [presetName, setPresetName] = useState('')
  const [result, setData] = useState<(ScreenerResp & { filters: FilterState }) | null>(null)
  const data = currentResult(result, f)
  const [busy, setBusy] = useState(false)
  const [fundamentalBusy, setFundamentalBusy] = useState(false)
  const [fundamentalFrom, setFundamentalFrom] = useState('')
  const reportQuarters = endedReportQuarters(new Date())
  const reportFrom = reportQuarters.includes(fundamentalFrom) ? fundamentalFrom : ''
  const [error, setError] = useState('')
  const currentJob = useCurrentJob()
  const backfill = useFullMarketBackfill()
  const valuationFill = useValuationFill()
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(25)
  const [topN, setTopN] = useState(restored.topN)
  useEffect(() => { writeScreenerSession({ filter: f, preset: activePreset, topN }) }, [f, activePreset, topN])
  const [applyingTop, setApplyingTop] = useState(false)
  const [boards, setBoards] = useState<BoardWithCount[]>([])
  useEffect(() => {
    api.boards().then((r) => setBoards(r.items), () => setBoards([]))
  }, [])
  const industries = useMemo(() => boards.filter((b) => b.kind === 'industry'), [boards])
  const concepts = useMemo(() => boards.filter((b) => b.kind === 'concept'), [boards])
  // 板块代码 → 名称（条件片显示名称；一句话选股可能选中一级、三级行业，它们走“板块”参数）。
  const [nlBoardNames, setNLBoardNames] = useState<Record<string, string>>({})
  const boardNames = useMemo(() => ({ ...nlBoardNames, ...Object.fromEntries(boards.map((b) => [b.code, b.name])) }), [boards, nlBoardNames])
  // 可排除的行业 / 概念：一级行业最常用，放最前。
  const excludeGroups = useMemo(() => ([['industry_l1', '一级行业'], ['industry', '二级行业'], ['concept', '概念']] as const)
    .map(([kind, label]) => ({ label, items: boards.filter((b) => (b.kind as string) === kind) })).filter((g) => g.items.length > 0), [boards])
  const applyIndustry = useCallback((code: string) => {
    if (!code) return
    setActivePreset('')
    setF((cur) => ({ ...cur, kind: 'stock', industry: code }))
  }, [])
  // 地址里的条件用过就从地址栏去掉（之后改条件、刷新都以本标签页记住的为准）；已经在选股页时再点入口也生效。
  useEffect(() => {
    const strip = () => { if (location.hash.includes('?')) replaceHashQuery('screener', Object.fromEntries([...new URLSearchParams(location.hash.split('?')[1]).keys()].map((k) => [k, null]))) }
    const onHash = () => {
      const linked = linkedFilter()
      if (!linked) return
      setActivePreset('')
      setF(linked)
      strip()
    }
    if (linkedFilter()) strip()
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  const mounted = useRef(false)
  const requestNumber = useRef(0)
  const toast = useToast()
  const confirm = useConfirm()

  const loadPresets = useCallback(() => {
    api.screenerPresets().then((r) => setCustomPresets(r.items ?? []), () => {})
  }, [])

  useEffect(() => {
    loadPresets()
  }, [loadPresets])

  const run = useCallback((st: FilterState, refresh = false) => {
    const request = ++requestNumber.current
    setBusy(true)
    setError('')
    const params: Record<string, string> = { kind: st.kind, sort: st.sort, desc: st.desc, limit: String(st.limit) }
    if (st.factorWeights) {
      if (!FACTORS.some(({ key }) => st.factorWeights![key] > 0)) {
        setError('至少一个因子权重须大于 0。')
        setData(null)
        setBusy(false)
        return
      }
      params.factorWeights = JSON.stringify(st.factorWeights)
    }
    if (st.q.trim()) params.q = st.q.trim()
    if (st.asOf) params.asOf = st.asOf
    for (const key of ['roeMin', 'divYieldMin', 'profitYoYMin', 'debtRatioMax', 'vol20Max'] as const) {
      if (st[key]) params[key] = st[key]
    }
    if (st.peMin) params.peMin = st.peMin
    if (st.peMax) params.peMax = st.peMax
    if (st.pbMin) params.pbMin = st.pbMin
    if (st.pbMax) params.pbMax = st.pbMax
    if (st.pePctMax) params.pePctMax = st.pePctMax
    if (st.pbPctMax) params.pbPctMax = st.pbPctMax
    if (st.mvMin) params.mvMin = st.mvMin
    if (st.mvMax) params.mvMax = st.mvMax
    if (st.amtMin) params.amtMin = st.amtMin
    for (const key of ['amtMax', 'priceMin', 'priceMax', 'chgMin', 'chgMax', 'turnoverMin', 'turnoverMax', 'prefix', 'market'] as const) {
      if (st[key].trim()) params[key] = st[key].trim()
    }
    if (st.aboveMa200) params.aboveMa200 = st.aboveMa200
    if (st.watched) params.watched = '1'
    if (st.ret20Min) params.ret20Min = st.ret20Min
    if (st.ret20Max) params.ret20Max = st.ret20Max
    if (st.industry) params.industry = st.industry
    if (st.board) params.board = st.board
    if (st.exclude) params.exclude = st.exclude
    if (st.industryPePctMax) params.industryPePctMax = st.industryPePctMax
    if (refresh) params.refresh = '1'
    api
      .screener(params)
      .then(
        (res) => {
          if (request !== requestNumber.current) return
          setData({ ...res, filters: st })
          setPage(1)
        },
        (e: Error) => {
          if (request !== requestNumber.current) return
          setData(null)
          setError(e.message)
        },
      )
      .finally(() => { if (request === requestNumber.current) setBusy(false) })
  }, [])

  useEffect(() => {
    if (!mounted.current) {
      mounted.current = true
      run(f)
      return
    }
    const t = window.setTimeout(() => run(f), 320)
    return () => window.clearTimeout(t)
  }, [f, run])

  // WP-5 U3：后台同步结束后按当前条件重新筛选。
  useJobFinished(() => run(f))

  const syncFundamentals = async () => {
    setFundamentalBusy(true)
    setError('')
    try { await api.syncFundamentals(reportFrom); toast.success('财报同步已启动，可在数据同步页查看进度') }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setFundamentalBusy(false) }
  }

  const patchFilter = (patch: Partial<FilterState>, clearPreset = true) => {
    if (clearPreset) setActivePreset('')
    setF((cur) => ({ ...cur, ...patch }))
  }

  const applyPreset = (id: string, patch: Partial<FilterState>) => {
    const next = { ...INIT, asOf: f.asOf, ...patch }
    setActivePreset(id)
    setF(next)
  }

  const saveCurrentPreset = async () => {
    const nm = presetName.trim()
    if (!nm) return
    try {
      const { asOf: _ignore, ...rest } = f
      const saved = await api.saveScreenerPreset(nm, JSON.stringify(rest))
      toast.success(`已收藏选股方案「${saved.name}」`)
      setPresetName('')
      setSavingOpen(false)
      setActivePreset(`custom:${saved.id}`)
      loadPresets()
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : String(e))
    }
  }

  const removeCustomPreset = async (p: ScreenerPreset, e: React.MouseEvent) => {
    e.stopPropagation()
    const ok = await confirm({ title: '移除选股方案', message: `移除收藏的选股方案「${p.name}」？`, confirmText: '移除', danger: true })
    if (!ok) return
    try {
      await api.deleteScreenerPreset(p.id)
      toast.success(`已移除选股方案「${p.name}」`)
      if (activePreset === `custom:${p.id}`) setActivePreset('')
      loadPresets()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    }
  }

  const resetFilter = () => {
    setActivePreset('')
    setF(INIT)
    setTopN(SCREENER_DEFAULT_TOP_N)
  }

  const toggleSort = (column: string) => {
    const key = plainKey(column) // 被条件带出的列（need:pb 等）按原列排序
    setF((cur) => ({ ...cur, sort: key, desc: cur.sort === key && cur.desc === '1' ? '0' : '1' }))
  }

  const toggleWatch = useCallback((r: ScreenerRow, e: React.MouseEvent) => {
    e.stopPropagation()
    const op = r.watched ? api.unwatchStock(r.kind, r.code) : api.watchStock(r.kind, r.code)
    op.then(
      () => {
        toast.success(r.watched ? `已取消自选 ${secLabel(r.code, r.name)}` : `已加入自选 ${secLabel(r.code, r.name)}`)
        setData((cur) =>
          cur
            ? {
                ...cur,
                watched: (cur.watched ?? 0) + (r.watched ? -1 : 1),
                items: cur.items.map((x) => (x.kind === r.kind && x.code === r.code ? { ...x, watched: !x.watched } : x)),
              }
            : cur,
        )
      },
      (err: Error) => toast.error(err.message),
    )
  }, [toast])

  const exportCSV = () => {
    if (busy || !data?.items?.length) return
    const head = ['代码', '类别', '名称', '日期', '收盘价', '总市值(亿)', 'PE(TTM)', '5年PE分位(%)', 'PB', '5年PB分位(%)', '20日涨跌(%)', '60日涨跌(%)', '相对MA200(%)', '成交额(万)', '后20日收益(%)', '后60日收益(%)', '后120日收益(%)']
    if (data.factorWeights) head.push('综合得分', ...FACTORS.map(({ label }) => `${label}得分`))
    const esc = (v: unknown) => `"${String(v ?? '').replace(/"/g, '""')}"`
    const rows = data.items.map((r) => [
      r.code,
      r.kind,
      r.name,
      r.date,
      fmtNumber(r.close, priceDigits(r.kind)),
      fmtNumber(r.totalMv,2) ?? '',
      fmtNumber(r.peTtm,2) ?? '',
      fmtNumber(r.pePct5Y,1) ?? '',
      fmtNumber(r.pb,2) ?? '',
      fmtNumber(r.pbPct5Y,1) ?? '',
      r.ret20 !== null ? fmtNumber(r.ret20 * 100,2) : '',
      r.ret60 !== null ? fmtNumber(r.ret60 * 100,2) : '',
      r.distMa200 !== null ? fmtNumber(r.distMa200 * 100,2) : '',
      fmtNumber(r.amount,1) ?? '',
      r.ret20Fwd != null ? fmtNumber(r.ret20Fwd * 100,2) : '',
      r.ret60Fwd != null ? fmtNumber(r.ret60Fwd * 100,2) : '',
      r.ret120Fwd != null ? fmtNumber(r.ret120Fwd * 100,2) : '',
      ...(data.factorWeights ? [fmtNumber(r.compositeScore,2) ?? '', ...FACTORS.map(({ key }) => fmtNumber(r.factorScores?.[key],2))] : []),
    ])
    const csv = '\uFEFF' + [head, ...rows].map((line) => line.map(esc).join(',')).join('\n')
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = `screener-${data.asOf || 'export'}.csv`
    a.click()
    window.setTimeout(() => URL.revokeObjectURL(a.href), 0)
    toast.success(`已导出 ${data.items.length} 条筛选结果`)
  }

  const applyTop = async (destination: 'watch' | 'portfolio') => {
    if (!data?.factorWeights || busy || applyingTop) return
    const top = data.items.slice(0, topN)
    if (!top.length) return
    setApplyingTop(true)
    try {
      if (destination === 'watch') {
        const { added } = await api.watchStocks(top.map(({ kind, code }) => ({ kind, code })))
        toast.success(added ? `已加入自选 ${added} 只` : '这些证券均已加入自选')
        const selected = new Set(top.map(row => `${row.kind}:${row.code}`))
        setData(current => current ? { ...current, watched: (current.watched ?? 0) + added,
          items: current.items.map(row => selected.has(`${row.kind}:${row.code}`) ? { ...row, watched: true } : row) } : current)
      } else {
        const pf = await api.savePortfolio({ id: 0, name: `多因子前 ${top.length} 名`, note: `选股截面 ${data.asOf || '最新'}`, start: '', updatedAt: '',
          items: top.map(({ kind, code, name }) => ({ kind, code, name, weight: 1 / top.length })) })
        toast.success(`已创建 ${top.length} 只证券的等权组合`)
        location.hash = `#/portfolio?id=${pf.id}`
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setApplyingTop(false)
    }
  }

  const allItems = useMemo(() => data?.items ?? [], [data?.items])
  const isBacktest = !!f.asOf
  const isFundOnly = f.kind === 'fund'
  // 样本池为 0 说明本地还没有该截面的行情（universe 是筛选前的全市场截面数），不是筛选条件太严。
  const noMarketData = !!data && data.universe === 0
  // V5：样本池只有几只（全市场日线没回填）时，“没命中”不代表条件太严，要说清缺数据。
  const thinPool = !!data && !isBacktest && screenerPoolTooThin(data.universe, isFundOnly)
  const emptyKind = screenerEmptyKind(busy, !!data, error)
  const resultEmpty = emptyKind === 'loading' ? <LoadingState inline label="正在筛选…" slowLabel={marketWait('screener', currentJob)} className="justify-center" />
    : emptyKind === 'failed' ? '这次没有筛出结果（见上方错误提示），可点右上角“刷新”重试'
    : data?.noDataMarkets?.length ? `本地还没有${data.noDataMarkets.join('、')}股票的日线，暂时筛不了`
    : '没有符合条件的证券，可放宽筛选条件后重试'
  const coverage = data?.fundamentalCoverage
  const showFundamentalColumns = !!coverage?.covered
  const totalPages = Math.max(1, Math.ceil(allItems.length / pageSize))
  const curPage = Math.min(page, totalPages)
  const pageItems = useMemo(
    () => allItems.slice((curPage - 1) * pageSize, curPage * pageSize),
    [allItems, curPage, pageSize],
  )
  const isRanked = Boolean(f.factorWeights && data?.factorWeights)
  // v7 W4：交易时段当前页加“现价、今日涨跌”（实时推流，只订当前页前 25 只）；非交易时段换成“收盘价（截面日）”一列。
  const feed = useScreenerLiveFeed(pageItems, price.mode, price.today)
  // 评审建议 2：方案或条件用到、但默认隐藏的指标列自动带出（最多 2 列）。
  const needed = useMemo(() => neededColumns(f), [f])
  const asOfLabel = useMemo(() => (isBacktest ? data?.asOf : sectionDay(allItems, data?.asOf)), [allItems, data?.asOf, isBacktest])
  // 收盘后当天日线还没同步齐：多数行还是上一个交易日。逐行取价：有当天日线的用入库的收盘价，没有的用今天的收盘报价。
  const closeFromQuote = price.mode === 'close' && !!asOfLabel && asOfLabel < price.today
  // 首次安装的第二遍还没做完：近 5 年分位这类要长历史的列写“历史不足”，原因放在悬浮提示里。
  const historyLacking = data?.historyPending ? historyPendingText(data.historyPending) : undefined
  // “约还要 X 分钟”来自首次初始化的进度（第二遍正在做时才有速度可估）。
  const initStatus = useInitStatus(!!data?.historyPending)
  const historyEta = data?.historyPending && initHistoryPending(initStatus) ? formatDuration(initStatus?.etaSec).replace('约 ', '约还要 ') : ''
  const screenerColumns = useMemo<DataColumn<ScreenerRow>[]>(() => {
    const columns: DataColumn<ScreenerRow>[] = [
      { key: 'watch', label: '自选', render: (r) => <button type="button" className="cursor-pointer border-0 bg-transparent p-1 text-[var(--ink-3)] hover:text-[var(--warn)]" title={r.watched ? '取消自选' : '加入自选'} aria-label={`自选 ${secLabel(r.code, r.name)}`} aria-pressed={!!r.watched} onClick={(e) => toggleWatch(r, e)}><Star className={`h-3.5 w-3.5 ${r.watched ? 'fill-[var(--warn)] text-[var(--warn)]' : ''}`} /></button>, sortable: false },
      { key: 'code', label: '名称 / 代码', render: (r) => <SecName className="font-medium text-[var(--ink)]" code={r.code} name={r.name} kind={r.kind} />, sortValue: (r) => r.code, sortable: false },
    ]
    const changeColumn: DataColumn<ScreenerRow> = { key: 'liveChg', label: '今日涨跌', title: live ? '相对昨收的今日涨跌幅（盘中实时）' : '今天收盘相对昨收的涨跌幅', render: (r) => <LiveChange kind={r.kind} code={r.code} feed={feed} />, className: 'num', sortable: false }
    const liveColumns: DataColumn<ScreenerRow>[] = live ? [
      { key: 'livePrice', label: '现价', title: '盘中实时价（与看盘页同一份推流）；只订阅当前页前 25 只', render: (r) => <LivePrice kind={r.kind} code={r.code} feed={feed} />, className: 'num', sortable: false },
      changeColumn,
    ] : price.mode === 'close' ? [changeColumn] : []
    const closeColumn: DataColumn<ScreenerRow> = {
      key: 'close', label: isBacktest ? '当时收盘' : closeColumnLabel(price.mode === 'close' ? price.today : asOfLabel),
      title: isBacktest ? '历史截面那天的收盘价'
        : closeFromQuote ? '今天 15:00 的收盘报价，当晚日线同步后换成入库的收盘价；没入库的只取当前页前 25 只'
          : '截面日的收盘价（筛选和排序都按它）；交易时段这一列换成“现价、今日涨跌”',
      render: (r) => (rowNeedsQuote(price.mode, r.date, price.today) ? <LivePrice kind={r.kind} code={r.code} feed={feed} /> : <span className="mono" title={r.noTrade ? `停牌或当天没有成交，这是 ${r.date} 的收盘价` : undefined}>{fmtNumber(r.close, priceDigits(r.kind))}{r.noTrade && !isBacktest && <span className="muted ml-1 text-[11px]">{r.date.slice(5)}</span>}</span>),
      sortValue: (r) => r.close, sortable: closeFromQuote ? false : undefined, className: 'num',
    }
    // 按价格筛或排、且用的是实时价时，把筛选那一刻的价单独列出来：“现价”只订阅前 25 只，而且之后还会变。
    const pricedAt = pricedBy(f) && data?.pricing?.basis === 'live' ? data.pricing.at.slice(11, 16) : ''
    const pricedColumn: DataColumn<ScreenerRow>[] = pricedAt ? [{
      key: 'filterPrice', label: `筛选价（${pricedAt}）`, title: '筛选用的价：全市场每分钟扫一轮；停牌或当天没有成交的是更早那天的收盘价',
      render: (r) => <span className="mono">{fmtNumber(r.price ?? r.close, priceDigits(r.kind))}{r.priceAt && r.priceAt.length <= 10 && <span className="muted ml-1 text-[11px]">{r.priceAt.slice(5)}</span>}</span>,
      sortValue: (r) => r.price ?? r.close, className: 'num', sortable: false,
    }] : []
    if (isRanked) {
      columns.push(
        ...(price.mode === 'close' ? [closeColumn] : []),
        ...pricedColumn,
        ...liveColumns,
        { key: 'compositeScore', label: '综合得分', render: (r) => <span className="num mono font-semibold text-[var(--accent)]">{fmtNumber(r.compositeScore, 1) ?? '—'}</span>, sortValue: (r) => r.compositeScore, className: 'num', sortable: false },
        ...FACTORS.map(({ key, label, detail }) => ({ key: `factor:${key}`, label, render: (r: ScreenerRow) => <ValPctCell value={r.factorScores?.[key] ?? null} factor />, sortValue: (r: ScreenerRow) => r.factorScores?.[key], className: 'num', width: 92, sortable: false, title: detail } as DataColumn<ScreenerRow>)),
      )
    } else {
      if (!live) columns.push(closeColumn)
      columns.push(...pricedColumn)
      columns.push(...liveColumns)
      if (!isFundOnly) {
        columns.push(
          { key: 'mv', label: '总市值(亿)', title: glossary('totalMv'), render: (r) => r.totalMv == null ? '—' : fmtNumber(r.totalMv, 1), sortValue: (r) => r.totalMv, className: 'num mono' },
          { key: 'pe', label: 'PE(TTM)', title: glossary('peTTM'), render: (r) => r.peTtm == null ? '—' : fmtNumber(r.peTtm, 1), sortValue: (r) => r.peTtm, className: 'num mono' },
          { key: 'pePct', label: '5年PE分位', title: glossary('pct5y'), render: (r) => <ValPctCell value={r.pePct5Y} lacking={historyLacking} />, sortValue: (r) => r.pePct5Y, className: 'num' },
          { key: 'pb', label: 'PB', title: glossary('pb'), render: (r) => r.pb == null ? '—' : fmtNumber(r.pb, 2), sortValue: (r) => r.pb, className: 'num mono' },
          { key: 'pbPct', label: '5年PB分位', title: glossary('pct5y'), render: (r) => <ValPctCell value={r.pbPct5Y} lacking={historyLacking} />, sortValue: (r) => r.pbPct5Y, className: 'num' },
          { key: 'industry', label: '行业', render: (r) => r.industry ? <button type="button" className="cursor-pointer whitespace-nowrap border-0 bg-transparent p-0 text-left text-[var(--ink-2)] hover:text-[var(--accent)]" title="只看该行业" onClick={(e) => { e.stopPropagation(); applyIndustry(r.industryCode ?? '') }}>{r.industry}</button> : '—', sortValue: (r) => r.industry, sortable: false, className: 'whitespace-nowrap' },
          { key: 'industryPePct', label: '行内PE分位', render: (r) => <ValPctCell value={r.industryPePct ?? null} />, sortValue: (r) => r.industryPePct, className: 'num', title: '同一通达信主行业内 PE(TTM) 的分位，越低越便宜；行业有效样本少于 5 只时为空' },
        )
        if (showFundamentalColumns) {
          columns.push(...([['roe', 'ROE', glossary('roe')], ['divYieldTtm', '股息率', glossary('dividendYield')], ['profitYoY', '净利润同比', '最近一期财报的归母净利润同比增长'], ['debtRatio', '负债率', '最近一期财报的资产负债率']] as const).map(([key, label, title]) => ({ key, label, title, render: (r: ScreenerRow) => r[key] == null ? '—' : `${fmtNumber(r[key], 1)}%`, sortValue: (r: ScreenerRow) => r[key], className: 'num mono' })))
        }
      }
      columns.push({ key: 'ret20', label: '近20日', render: (r) => fmtPct(r.ret20), sortValue: (r) => r.ret20, className: 'num mono' })
      if (isBacktest) {
        columns.push(
          { key: 'ret20Fwd', label: '后20日收益', render: (r) => <span className="font-medium">{fmtPct(r.ret20Fwd)}</span>, sortValue: (r) => r.ret20Fwd, className: 'num mono', sortable: false },
          { key: 'ret60Fwd', label: '后60日收益', render: (r) => <span className="font-medium">{fmtPct(r.ret60Fwd)}</span>, sortValue: (r) => r.ret60Fwd, className: 'num mono', sortable: false },
          { key: 'ret120Fwd', label: '后120日收益', render: (r) => <span className="font-medium">{fmtPct(r.ret120Fwd)}</span>, sortValue: (r) => r.ret120Fwd, className: 'num mono', sortable: false },
        )
      } else {
        columns.push(
          { key: 'ret60', label: '60日涨跌', render: (r) => fmtPct(r.ret60), sortValue: (r) => r.ret60, className: 'num mono' },
          { key: 'distMa200', label: '相对MA200', title: '收盘价相对 200 日均线的偏离：正数在均线上方（长期趋势向上），负数在下方', render: (r) => r.distMa200 == null ? '—' : <span className={r.distMa200 >= 0 ? 'up font-medium' : 'down font-medium'}>{r.distMa200 >= 0 ? '+' : ''}{fmtNumber(r.distMa200 * 100, 1)}%</span>, sortValue: (r) => r.distMa200, className: 'num mono' },
          // 只在按换手率筛或排时带出，不占默认列宽。
          ...(f.turnoverMin || f.turnoverMax || f.sort === 'turnover' ? [{ key: 'turnover', label: '换手率', render: (r: ScreenerRow) => r.turnover == null ? '—' : `${fmtNumber(r.turnover, 2)}%`, sortValue: (r: ScreenerRow) => r.turnover, className: 'num mono' }] : []),
          { key: 'amount', label: '成交额(万)', title: glossary('turnoverValue'), render: (r) => r.amount == null ? '—' : r.amount.toLocaleString('zh-CN', { maximumFractionDigits: 0 }), sortValue: (r) => r.amount, className: 'num mono text-[var(--ink-2)]' },
        )
      }
    }
    // v7 W4：操作列吸右（screener.css），列多时横滚也始终看得到。
    columns.push({ key: 'actions', label: '操作', className: 'screener-actions', render: (r) => <div className="inline-flex gap-1" onClick={(e) => e.stopPropagation()}><a href={`#/quote/${r.kind}/${r.code}`} className="btn btn-ghost h-7 px-1.5" title="查看 K 线" aria-label={`查看 ${secLabel(r.code, r.name)} K 线`}><CandlestickChart className="h-3.5 w-3.5" /></a><a href={`#/sim?code=${encodeURIComponent(r.code)}&name=${encodeURIComponent(r.name || '')}`} className="btn btn-ghost h-7 px-1.5" title="带入模拟盘" aria-label={`${secLabel(r.code, r.name)} 带入模拟盘`}><Wallet className="h-3.5 w-3.5" /></a></div>, sortable: false })
    return needed.length ? columns.map((c) => (needed.includes(c.key) ? { ...c, key: neededKey(c.key) } : c)) : columns
  }, [applyIndustry, asOfLabel, data?.pricing, f, closeFromQuote, feed, historyLacking, isBacktest, isFundOnly, isRanked, live, needed, price, showFundamentalColumns, toggleWatch])

  const activeDef = findPreset(activePreset)
  const activeCustom = activePreset.startsWith('custom:') ? customPresets.find((p) => `custom:${p.id}` === activePreset) : undefined
  const gaps = dataGaps(f, { valuation: data?.valuationCoverage, fundamentals: coverage, dividends: data?.dividendCoverage })
  const missingGap = gaps.find((g) => g.kind === 'missing')
  const partialGaps = gaps.filter((g) => g.kind === 'partial')
  const dropValuationFilters = () => patchFilter({ mvMin: '', mvMax: '', peMin: '', peMax: '', pbMin: '', pbMax: '', pePctMax: '', pbPctMax: '', industryPePctMax: '' })
  const gapState = (g: DataGap): InsufficientStateProps => {
    const text = DATA_NEED_TEXT[g.need]
    const base = {
      title: `还没有${text.label}，${activeDef || activeCustom ? '这个方案' : '这些条件'}暂时选不出股票`,
      missing: `条件用到了${text.fields}；本地 ${g.total.toLocaleString()} 只股票里有这项数据的 0 只`,
      impact: '结果为空不代表没有符合条件的股票，只是还没有数据可比',
    }
    if (g.need === 'valuation') {
      const source = data?.valuationSource === true
      return { ...base, remedy: source ? valuationFill.remedy : VALUATION_FILL.noSource, eta: source ? valuationFill.eta : undefined,
        action: source ? valuationFill.action : { label: '去掉估值条件再筛', onClick: dropValuationFilters },
        secondary: source ? { label: '去掉估值条件再筛', onClick: dropValuationFilters } : { label: '查看数据健康', href: '#/data' } }
    }
    return { ...base, remedy: FUNDAMENTALS_SYNC.remedy, eta: FUNDAMENTALS_SYNC.eta,
      action: { label: fundamentalBusy ? '正在启动…' : '同步财报与分红', onClick: () => { void syncFundamentals() }, disabled: fundamentalBusy },
      secondary: { label: '查看同步进度', href: '#/data' } }
  }
  // v4 P11：已选条件（区间算一项，默认的“市值 ≥50 亿”也算）；自定义条件面板默认收起，只显示“已选 N 个条件”。
  const chips = conditionChips(f, boardNames)
  const excludeChips = chips.filter((c) => c.exclude)
  const conditionCount = chips.length
  const perGroup = groupCounts(chips)
  const [customOpen, setCustomOpen] = useState(false)
  const isDefaultConditions = conditionCount === 1 && chips[0].id === 'mv' && f.mvMin === SCREENER_INIT.mvMin && !f.mvMax
  const resultTitle = activeDef ? `「${activeDef.name}」` : activeCustom ? `「${activeCustom.name}」` : !isDefaultConditions && conditionCount ? '按自定义条件' : '全部 A 股（市值 50 亿以上）'
  const applyNL = (next: FilterState, _chips: unknown, names: Record<string, string>) => {
    setNLBoardNames((cur) => ({ ...cur, ...names }))
    setActivePreset('')
    setF(next)
    toast.success('已按这句话的条件重新筛选')
  }
  const groupHead = (id: ConditionGroup) => {
    const g = CONDITION_GROUPS.find((x) => x.id === id)!
    return (
      <legend className="flex flex-wrap items-baseline gap-2 px-0 text-xs">
        <strong className="text-[var(--ink)]">{g.label}</strong>
        {perGroup[id] > 0 && <span className="tag tag-muted">已选 {perGroup[id]}</span>}
        <span className="text-[var(--ink-3)]">{g.hint}</span>
      </legend>
    )
  }
  const fieldCls = 'flex flex-col gap-1 text-xs text-[var(--ink-2)]'
  const groupCls = 'grid min-w-0 gap-2.5 border-t border-[var(--line)] px-4 py-3'
  const gridCls = 'grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4'

  return (
    <div className="page">
      <LiveGate historical={isBacktest} onChange={onPriceMode} />
      <PageHeader title="选股" page="screener" actions={<>
        <a className="btn btn-ghost no-underline" href={FACTOR_RESEARCH_HREF} title="哪些选股因子在 A 股真正有效：一句话结论和图，原始统计在明细里"><FlaskConical className="h-3.5 w-3.5" />因子研究</a>
        <SetAlertButton />
      </>} />

      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}

      {/* v5 W8（方案 6.6、U6）：方案卡改成一行可选的方案标签，每个标签只带一个紧凑战绩徽章；方案说明在悬停里，战绩口径在 ⓘ 里。 */}
      <section className="panel overflow-hidden" aria-label="选股方案" data-help-key="preset">
        <div className="screener-presets">
          <span className="screener-presets-label">方案<HelpTip helpKey="preset" label="选股方案" /></span>
          {PRESETS.map((p) => {
            const on = activePreset === p.id
            return (
              <div key={p.id} data-ux-block="preset" data-preset={p.id} data-on={on ? '' : undefined} title={p.desc}
                onClick={() => applyPreset(p.id, p.patch)} className="screener-preset">
                <button type="button" aria-pressed={on} className="screener-preset-name">{p.name}</button>
                <TrackRecordChip kind="screener" subject={p.id} compact />
              </div>
            )
          })}
        </div>
        <div className="flex flex-wrap items-center gap-2 border-t border-[var(--line)] bg-[var(--bg-subtle)] px-3 py-2">
          <span className="text-xs text-[var(--ink-2)]" title={customPresets.length ? '自己收藏的条件没有战绩' : undefined}>我收藏的</span>
          {customPresets.map((cp) => {
            const key = `custom:${cp.id}`
            const on = activePreset === key
            return (
              <span key={cp.id} className={`inline-flex items-center gap-1.5 rounded-full border px-1.5 py-1 text-xs font-medium transition-colors ${
                  on
                    ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                    : 'border-[var(--line-strong)] bg-[var(--panel)] text-[var(--ink)] hover:border-[var(--accent)]'
                }`}
              >
                <button
                  type="button"
                  aria-pressed={on}
                  className="rounded-full px-1.5 py-0.5 text-left"
                  onClick={() => {
                    try {
                      applyPreset(key, JSON.parse(cp.filtersJson))
                    } catch {
                      toast.error(`收藏方案「${cp.name}」的数据已损坏，无法加载`)
                    }
                  }}
                >
                  ★ {cp.name}
                </button>
                <button
                  type="button"
                  onClick={(e) => removeCustomPreset(cp, e)}
                  className="rounded-full p-0.5 text-[var(--ink-3)] hover:text-[var(--bad)]"
                  title="删除收藏方案"
                  aria-label={`删除收藏方案「${cp.name}」`}
                >
                  <X className="h-3 w-3" />
                </button>
              </span>
            )
          })}

          {savingOpen ? (
            <div className="inline-flex items-center gap-1.5">
              <input
                className="h-7 w-36 rounded-lg border border-[var(--accent)] bg-[var(--panel)] px-2 text-xs text-[var(--ink)] focus:outline-none"
                placeholder="输入方案名回车…"
                autoFocus
                value={presetName}
                onChange={(e) => setPresetName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') saveCurrentPreset()
                  if (e.key === 'Escape') setSavingOpen(false)
                }}
              />
              <button type="button" className="btn btn-primary h-7 px-2.5 text-xs" onClick={saveCurrentPreset}>
                保存
              </button>
              <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={() => setSavingOpen(false)}>
                取消
              </button>
            </div>
          ) : (
            <button type="button" className="btn h-7 px-2.5 text-xs" onClick={() => setSavingOpen(true)}>
              <BookmarkPlus className="h-3.5 w-3.5 text-[var(--accent)]" />
              收藏当前条件
            </button>
          )}

        </div>
      </section>

      <NLQuery current={f} onApply={applyNL} />

      <details className="panel overflow-hidden" open={customOpen} onToggle={(e) => setCustomOpen(e.currentTarget.open)} data-ux-block="custom-conditions" data-help-key="custom-conditions">
        <summary className="flex cursor-pointer flex-wrap items-center gap-2 px-4 py-2.5 text-sm">
          <SlidersHorizontal className="h-3.5 w-3.5 text-[var(--accent)]" />
          <strong>自定义条件</strong>
          <span className="text-xs text-[var(--ink-2)]">已选 {conditionCount} 个条件</span>
          {chips.length > 0 && <span className="muted min-w-0 flex-1 truncate text-xs" title={chips.map((c) => c.label).join('、')}>{chips.map((c, i) => <Fragment key={c.id}>{i > 0 && ' · '}<span className={c.exclude ? 'font-medium text-[var(--bad)]' : undefined}>{c.label}</span></Fragment>)}</span>}
          {f.factorWeights && <span className="tag tag-muted">综合打分</span>}
          {f.asOf && <span className="tag tag-warn">历史截面 {f.asOf}</span>}
        </summary>
        {/* 收起时不渲染面板内容：首屏少几十个输入框（展开后分组排列） */}
        {customOpen && <>
        <div className="flex flex-wrap items-center gap-2 border-t border-[var(--line)] px-4 py-2.5">
          <HelpTip helpKey="custom-conditions" label="自定义条件" />
          <label className="inline-flex items-center gap-1.5 text-xs whitespace-nowrap text-[var(--ink-2)]">
            证券类别
            <select className={inputCls + ' w-auto'} value={f.kind} onChange={(e) => patchFilter({ kind: e.target.value as FilterState['kind'] })}>
              <option value="stock">A 股股票</option>
              <option value="fund">场内基金（ETF/LOF）</option>
              <option value="all">全部</option>
            </select>
          </label>
          <label className="inline-flex min-w-60 flex-1 items-center gap-1.5 text-xs whitespace-nowrap text-[var(--ink-2)]">
            代码 / 名称
            <input className={inputCls} placeholder="如 600519 或 银行（自动筛选）" value={f.q} onChange={(e) => patchFilter({ q: e.target.value })} />
          </label>
          <button type="button" className="btn" aria-pressed={Boolean(f.factorWeights)} onClick={() => patchFilter({ factorWeights: f.factorWeights ? undefined : DEFAULT_FACTOR_WEIGHTS })} title="按价值、质量、红利、成长、动量、低波六个因子加权打分排序">综合打分</button>
          {f.kind === 'fund'
            ? <button type="button" className="btn" disabled title="多因子回测只覆盖 A 股，请先把证券类别切到股票">带入多因子回测</button>
            : <a className="btn" href={multiFactorHref(prefillFromScreener(f, f.factorWeights ? topN : undefined))} title="带入当前综合打分权重、成交额下限、TopN 与全部筛选条件：回测时每个调仓日按当日截面重新筛选股票池（只用当日及以前的数据）">带入多因子回测</a>}
          <button type="button" className="btn btn-ghost ml-auto" onClick={resetFilter} title="清除本标签页记住的筛选条件，恢复默认">
            <RotateCcw className="h-3 w-3" />
            重置条件
          </button>
        </div>
        {f.factorWeights && <div className="border-t border-[var(--line)] p-3"><ScreenerFactors weights={f.factorWeights} onChange={factorWeights => patchFilter({ factorWeights })}
          count={isRanked ? allItems.length : 0} topN={topN} setTopN={setTopN} onWatch={() => void applyTop('watch')} onPortfolio={() => void applyTop('portfolio')}
          pending={busy || applyingTop || !data} neutralFactors={data?.neutralFactors} /></div>}

        <fieldset className={groupCls}>
          {groupHead('price')}
          <div className={gridCls}>
            {([['priceMin', 'priceMax', '价格（元）'], ['chgMin', 'chgMax', '当日涨跌 (%)']] as const).map(([lo, hi, label]) => (
              <div key={lo} className={fieldCls} role="group" aria-label={label}>
                <span>{label}</span>
                <div className="grid grid-cols-2 gap-2">
                  <input className={inputCls} inputMode="decimal" aria-label={`${label}最低`} placeholder="最低" value={f[lo]} onChange={(e) => patchFilter({ [lo]: e.target.value })} />
                  <input className={inputCls} inputMode="decimal" aria-label={`${label}最高`} placeholder="最高" value={f[hi]} onChange={(e) => patchFilter({ [hi]: e.target.value })} />
                </div>
              </div>
            ))}
            <label className={fieldCls}>
              <span>上市板块</span>
              <select className={inputCls} value={f.market} onChange={(e) => patchFilter({ market: e.target.value, kind: e.target.value ? 'stock' : f.kind })}>
                <option value="">不限</option>
                {f.market && !MARKETS.some(([key]) => key === f.market) && <option value={f.market}>{marketLabel(f.market)}</option>}
                {MARKETS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
              </select>
            </label>
            <label className={fieldCls}>
              <span>代码开头</span>
              <input className={inputCls} inputMode="numeric" maxLength={40} placeholder="如 00" value={f.prefix} onChange={(e) => patchFilter({ prefix: e.target.value })} />
            </label>
          </div>
        </fieldset>

        <fieldset className={groupCls}>
          {groupHead('valuation')}
          <div className={gridCls}>
            <label className={fieldCls}>
              <span><Term k="peTTM">PE(TTM)</Term> 区间（倍）</span>
              <div className="grid grid-cols-2 gap-2">
                <input className={inputCls} placeholder="最小 PE" value={f.peMin} onChange={(e) => patchFilter({ peMin: e.target.value })} />
                <input className={inputCls} placeholder="最大 PE" value={f.peMax} onChange={(e) => patchFilter({ peMax: e.target.value })} />
              </div>
            </label>
            <label className={fieldCls}>
              <span><Term k="pb">PB</Term> 市净率区间</span>
              <div className="grid grid-cols-2 gap-2">
                <input className={inputCls} placeholder="最小 PB" value={f.pbMin} onChange={(e) => patchFilter({ pbMin: e.target.value })} />
                <input className={inputCls} placeholder="最大 PB" value={f.pbMax} onChange={(e) => patchFilter({ pbMax: e.target.value })} />
              </div>
            </label>
            <label className={fieldCls}>
              <span><Term k="pct5y">5 年分位</Term>上限 (%)</span>
              <div className="grid grid-cols-2 gap-2">
                <input className={inputCls} placeholder="PE分位 ≤%" value={f.pePctMax} onChange={(e) => patchFilter({ pePctMax: e.target.value })} />
                <input className={inputCls} placeholder="PB分位 ≤%" value={f.pbPctMax} onChange={(e) => patchFilter({ pbPctMax: e.target.value })} />
              </div>
            </label>
            <label className={fieldCls}>
              <span>行业内 PE 分位上限 (%)</span>
              <input className={inputCls} placeholder="如 30（行业样本 <5 只的不计）" value={f.industryPePctMax} onChange={(e) => patchFilter({ industryPePctMax: e.target.value })} />
            </label>
          </div>
        </fieldset>

        <fieldset className={groupCls}>
          {groupHead('size')}
          <div className={gridCls}>
            <label className={fieldCls}>
              <span><Term k="totalMv">总市值</Term>区间（亿）</span>
              <div className="grid grid-cols-2 gap-2">
                <input className={inputCls} placeholder="最小市值" value={f.mvMin} onChange={(e) => patchFilter({ mvMin: e.target.value })} />
                <input className={inputCls} placeholder="最大市值" value={f.mvMax} onChange={(e) => patchFilter({ mvMax: e.target.value })} />
              </div>
            </label>
            {([['amtMin', 'amtMax', '成交额（万元）'], ['turnoverMin', 'turnoverMax', '换手率 (%)']] as const).map(([lo, hi, label]) => (
              <div key={lo} className={fieldCls} role="group" aria-label={label}>
                <span>{label}</span>
                <div className="grid grid-cols-2 gap-2">
                  <input className={inputCls} inputMode="decimal" aria-label={`${label}最低`} placeholder="最低" value={f[lo]} onChange={(e) => patchFilter({ [lo]: e.target.value })} />
                  <input className={inputCls} inputMode="decimal" aria-label={`${label}最高`} placeholder="最高" value={f[hi]} onChange={(e) => patchFilter({ [hi]: e.target.value })} />
                </div>
              </div>
            ))}
          </div>
        </fieldset>

        <fieldset className={groupCls}>
          {groupHead('trend')}
          <div className={gridCls}>
            <label className={fieldCls}>
              <span>近 20 日涨跌幅 (%)</span>
              <div className="grid grid-cols-2 gap-2">
                <input className={inputCls} placeholder="最小涨幅%" value={f.ret20Min} onChange={(e) => patchFilter({ ret20Min: e.target.value })} />
                <input className={inputCls} placeholder="最大涨幅%" value={f.ret20Max} onChange={(e) => patchFilter({ ret20Max: e.target.value })} />
              </div>
            </label>
            <label className={fieldCls}>
              <span><Term k="movingAverage">MA200</Term> 均线位置</span>
              <select className={inputCls} value={f.aboveMa200} onChange={(e) => patchFilter({ aboveMa200: e.target.value as FilterState['aboveMa200'] })}>
                <option value="">不限</option>
                <option value="1">站上 200 日线</option>
                <option value="0">低于 200 日线</option>
              </select>
            </label>
            <label className={fieldCls}>
              <span><Term k="vol">20 日年化波动</Term> ≤ (%)</span>
              <input className={inputCls} inputMode="decimal" value={f.vol20Max} onChange={(e) => patchFilter({ vol20Max: e.target.value })} />
            </label>
          </div>
        </fieldset>

        {!isFundOnly && <fieldset className={groupCls}>
          {groupHead('finance')}
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            {([['roeMin', 'roe', 'ROE', ' ≥ (%)'], ['divYieldMin', 'dividendYield', '股息率', ' ≥ (%)'], ['profitYoYMin', '', '净利润同比', ' ≥ (%)'], ['debtRatioMax', '', '负债率', ' ≤ (%)']] as const).map(([field, term, label, suffix]) => (
              <label key={field} className={fieldCls}><span>{term ? <Term k={term}>{label}</Term> : label}{suffix}</span><input className={inputCls} inputMode="decimal" value={f[field]} onChange={(e) => patchFilter({ [field]: e.target.value })} /></label>
            ))}
          </div>
          <div className="flex flex-wrap items-end gap-2 text-xs text-[var(--ink-2)]">
            <span className="mr-auto">{!coverage?.covered ? '财报与分红来自后台同步' : coverage.covered < coverage.total * 0.9 ? `财报仅覆盖 ${coverage.covered.toLocaleString('zh-CN')} / ${coverage.total.toLocaleString('zh-CN')} 只（自选 / 持仓 / 市值前 300）` : `财报覆盖 ${coverage.covered.toLocaleString('zh-CN')} 只`}</span>
            <label className="grid gap-1">
              起始报告期
              <select className={inputCls} value={reportFrom} onChange={(e) => setFundamentalFrom(e.target.value)}>
                <option value="">默认最近两季</option>
                {reportQuarters.map((date) => <option key={date} value={date}>{date}</option>)}
              </select>
            </label>
            {(!coverage?.total || showFundamentalColumns) && <button type="button" className="btn" disabled={fundamentalBusy} onClick={syncFundamentals}>同步财报与分红</button>}
          </div>
        </fieldset>}

        <fieldset className={groupCls}>
          {groupHead('industry')}
          <div className={gridCls}>
            <label className={fieldCls}>
              <span><Term k="industry">通达信行业</Term>{boards.length === 0 ? '（未同步）' : ''}</span>
              <select className={inputCls} aria-label="行业" value={f.industry} disabled={industries.length === 0} onChange={(e) => patchFilter({ industry: e.target.value, kind: e.target.value ? 'stock' : f.kind })}>
                <option value="">全部行业</option>
                {f.industry && !industries.some((b) => b.code === f.industry) && <option value={f.industry}>{boardNames[f.industry] ?? f.industry}</option>}
                {industries.map((b) => <option key={b.code} value={b.code}>{b.name}（{b.members}）</option>)}
              </select>
            </label>
            <label className={fieldCls}>
              <span>概念 / 其他板块</span>
              <select className={inputCls} aria-label="概念板块" value={f.board} disabled={concepts.length === 0 && !f.board} onChange={(e) => patchFilter({ board: e.target.value, kind: e.target.value ? 'stock' : f.kind })}>
                <option value="">全部概念</option>
                {f.board && !concepts.some((b) => b.code === f.board) && <option value={f.board}>{boardNames[f.board] ?? f.board}</option>}
                {concepts.map((b) => <option key={b.code} value={b.code}>{b.name}（{b.members}）</option>)}
              </select>
            </label>
            <div className={fieldCls + ' sm:col-span-2'}>
              <label className="flex flex-col gap-1">
                <span>排除行业 / 概念</span>
                <select className={inputCls} value="" disabled={excludeGroups.length === 0 || splitList(f.exclude).length >= MAX_EXCLUDE}
                  onChange={(e) => e.target.value && patchFilter({ exclude: [...splitList(f.exclude), e.target.value].join(','), kind: f.kind === 'fund' ? 'stock' : f.kind })}>
                  <option value="">添加要排除的…</option>
                  {excludeGroups.map((g) => <optgroup key={g.label} label={g.label}>
                    {g.items.filter((b) => !splitList(f.exclude).includes(b.code)).map((b) => <option key={b.code} value={b.code}>{b.name}（{b.members}）</option>)}
                  </optgroup>)}
                </select>
              </label>
              {excludeChips.length > 0 && <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0" aria-label="已排除的行业 / 概念">
                {excludeChips.map((c) => <li key={c.id} className="condition-exclude inline-flex max-w-full items-center gap-1 rounded-full border py-0.5 pr-1 pl-2 text-xs text-[var(--ink)]">
                  <Ban className="h-3 w-3 shrink-0 text-[var(--bad)]" aria-hidden /><span className="truncate">{c.label}</span>
                  <button type="button" className="rounded-full p-0.5 text-[var(--ink-3)] hover:text-[var(--bad)]" aria-label={`不再排除：${c.label.replace('不含 ', '')}`} onClick={() => { setActivePreset(''); setF((cur) => removeChip(cur, c)) }}><X className="h-3 w-3" /></button>
                </li>)}
              </ul>}
            </div>
          </div>
        </fieldset>

        <div className="flex flex-wrap items-center gap-2.5 border-t border-[var(--line)] bg-[var(--bg-subtle)] px-4 py-2.5">
          <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-[var(--ink-2)]">
            <History className="h-3.5 w-3.5 text-[var(--accent)]" />
            回看历史某一天：
          </span>
          {HIST_DATES.map((hd) => (
            <button
              key={hd.label}
              type="button"
              onClick={() => patchFilter({ asOf: hd.date }, false)}
              className={`cursor-pointer rounded-lg border px-2.5 py-1 text-xs transition-colors ${
                f.asOf === hd.date
                  ? 'border-[var(--accent)] bg-[var(--accent-soft)] font-semibold text-[var(--accent)]'
                  : 'border-[var(--line)] bg-[var(--panel)] text-[var(--ink-2)] hover:text-[var(--ink)]'
              }`}
            >
              {hd.label}
            </button>
          ))}
          <DateField
            allowEmpty
            value={f.asOf}
            onCommit={(asOf) => patchFilter({ asOf }, false)}
            className="h-7 rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] px-2 text-xs mono text-[var(--ink)]"
            title="指定任意历史交易日验证选股策略后验表现（留空为最新截面）"
            aria-label="历史截面日期"
          />
          {isBacktest && (
            <span className="text-xs text-[var(--ink-3)]">
              已无未来函数还原当时截面（含退市股防幸存者偏差），并自动统计入选股票后续真实涨跌
            </span>
          )}
        </div>
        </>}
      </details>

      {/* 历史截面后验收益统计卡片 */}
      {isBacktest && data?.backtest && (
        <section className="panel overflow-hidden border-[var(--accent)]/40">
          <div className="panel-head border-b border-[var(--line)] bg-[var(--accent-soft)]/35">
            <History className="h-4 w-4 text-[var(--accent)]" />
            <strong>历史选股回测成绩单（{data.backtest.asOf} 买入等权持有表现）</strong>
            <span className="muted text-xs">统计当前筛选命中的前 {allItems.length} 只标的在随后真实交易日的复权表现</span>
          </div>
          <div className="grid grid-cols-1 gap-3.5 p-4 md:grid-cols-3">
            {data.backtest.horizons.map((h) => (
              <div key={h.days} className="rounded-xl border border-[var(--line)] bg-[var(--bg-subtle)] p-4">
                <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
                  <span className="font-semibold text-[var(--ink)]">持有 {h.days} 个交易日</span>
                  <span className="mono text-[var(--ink-3)]">有效样本 {h.sample} 只</span>
                </div>
                <div className="mt-2 flex items-baseline justify-between">
                  <div>
                    <div className="text-[11px] text-[var(--ink-3)]">组合等权均值</div>
                    <div className="text-xl font-bold mono">{fmtPct(h.avgRet)}</div>
                  </div>
                  <div className="text-right">
                    <div className="text-[11px] text-[var(--ink-3)]">上涨胜率</div>
                    <div className="text-lg font-semibold mono text-[var(--ink)]">
                      {h.winRate != null ? `${fmtNumber(h.winRate,1)}%` : '—'}
                    </div>
                  </div>
                </div>
                <div className="mt-2 flex items-center justify-between border-t border-[var(--line)] pt-2 text-[11px] mono text-[var(--ink-2)]">
                  <span>中位数：{fmtPct(h.medianRet)}</span>
                  <span>超额(vs沪深300)：{fmtPct(h.alpha)}</span>
                </div>
              </div>
            ))}
          </div>
        </section>
      )}

      {isFundOnly && (
        <div className="notice text-xs" role="status">
          提示：场内 ETF 是一篮子指数/行业基金，本身没有单一上市公司的总市值、PE(TTM) 或 5 年 PE/PB 分位数据，已自动隐藏个股估值列并聚焦价格、区间动量与均线趋势。
        </div>
      )}
      <section className="panel overflow-hidden" aria-label="选股结果" data-ux-block="screener-results" data-help-key="screener-results">
        <div className="panel-head flex-wrap border-b border-[var(--line)]">
          <strong>{resultTitle}{data ? ` 命中 ${data.total.toLocaleString()} 只` : ''}</strong>
          <HelpTip helpKey="screener-results" label="选股结果" />
          {data && <span className="muted mono text-xs">{isBacktest ? '历史截面' : '截面'} {asOfLabel || '—'} · 全市场 {data.universe.toLocaleString()} 只</span>}
          {/* v7 W4：交易时段常驻的口径（不是说明）：筛选和排序按截面收盘，“现价、今日涨跌”两列是实时的。 */}
          {price.mode && data && <LiveBasis asOf={asOfLabel} feed={feed} priceAt={pricedBy(f) && data.pricing?.basis === 'live' ? data.pricing.at : ''} />}
          {data?.excluded?.length ? <span className="text-xs text-[var(--ink-2)]" data-excluded=""><strong className="font-medium text-[var(--bad)]">不含 {data.excluded.map((b) => b.name).join('、')}</strong>{data.noIndustry ? `（${data.noIndustry} 只没有行业信息，已保留）` : ''}</span> : null}
          {data?.boardNote && <span className="text-xs text-[var(--warn)]">{data.boardNote}</span>}
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <label className="flex cursor-pointer items-center gap-1.5 text-xs font-medium text-[var(--ink)]">
              <input
                type="checkbox"
                className="accent-[var(--accent)]"
                checked={f.watched}
                onChange={(e) => patchFilter({ watched: e.target.checked, mvMin: e.target.checked ? '' : f.mvMin }, false)}
              />
              只看自选 ({data?.watched ?? 0})
            </label>
            <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={busy || !data?.items?.length} onClick={exportCSV}>
              <Download className="h-3.5 w-3.5" />
              导出
            </button>
            <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={busy} onClick={() => run(f, true)} title="数据同步完新日线后，重新汇总全市场涨跌幅、均线与 5 年估值分位（约 1 秒）">
              <RefreshCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin motion-reduce:animate-none' : ''}`} />
              {busy ? '筛选中…' : '刷新'}
            </button>
          </div>
        </div>
        {/* v4 P11：这组条件过去 3 年回测（内置方案的战绩已在卡片上，选了方案时不重复）；v7 W4 起点按钮才跑 */}
        {!activeDef && <ConditionBacktest filter={f} calendarRevision={data?.calendarRevision} total={data?.total} ready={!!data && !busy}
          disabledReason={isFundOnly ? '场内基金没有估值和财报，多因子回测只覆盖股票' : isBacktest ? '正在回看历史截面，回到“最新实时截面”后再回测这组条件' : noMarketData || thinPool ? '全市场日线还没同步完，暂时不能回测' : undefined} />}
        {(noMarketData || thinPool) && !isBacktest ? (
          <div className="grid gap-1.5 p-3">
            <InsufficientState compact={thinPool && allItems.length > 0}
              title={noMarketData ? '还没有全市场行情，暂时选不了股' : '样本池太小，结果不能代表全市场'}
              missing={`选股样本池只有 ${data?.universe.toLocaleString() ?? 0} 只（全市场个股约 5000 只）`}
              impact={allItems.length > 0 ? '下面的结果只在这几只里排序，没命中的不代表不符合条件' : '“没有符合条件的证券”不代表条件太严，而是本地还没有这些股票的日线'}
              remedy={backfill.remedy}
              eta={backfill.eta}
              action={backfill.action}
              secondary={{ label: '查看同步进度', href: '#/data' }} />
            {backfill.notice && <p className="muted m-0 text-xs" role="status">{backfill.notice}</p>}
          </div>
        ) : data?.historyLacking ? (
          // 长历史还没就绪、条件又用到了要多年历史的字段：和“缺估值”分开显示，估值齐了也要写。
          <div className="grid gap-1.5 p-3">
            <InsufficientState title={`历史不足，${activeDef || activeCustom ? '这个方案' : '这些条件'}暂时选不出股票`}
              missing={data.historyLacking}
              impact="结果为空不代表没有符合条件的股票；不用多年历史的条件（涨跌幅、均线、成交额、市值、市盈率等）现在就能筛"
              remedy="不用操作，后台补完后自动可用"
              eta={historyEta || undefined}
              secondary={{ label: '查看进度', href: '#/today' }} />
          </div>
        ) : missingGap ? (
          <div className="grid gap-1.5 p-3">
            <InsufficientState {...gapState(missingGap)} />
            {missingGap.need === 'valuation' && valuationFill.notice && <p className="muted m-0 text-xs" role="status">{valuationFill.notice}</p>}
          </div>
        ) : data?.historyPending ? (
          <p className="muted m-0 px-3 pt-2 text-xs" role="status" title={historyLacking}>
            历史还在补{historyEta ? `，${historyEta}` : ''}：回测、历史截面和近 5 年估值分位要等补完。
          </p>
        ) : null}
        {!missingGap && partialGaps.map((g) => (
          <p key={g.need} className="m-0 border-b border-[var(--line)] px-4 py-2 text-xs text-[var(--ink-2)]" role="note">
            {DATA_NEED_TEXT[g.need].label}只覆盖 {g.covered.toLocaleString()} / {g.total.toLocaleString()} 只{g.need === 'fundamentals' ? '（市值前 300 与自选、持仓）' : ''}，用到{DATA_NEED_TEXT[g.need].fields}的条件只在这些股票里筛。
          </p>
        ))}
        {((noMarketData || thinPool) && !isBacktest && allItems.length === 0) || missingGap || data?.historyLacking ? null : noMarketData ? (
          <EmptyState
            title={isBacktest ? `${f.asOf} 没有本地行情截面` : '尚未同步行情'}
            hint={isBacktest ? '换一个交易日，或先同步覆盖该日期的全市场日线。' : '选股基于本地全市场日线与估值截面，首次使用请先同步全市场个股，完成后本页自动刷新。'}
            action={{ label: '去数据同步', href: '#/data' }}
          />
        ) : <div className="p-4 pb-0" data-ux-block="screener-result"><DataTable rows={pageItems} columns={screenerColumns} rowKey={(r) => `${r.kind}-${r.code}`} storageKey={SCREENER_TABLE_KEY} empty={resultEmpty} onRowClick={(r) => { location.hash = `#/quote/${r.kind}/${r.code}` }} sortKey={isRanked ? 'compositeScore' : needed.includes(f.sort) ? neededKey(f.sort) : f.sort} sortDir={isRanked ? 'desc' : f.desc === '1' ? 'desc' : 'asc'} onSortChange={toggleSort} /></div>}
        {/* 分页条 */}
        {allItems.length > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--line)] bg-[var(--bg-subtle)] px-4 py-2.5 text-xs text-[var(--ink-2)]">
            <span className="mono">
              显示 {(curPage - 1) * pageSize + 1}–{Math.min(curPage * pageSize, allItems.length)} / 共 {allItems.length} 条
              {data && data.total > allItems.length ? `（总命中 ${data.total} 条，按当前排序取前 ${f.limit} 条）` : ''}
              {live && pageSize > 25 ? ' · 现价只订阅本页前 25 只' : ''}
            </span>
            <div className="flex items-center gap-2">
              <select
                className="h-7 rounded-md border border-[var(--line-strong)] bg-[var(--panel)] px-2 text-xs text-[var(--ink)]"
                value={pageSize}
                onChange={(e) => {
                  setPageSize(Number(e.target.value))
                  setPage(1)
                }}
              >
                <option value={25}>25 条/页</option>
                <option value={50}>50 条/页</option>
                <option value={100}>100 条/页</option>
              </select>
              <button
                type="button"
                className="btn h-7 px-2 text-xs"
                disabled={curPage <= 1}
                aria-label="上一页"
                onClick={() => setPage((p) => Math.max(1, p - 1))}
              >
                <ChevronLeft className="h-3.5 w-3.5" />
              </button>
              <span className="mono px-1">
                {curPage} / {totalPages}
              </span>
              <button
                type="button"
                className="btn h-7 px-2 text-xs"
                disabled={curPage >= totalPages}
                aria-label="下一页"
                onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
              >
                <ChevronRight className="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        )}
      </section>
    </div>
  )
}
