import { useCallback, useEffect, useMemo, useState } from 'react'
import { Info } from 'lucide-react'
import { api, ApiError, type SimAttribution, type SimOrder, type SimView } from '../../api'
import EChart, { type EChartsOption } from '../../EChart'
import { bigNum, fmtNumber, money, signedMoney, signedPct } from '../../fmt'
import { useChartTheme } from '../../hooks/useChartTheme'
import DataTable, { type DataColumn } from '../../ui/DataTable'
import { SecName } from '../../ui/SecName'
import { simQuoteHash } from '../../quoteTargets'
import { HoverTip } from '../../ui/Term'
import { HelpTip } from '../../ui/HelpTip'
import { AIInsightCard } from '../../ui/AIInsight'
import { AIDiagnosePortfolioButton } from '../../ui/AIWorkflowButtons'
import { EmptyState, ErrorState } from '../../ui/StateViews'
import { SimJournalPanel, SimReview, useSimJournal, type JournalState } from './SimJournal'
import { attributionAxisLabel } from './simHoldings'
import { escapeHtml } from '../../ui/escapeHtml'
import { orderSourceLabel, type SourcedOrder } from './portfolioModel'
import { REVIEW_RANGES, reviewPeriod, type ReviewRange } from './reviewRange'
import { ReviewTotals } from './ReviewTotals'

const STATUS: Record<string, [string, string]> = {
  pending: ['待成交', 'tag-warn'],
  filled: ['已成交', 'tag-ok'],
  rejected: ['已拒绝', 'tag-bad'],
  expired: ['已过期', 'tag-muted'],
  canceled: ['已撤单', 'tag-muted'],
}
const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })

/**
 * v6 W5（方案 6.5）：“复盘”分段，从上到下：净值与超额 → 复盘医生一句话（全页唯一的“AI 复盘医生”按钮）→ 收益归因（只留图加悬停）
 * → 交易记录（委托表，来源列写策略名）→ 行为统计（有卖出后才显示）。
 */
export default function ReviewTab({ view, reload, onError }: { view: SimView; reload: () => void; onError: (message: string) => void }) {
  const a = view.account
  const journal = useSimJournal(a.id, view.orders)
  const [range, setRange] = useState<ReviewRange>('all')
  const [contributions, setContributions] = useState<HTMLDetailsElement | null>(null)
  const period = useMemo(() => reviewPeriod(view, range), [view, range])
  const name = useCallback((code: string) => view.names[code] ?? '', [view.names])
  const showContributions = contributions ? () => {
    contributions.open = true
    contributions.querySelector('summary')?.focus({ preventScroll: true })
    contributions.scrollIntoView({ block: 'center' })
  } : undefined
  return (
    <>
      <NavPanel period={period} onRange={setRange} onShow={showContributions} />
      <div className="ph-doctor" data-ux-block="review-doctor">
        {/* v4 P16（方案 7.7）：“复盘医生”结论卡：持仓风险、集中度与排雷规则一句话，没配模型时是规则摘要；数字的出处在“依据”里。
            “AI 复盘医生”按钮放在这张卡标题行的右侧（评审 #122 第 6 条），不再单独悬在两块之间。 */}
        <AIInsightCard kind="portfolio_doctor" subject={String(a.id)} title="复盘医生：持仓风险一句话" />
        <span className="ph-doctor-action"><AIDiagnosePortfolioButton accountId={a.id} className="btn-ghost" /></span>
      </div>
      {!period.empty && <AttributionChart key={`${a.id}-${range}-${view.replayVersion}`} view={view} period={period} detailsRef={setContributions} />}
      <Orders key={a.id} orders={view.orders ?? []} name={name} accountId={a.id} journal={journal} onChanged={reload} onError={onError} />
      <SimJournalPanel key={`j-${a.id}`} data={journal.data} error={journal.error} />
    </>
  )
}

type Period = ReturnType<typeof reviewPeriod>
function NavPanel({ period, onRange, onShow }: { period: Period; onRange: (range: ReviewRange) => void; onShow?: () => void }) {
  const chartTheme = useChartTheme()
  const { curve, bench, base, baseDate, range, ret, benchRet, excess } = period
  const option = useMemo<EChartsOption | null>(() => {
    if (curve.length < 2) return null
    const ink = chartTheme.css('--ink-2'), inkMain = chartTheme.css('--ink'), line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    return {
      animation: false,
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        valueFormatter: (v: unknown) => (typeof v === 'number' ? fmtNumber(v, 4) : String(v)),
      },
      legend: { top: 0, left: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
      grid: { left: 54, right: 24, top: 34, bottom: 50 },
      xAxis: { type: 'category', data: curve.map((p) => p.date), boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisTick: { show: false }, axisLabel: { color: ink, fontSize: 11 } },
      yAxis: { type: 'value', scale: true, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
      dataZoom: [{ type: 'inside' }, { type: 'slider', height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink } }],
      series: [
        { name: '账户净值', type: 'line', data: curve.map((p) => base > 0 ? p.equity / base : null), showSymbol: false, lineStyle: { width: 2, color: chartTheme.css('--accent') }, itemStyle: { color: chartTheme.css('--accent') } },
        { name: '沪深300', type: 'line', data: bench.map((b) => (bench[0] > 0 && b > 0 ? b / bench[0] : null)), showSymbol: false, lineStyle: { width: 1.3, color: ink }, itemStyle: { color: ink } },
      ],
    }
  }, [curve, bench, base, chartTheme])
  return (
    <section className="panel chart-panel" aria-label="净值与超额" data-ux-block="review-curve">
      <div className="panel-head flex-wrap gap-2">
        <strong><HoverTip tip={`按${baseDate ? baseDate + ' 收盘总资产' : '开户资金'}计算。超额为账户收益率减去同期沪深300 价格指数收益率，不含指数分红。滑块只缩放曲线。`}>净值与超额</HoverTip></strong>
        <HelpTip helpKey="review-curve" label="净值与超额" />
        <div className="flex gap-1" role="group" aria-label="复盘区间">
          {(Object.keys(REVIEW_RANGES) as ReviewRange[]).map(k => <button key={k} type="button" aria-pressed={range === k}
            className={`btn h-8 px-2 text-xs ${range === k ? 'btn-primary' : 'btn-ghost'}`} onClick={() => onRange(k)}>{REVIEW_RANGES[k]}</button>)}
        </div>
        {!period.empty && <span className="mono flex flex-wrap gap-x-3 text-xs">
          <span>{range === 'all' ? '总' : REVIEW_RANGES[range]}收益 {signedPct(ret, 2)}</span>
          <span>沪深300 {signedPct(benchRet, 2)}</span><span>超额 {signedPct(excess, 2)}</span>
        </span>}
      </div>
      {!period.empty && <ReviewGap key={range} period={period} onShow={onShow} />}
      {period.empty ? <p role="status" className="muted px-4 text-sm">{period.calendarIssue || `${REVIEW_RANGES[range]}还没有可回放的收盘数据。`}</p> : option ? <EChart option={option} height={280} />
        : <EmptyState className="py-6" title="净值曲线还没有两天的数据" hint="账户从起始日开始逐日回放，满两个交易日后出现曲线。" action={null} />}
    </section>
  )
}

function points(value: number) {
  const magnitude = (Math.abs(value) * 100).toFixed(2)
  return magnitude === '0.00' ? magnitude : (value > 0 ? '+' : '−') + magnitude
}

export function ReviewGap({ period, onShow }: { period: Period; onShow?: () => void }) {
  const [open, setOpen] = useState(false)
  const { split, excess } = period
  if ('reason' in split) return <details className="muted px-3 pb-2 text-xs">
    <summary className="w-fit cursor-pointer py-1">暂无法拆解超额</summary>
    {split.reason}
  </details>
  if (excess == null) return null
  const gap = Math.abs(excess) * 100
  const result = gap < 1e-10 ? '与沪深300 持平'
    : `${excess > 0 ? '领先' : '落后'} ${gap < .005 ? '不足 0.01' : gap.toFixed(2)} 个百分点`
  const other = `其余 ${points(split.other)}`
  return <div className="flex flex-wrap items-center gap-x-4 px-3 pb-2 text-xs">
    <button type="button" className="inline-flex cursor-pointer items-center gap-1 border-0 bg-transparent py-1 pl-0 text-inherit max-sm:basis-full"
      aria-expanded={open} onClick={() => setOpen(!open)}>
      {result}<Info size={13} aria-hidden="true" />
    </button>
    <div className="flex flex-wrap items-center gap-x-4">
      <span>仓位影响 {points(split.position)}</span>
      {onShow ? <button type="button" className="cursor-pointer border-0 bg-transparent px-0 py-1 text-[var(--accent)] hover:underline"
        aria-label={`${other}，查看逐票贡献`} onClick={onShow}>{other} ›</button> : <span>{other}</span>}
    </div>
    {open && <p className="muted m-0 basis-full py-1">
      同仓位沪深300 {signedPct(split.weighted, 2)}。按前一收盘的持仓比例逐日计算并复利，现金收益按零计。
      仓位影响为同仓位收益减去指数收益，其余为账户收益减去同仓位收益，含标的差异、交易、成本及估值差异。各项分别四舍五入，合计可能差 0.01 个百分点。
    </p>}
  </div>
}

/** 收益归因（方案 6.5：表里的数已经在持仓表的浮动盈亏列，这里只留图，数字放在悬停里）。纵轴写“名称 + 代码”。 */
function AttributionChart({ view, period, detailsRef }: { view: SimView; period: Period; detailsRef: (node: HTMLDetailsElement | null) => void }) {
  const [result, setResult] = useState<SimAttribution>()
  const [error, setError] = useState('')
  const chartTheme = useChartTheme()
  const accountId = view.account.id
  useEffect(() => {
    let active = true
    setResult(undefined)
    setError('')
    api.simAttribution(accountId, period.from).then((data) => {
      if (!active) return
      if (data.asOf !== view.state.asOf || Math.abs(data.baseEquity - period.base) >= .005 || Math.abs(data.equity - view.state.equity) >= .005) {
        setError('账户数据已变化，请刷新后查看同一区间的归因')
      } else setResult(data)
    }, (e: Error) => { if (active) setError(e.message) })
    return () => { active = false }
  }, [accountId, view.orders, view.state.asOf, view.state.equity, period.from, period.base])
  const net = (row: SimAttribution['items'][number]) => row.realized + row.unrealized
  const option = useMemo<EChartsOption | undefined>(() => {
    if (!result?.items.length) return
    const rows = [...result.items].sort((a, b) => Math.abs(net(b)) - Math.abs(net(a))).slice(0, 12).reverse()
    const ink = chartTheme.css('--ink-2')
    return {
      animation: false, grid: { left: 96, right: 24, top: 8, bottom: 28 },
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        textStyle: { color: chartTheme.css('--ink'), fontSize: 12 },
        formatter: (params: unknown) => {
          const p = (Array.isArray(params) ? params[0] : params) as { dataIndex: number }
          const row = rows[p?.dataIndex ?? 0]
          if (!row) return ''
          const label = [row.name || view.names[row.code], row.code].filter(Boolean).join(' ')
          const parts = [`净盈亏 ${signedMoney(net(row))} 元`, `浮盈变动 ${signedMoney(row.unrealized)}`]
          if (row.sales > 0) parts.push(`已实现 ${signedMoney(row.realized)}`, `卖出胜率 ${row.winRate == null ? '—' : `${fmtNumber(row.winRate * 100, 1)}%（${row.sales} 笔）`}`)
          parts.push(`佣金 ${money(row.commission)}${row.stampDuty ? ` · 印花税 ${money(row.stampDuty)}` : ''}`)
          if (row.contribution != null) parts.push(`贡献 ${signedPct(row.contribution, 1)}`)
          // 名称来自本地证券表，仍按纯文本拼接（ECharts 的 tooltip 是 HTML，先转义）。
          return [label, ...parts].map(escapeHtml).join('<br/>')
        },
      },
      xAxis: {
        type: 'value', splitNumber: 2, scale: false,
        axisLabel: { color: ink, hideOverlap: true, formatter: (v: number) => bigNum(v, 2) },
        splitLine: { lineStyle: { color: chartTheme.css('--line'), type: 'dashed' } },
      },
      yAxis: {
        type: 'category', data: rows.map((row) => attributionAxisLabel(row.code, row.name || view.names[row.code])),
        axisLabel: { color: ink, lineHeight: 13, rich: { code: { color: chartTheme.css('--ink-3'), fontSize: 10, fontFamily: chartTheme.css('--font-mono') || 'monospace' } } },
      },
      series: [{ name: '净盈亏', type: 'bar', data: rows.map((row) => ({ value: net(row), itemStyle: { color: chartTheme.css(net(row) >= 0 ? '--cn-up' : '--cn-down') } })) }],
    }
  }, [result, chartTheme, view.names])
  return (
    <section className="panel overflow-hidden" aria-label="持仓收益归因" data-ux-block="review-attribution">
      <div className="panel-head">
        <strong>收益归因</strong>
        <HelpTip helpKey="review-attribution" label="收益归因" />
        {result?.asOf && <span className="muted text-xs">{period.from ? period.from + ' 至 ' : '截至 '}{result.asOf} · 净盈亏 {signedMoney(result.equity - result.baseEquity)} 元</span>}
      </div>
      {error ? <ErrorState error={error} className="m-3" /> : result && option ? (
        <div className="px-3 pb-2">
          {result.items.length > 12 && <p className="muted m-0 text-xs">只画净盈亏绝对值最高的 12 只。</p>}
          <EChart option={option} height={Math.max(120, Math.min(12, result.items.length) * 26 + 36)} />
        </div>
      ) : <p className="muted px-4 text-sm" role="status">{result ? '区间内没有持仓和成交。' : '正在回放账户成交…'}</p>}
      {result && <ReviewTotals result={result} accountId={accountId} detailsRef={detailsRef} />}
    </section>
  )
}

/** 交易记录（原“委托”表）：来源列写“手工 / 调仓 / 策略名”；撤单与每笔复盘照旧。 */
function Orders({ orders, name, accountId, journal, onChanged, onError }: { orders: SimOrder[]; name: (c: string) => string; accountId: number; journal: JournalState; onChanged: () => void; onError: (s: string) => void }) {
  const [reviewId, setReviewId] = useState<number>()
  const list = [...(orders ?? [])].reverse() as SourcedOrder[]
  const cancel = useCallback(async (o: SimOrder) => {
    try {
      await api.cancelSimOrder(accountId, o.id)
      onChanged()
    } catch (e) {
      onError(e instanceof ApiError ? e.message : String(e))
    }
  }, [accountId, onChanged, onError])
  const columns = useMemo<DataColumn<SourcedOrder>[]>(() => [
    { key: 'id', label: '#', render: (o) => <span className="mono muted">{o.id}</span>, sortValue: (o) => o.id },
    { key: 'placed', label: '提交', render: (o) => <span className="mono nowrap">{o.placedDate}</span>, sortValue: (o) => o.placedDate },
    { key: 'security', label: '证券', render: (o) => <SecName code={o.code} name={name(o.code)} kind={o.kind} href={simQuoteHash(o, accountId)} /> },
    { key: 'side', label: '方向', render: (o) => <span className={o.side === 'buy' ? 'up' : 'down'}>{o.side === 'buy' ? '买入' : '卖出'}</span> },
    { key: 'qty', label: '数量', render: (o) => qtyText(o.qty), sortValue: (o) => o.qty, className: 'num mono' },
    { key: 'status', label: '状态', render: (o) => { const [label, cls] = STATUS[o.status] ?? [o.status, 'tag-muted']; return <><span className={`tag ${cls}`}>{label}</span>{o.reason && <div className="muted small">{o.reason}</div>}</> } },
    // 未成交的委托没有成交价、金额与费用：留空而不是用“—”占位，状态列已说明原因。
    { key: 'fillDate', label: '成交', render: (o) => o.fillDate || (o.status === 'pending' ? <span className="muted">待撮合</span> : '') },
    { key: 'price', label: '成交价', render: (o) => o.status === 'filled' ? fmtNumber(o.fillPrice ?? 0, 3) : '', sortValue: (o) => o.fillPrice, className: 'num mono' },
    { key: 'amount', label: '金额', render: (o) => o.status === 'filled' ? money(o.amount ?? 0) : '', sortValue: (o) => o.amount, className: 'num mono' },
    { key: 'fee', label: '费用', render: (o) => o.status === 'filled' ? money(o.fee ?? 0) : '', sortValue: (o) => o.fee, className: 'num mono' },
    { key: 'source', label: '来源 / 说明', render: (o) => <><span className={o.strategyName ? 'text-[var(--accent)]' : 'muted'}>{orderSourceLabel(o)}</span>{o.note && <div className="muted">{o.note}</div>}</> },
    { key: 'actions', label: '操作 / 复盘', render: (o) => (
      <div onClick={(e) => e.stopPropagation()}>
        {o.status === 'pending' && <button className="btn btn-ghost" onClick={() => cancel(o)}>撤单</button>}
        {o.status === 'filled' && <>
          <button type="button" className="btn btn-ghost" aria-expanded={reviewId === o.id}
            onClick={() => setReviewId(reviewId === o.id ? undefined : o.id)}>{reviewId === o.id ? '收起复盘' : '复盘'}</button>
          {reviewId !== o.id && o.reviewTags && <div className="small">{o.reviewTags.replaceAll(',', ' · ')}</div>}
          {reviewId !== o.id && o.reviewNote && <div className="muted small whitespace-pre-wrap break-words max-w-60">{o.reviewNote}</div>}
        </>}
      </div>
    ) },
  ], [accountId, cancel, name, reviewId])
  return (
    <section className="panel" aria-label="交易记录" data-ux-block="review-orders">
      <div className="panel-head">
        <strong><HoverTip tip="委托只新增、不删除；未成交的可以撤单">交易记录</HoverTip></strong>
        <HelpTip helpKey="review-orders" label="交易记录" />
        <span className="muted mono text-xs">全部区间 · {orders.length} 笔</span>
      </div>
      {list.length === 0 ? <EmptyState title="还没有委托" hint="所有委托都先经过模拟盘风控检查。" action={null} /> : (
        <div className="ph-orders-scroll">
          <DataTable rows={list} columns={columns} rowKey={(o) => o.id} storageKey="sim-orders"
            expanded={reviewId == null ? undefined : {
              key: reviewId,
              render: (o) => <SimReview accountId={accountId} order={o} name={name(o.code)} journal={journal} onClose={() => setReviewId(undefined)} onSaved={onChanged} />,
            }} />
        </div>
      )}
    </section>
  )
}
