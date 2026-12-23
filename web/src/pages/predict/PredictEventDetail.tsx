import { useEffect, useMemo, useState } from 'react'
import { escapeHtml, markPointNameTooltip } from '../../ui/escapeHtml'
import { startVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { ArrowLeft, ExternalLink, Star } from 'lucide-react'
import { api, type Book, type BookSnap, type PMEvent, type PMMarket, type PMSignal, type PricePoint } from '../../api'
import { bjAxisLabel, bjDateTime, fmtNumber } from '../../fmt'
import EChart, { type EChartsOption } from '../../EChart'
import { useChartTheme } from '../../hooks/useChartTheme'
import { OrderTicket } from './PMSim'
import { NotesBox } from '../../NotesBox'
import { useToast } from '../../ui/Feedback'
import { useLatest } from '../../hooks/useLatest'
import { Outcome, cents, noPrices, noSnaps, secs, usd, when } from './predictShared'
import { safeExternalURL } from '../../newsLogic'
export default function EventDetail({ slug }: { slug: string }) {
  const [ev, setEv] = useState<PMEvent | null>(null)
  const [watched, setWatched] = useState(false)
  const [mi, setMi] = useState(0)
  const [oi, setOi] = useState(0)
  const [priceData, setPriceData] = useState<{ token: string; points: PricePoint[]; source: string } | null>(null)
  const [bookData, setBookData] = useState<{ token: string; book: Book } | null>(null)
  const [snapData, setSnapData] = useState<{ token: string; snaps: BookSnap[] } | null>(null)
  const [evSignals, setEvSignals] = useState<PMSignal[]>([])
  const [evOrders, setEvOrders] = useState<{ id: number; accountName: string; time: string; outcome: number; outcomeName: string; side: string; shares: number; gross: number; avgPrice: number }[]>([])
  const [presetLimit, setPresetLimit] = useState<{ cents: string; side?: 'buy' | 'sell'; seq: number } | null>(null)
  const [error, setError] = useState('')
  const chartTheme = useChartTheme()
  const toast = useToast()
  const eventRequest = useLatest()
  const pricesRequest = useLatest()
  const bookRequest = useLatest()
  const snapsRequest = useLatest()

  useEffect(() => {
    const task = eventRequest.start()
    api.pmEvent(slug, task.signal).then(
      (r) => {
        if (!task.current()) return
        setEv(r.event)
        setWatched(r.watched)
      },
      (e: Error) => { if (task.current()) setError(e.message) },
    )
    api.pmEventMarkers(slug, task.signal).then(
      (r) => {
        if (!task.current()) return
        setEvSignals(r.signals ?? [])
        setEvOrders(r.orders ?? [])
      },
      () => {},
    )
    return eventRequest.cancel
  }, [slug, eventRequest])

  const m: PMMarket | undefined = ev?.markets[mi]
  const token = m?.tokens[oi]
  const firstToken = m?.tokens[0]
  const prices = priceData && priceData.token === token ? priceData : null
  const points = prices?.points ?? noPrices
  const priceSrc = prices?.source ?? ''
  const book = bookData && bookData.token === token && !m?.closed ? bookData.book : null
  const snaps = snapData && snapData.token === firstToken ? snapData.snaps : noSnaps

  useEffect(() => {
    if (!m || !token) return
    const task = pricesRequest.start()
    setError('')
    const start = secs(m.start)
    const end = secs(m.end)
    const span = end - start
    const short = span > 0 && span <= 86400 && start > 0
    const to = m.closed && end > 0 ? end : 0
    const req = short
      ? api.pmPrices(token, start - span, end, 1, task.signal)
      : api.pmPrices(token, to ? to - 7 * 86400 : 0, to, 0, task.signal)
    req.then(
      (r) => {
        if (task.current()) setPriceData({ token, ...r })
      },
      (e: Error) => { if (task.current()) setError(e.message) },
    )
    return pricesRequest.cancel
  }, [m, token, pricesRequest])

  useEffect(() => {
    if (!m || !token || m.closed) return
    const task = bookRequest.start()
    const get = async () => {
      try {
        const book = await api.pmBook(token, task.signal)
        if (task.current()) setBookData({ token, book })
      } catch {
        if (task.current()) setBookData(null)
      }
    }
    // P9-B4：盘口 5s 轮询在后台标签页暂停，切回前台立即刷新。
    const poller = startVisibilityPoll(get, 5000, { immediate: true })
    return () => { bookRequest.cancel(); poller.stop() }
  }, [m, token, bookRequest])

  useEffect(() => {
    if (!m || !firstToken) return
    const start = secs(m.start)
    const end = secs(m.end)
    const span = end - start
    if (!(span > 0 && span <= 86400 && start > 0)) return
    const task = snapsRequest.start()
    const get = async () => {
      try {
        const snaps = await api.pmBooks(firstToken, (start - span) * 1000, end * 1000, task.signal)
        if (task.current()) setSnapData({ token: firstToken, snaps })
      } catch {
        if (task.current()) setSnapData(null)
      }
    }
    if (m.closed) {
      void get()
      return () => snapsRequest.cancel()
    }
    const poller = startVisibilityPoll(get, 10000, { immediate: true })
    return () => { snapsRequest.cancel(); poller.stop() }
  }, [m, firstToken, snapsRequest])

  const option = useMemo<EChartsOption | null>(() => {
    if (points.length === 0 && snaps.length === 0) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const accent = chartTheme.css('--accent')
    const side = (x: BookSnap, bid: boolean) => {
      const l = oi === 0 ? (bid ? x.bids[0] : x.asks[0]) : bid ? x.asks[0] : x.bids[0]
      return l ? (oi === 0 ? l.price : 1 - l.price) : null
    }
    const withGaps = (bid: boolean) =>
      snaps.flatMap((x, i) =>
        i > 0 && x.t - snaps[i - 1].t > 15000
          ? [
              [snaps[i - 1].t + 1, null],
              [x.t, side(x, bid)],
            ]
          : [[x.t, side(x, bid)]],
      )
    const bookSeries =
      snaps.length === 0
        ? []
        : (
            [
              ['买一', true, chartTheme.css('--us-up') || chartTheme.ok],
              ['卖一', false, chartTheme.css('--us-down') || chartTheme.bad],
            ] as const
          ).map(([name, bid, color]) => ({
            name,
            type: 'line' as const,
            step: 'end' as const,
            showSymbol: false,
            connectNulls: false,
            data: withGaps(bid),
            lineStyle: { width: 1.2, color },
            itemStyle: { color },
          }))
    const marks =
      m && secs(m.start) > 0 && secs(m.end) - secs(m.start) <= 86400
        ? [{ xAxis: secs(m.start) * 1000, label: { formatter: '开始计价', color: ink } }]
        : []
    const sigMarks = evSignals
      .filter((s) => !m || s.conditionId === m.conditionId)
      .map((s) => {
        const y = s.outcome === oi ? s.ask : 1 - s.ask
        const same = s.outcome === oi
        return {
          coord: [s.t, y],
          symbol: 'triangle',
          symbolSize: 10,
          itemStyle: { color: same ? chartTheme.accent : chartTheme.ink3 },
          label: { show: false },
          name: `策略信号 ${s.outcome === 0 ? 'Up' : 'Down'} · P ${fmtNumber(s.p * 100,1)}% / 卖一 ${fmtNumber(s.ask * 100,1)}¢ / Edge +${fmtNumber(s.edge * 100,1)}¢`,
        }
      })
    const ordMarks = evOrders.map((o) => {
      const y = o.outcome === oi ? o.avgPrice : 1 - o.avgPrice
      return {
        coord: [new Date(o.time).getTime(), y],
        symbol: 'diamond',
        symbolSize: 11,
        itemStyle: { color: o.side === 'buy' ? chartTheme.warn : chartTheme.bad },
        label: { show: false },
        name: `模拟成交 [${o.accountName}] ${o.side === 'buy' ? '买入' : '卖出'} ${o.outcomeName} ${fmtNumber(o.shares,1)}份 @ ${fmtNumber(o.avgPrice * 100,1)}¢`,
      }
    })
    const allMarkPoints = [...sigMarks, ...ordMarks]
    return {
      animation: false,
      grid: { left: 54, right: 24, top: 32, bottom: 56 },
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        valueFormatter: (v: unknown) => (typeof v === 'number' ? cents(v) : '—'),
      },
      xAxis: {
        type: 'time',
        axisLine: { lineStyle: { color: line } },
        axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => bjAxisLabel(v, true) },
        // tooltip 标题取自 axisPointer 标签，ECharts 默认按浏览器时区格式化，这里也按北京时间。
        axisPointer: { label: { formatter: (p: { value: unknown }) => bjDateTime(Number(p.value), { year: false, seconds: false }) } },
      },
      yAxis: {
        type: 'value',
        min: (v: { min: number }) => Math.max(0, Math.floor((v.min - 0.03) * 20) / 20),
        max: (v: { max: number }) => Math.min(1, Math.ceil((v.max + 0.03) * 20) / 20),
        splitNumber: 5,
        splitLine: { lineStyle: { color: line, type: 'dashed' } },
        axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${Math.round(v * 100)}¢` },
      },
      dataZoom: [
        { type: 'inside' },
        // 拖动手柄时两端的标签：ECharts 默认按浏览器时区格式化，这里也按北京时间。
        { type: 'slider', height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink }, labelFormatter: (v: number) => bjDateTime(v, { year: false }) },
      ],
      series: [
        {
          name: m?.outcomes[oi] ?? '',
          type: 'line',
          step: 'end',
          showSymbol: false,
          data: points.map((p) => [p.t * 1000, p.p]),
          lineStyle: { width: 2, color: accent },
          itemStyle: { color: accent },
          markLine: marks.length ? { symbol: 'none', lineStyle: { color: ink, type: 'dashed' }, data: marks } : undefined,
          markPoint: allMarkPoints.length
            ? {
                data: allMarkPoints,
                tooltip: {
                  formatter: markPointNameTooltip,
                },
              }
            : undefined,
        },
        ...bookSeries,
      ],
      legend: bookSeries.length ? { top: 0, left: 54, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 } : undefined,
    }
  }, [points, snaps, evSignals, evOrders, m, oi, chartTheme])

  const toggleWatch = () => {
    const p = watched ? api.pmUnwatch(slug) : api.pmWatch(slug)
    p.then(() => setWatched(!watched), (e: Error) => setError(e.message))
  }

  const bestBid = book?.bids[0]?.price
  const bestAsk = book?.asks[0]?.price
  const open = ev?.markets.filter((x) => !x.closed) ?? []
  const sums =
    ev?.negRisk && open.length > 1
      ? {
          ask: open.reduce((a, x) => a + x.bestAsk, 0),
          bid: open.reduce((a, x) => a + x.bestBid, 0),
          askOk: open.every((x) => x.bestAsk > 0),
          bidOk: open.every((x) => x.bestBid > 0),
        }
      : null

  const bookRows = book ? Math.min(12, Math.max(book.bids.length, book.asks.length)) : 0
  const maxBookSize = book
    ? Math.max(1, ...book.bids.slice(0, 12).map((x) => x.size), ...book.asks.slice(0, 12).map((x) => x.size))
    : 1

  // 实时盘口累计深度图（买盘绿色累计阶梯 vs 卖盘红色累计阶梯）
  const depthOption = useMemo<EChartsOption | null>(() => {
    if (!book || (book.bids.length === 0 && book.asks.length === 0)) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const bidColor = chartTheme.css('--us-up') || chartTheme.ok
    const askColor = chartTheme.css('--us-down') || chartTheme.bad

    // bids 按价格降序，累计后反转为升序方便在左半边递增→向中间汇合
    const bidsSorted = [...book.bids].slice(0, 15).sort((a, b) => b.price - a.price)
    let cumB = 0
    const bidPts = bidsSorted
      .map((l) => {
        cumB += l.size
        return [+fmtNumber(l.price * 100,1), Math.round(cumB)] as [number, number]
      })
      .reverse()

    const asksSorted = [...book.asks].slice(0, 15).sort((a, b) => a.price - b.price)
    let cumA = 0
    const askPts = asksSorted.map((l) => {
      cumA += l.size
      return [+fmtNumber(l.price * 100,1), Math.round(cumA)] as [number, number]
    })

    const allPrices = [...bidPts.map((p) => p[0]), ...askPts.map((p) => p[0])]
    if (allPrices.length === 0) return null
    const xMin = Math.max(0, Math.floor(Math.min(...allPrices) - 1))
    const xMax = Math.min(100, Math.ceil(Math.max(...allPrices) + 1))

    return {
      animation: false,
      grid: { left: 46, right: 14, top: 14, bottom: 26 },
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 11.5 },
        formatter: (params: unknown) => {
          const arr = Array.isArray(params) ? params : [params]
          const p = arr[0] as { seriesName: string; value: [number, number] } | undefined
          if (!p) return ''
          return `${escapeHtml(p.seriesName)}<br/>价格 <b>${p.value[0]}¢</b> · 累计深度 <b>${p.value[1].toLocaleString()}</b> 份`
        },
      },
      xAxis: {
        type: 'value',
        min: xMin,
        max: xMax,
        axisLine: { lineStyle: { color: line } },
        splitLine: { show: false },
        axisLabel: { color: ink, fontSize: 10.5, formatter: (v: number) => `${v}¢` },
      },
      yAxis: {
        type: 'value',
        splitNumber: 3,
        splitLine: { lineStyle: { color: line, type: 'dashed' } },
        axisLabel: { color: ink, fontSize: 10.5, formatter: (v: number) => (v >= 1000 ? `${fmtNumber(v / 1000,1)}k` : `${v}`) },
      },
      series: [
        {
          name: '买盘累计 (Bid)',
          type: 'line',
          step: 'start',
          showSymbol: false,
          data: bidPts,
          lineStyle: { width: 1.8, color: bidColor },
          itemStyle: { color: bidColor },
          areaStyle: { color: bidColor, opacity: 0.16 },
        },
        {
          name: '卖盘累计 (Ask)',
          type: 'line',
          step: 'end',
          showSymbol: false,
          data: askPts,
          lineStyle: { width: 1.8, color: askColor },
          itemStyle: { color: askColor },
          areaStyle: { color: askColor, opacity: 0.16 },
        },
      ],
    }
  }, [book, chartTheme])

  const pickLevel = (price: number, side: 'buy' | 'sell') => {
    const c = fmtNumber(price * 100,1)
    setPresetLimit({ cents: c, side, seq: Date.now() })
    toast.info(`已填入${side === 'buy' ? '买入' : '卖出'}限价 ${c}¢`)
  }

  return (
    <div className="page">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <a
            href="#/predict"
            className="mb-1.5 inline-flex items-center gap-1 text-xs font-medium text-[var(--accent)] no-underline hover:underline"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            返回预测市场
          </a>
          <h1 className="m-0">{ev?.title ?? slug}</h1>
          {ev && (
            <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-[var(--ink-2)]">
              <span className={`tag ${ev.closed ? 'tag-muted' : 'tag-ok'}`}>
                {ev.closed ? '已结束' : `截止 ${bjDateTime(ev.end)} 北京`}
              </span>
              {/* v5 W5：Polymarket 的事件标题用美东时间（如 9:40PM ET），本页其余时间都是北京时间，两处都标出来。 */}
              {/\bET\b/.test(ev.title) && <span className="tag tag-muted" title="标题里的时间是 Polymarket 原文的美东时间（ET）">标题为美东时间</span>}
              <span className="mono">成交额 {usd(ev.volume)}</span>
              <span>·</span>
              <span className="mono">24h {usd(ev.volume24h)}</span>
              {!ev.closed && <>
                <span>·</span>
                <span className="mono">流动性 {usd(ev.liquidity)}</span>
              </>}
              {ev.negRisk && <span className="tag tag-cold">互斥多结果</span>}
              {ev.series && <span className="tag tag-muted mono">{ev.series}</span>}
              <a
                className="inline-flex items-center gap-1 text-[var(--accent)] no-underline hover:underline"
                href={safeExternalURL(`https://polymarket.com/event/${ev.slug}`)}
                target="_blank"
                rel="noopener noreferrer"
              >
                Polymarket
                <ExternalLink className="h-3 w-3" />
              </a>
            </div>
          )}
        </div>
        {ev && (
          <button className={watched ? 'btn btn-primary' : 'btn'} onClick={toggleWatch}>
            <Star className={`h-3.5 w-3.5 ${watched ? 'fill-current' : ''}`} />
            {watched ? '已关注' : '关注'}
          </button>
        )}
      </div>

      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}

      {ev && ev.markets.length > 1 && (
        <section className="panel overflow-hidden">
          {sums && (
            <div className="flex flex-wrap items-center gap-2 border-b border-[var(--line)] bg-[var(--bg-subtle)] px-5 py-3 text-xs">
              <strong className="text-[var(--ink)]">Yes 合计</strong>
              <span className="text-[var(--ink-2)]">
                卖一之和 {sums.askOk ? <span className={sums.ask < 1 ? 'warn-text' : 'mono text-[var(--ink)]'}>{cents(sums.ask)}</span> : '不全'}
                （买齐成本）· 买一之和{' '}
                {sums.bidOk ? <span className={sums.bid > 1 ? 'warn-text' : 'mono text-[var(--ink)]'}>{cents(sums.bid)}</span> : '不全'}
                （卖出所得）
              </span>
            </div>
          )}
          <div className="scroll-y">
            <table className="table">
              <thead>
                <tr>
                  <th>市场</th>
                  <th className="num">{ev.markets[0]?.outcomes[0] ?? 'Yes'}</th>
                  <th className="num">买一 / 卖一</th>
                  <th className="num">成交额</th>
                  <th>状态</th>
                </tr>
              </thead>
              <tbody>
                {ev.markets.map((x, i) => (
                  <tr
                    key={x.conditionId}
                    className={i === mi ? 'selected' : ''}
                    onClick={() => {
                      setMi(i)
                      setOi(0)
                    }}
                  >
                    <td className="font-medium">{x.groupTitle || x.question}</td>
                    <td className="num mono">{cents(x.prices[0] ?? 0)}</td>
                    <td className="num mono text-xs">
                      {x.closed ? '—' : `${cents(x.bestBid)} / ${cents(x.bestAsk)}`}
                    </td>
                    <td className="num mono text-xs">{usd(x.volume)}</td>
                    <td>{x.closed ? <Outcome m={x} /> : <span className="muted text-xs">{x.accepting ? '交易中' : '暂停'}</span>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {m && (
        <div className={`grid grid-cols-1 gap-4 xl:items-start ${m.closed ? '' : 'xl:grid-cols-[1fr_390px]'}`}>
          <section className="panel overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--line)] px-5 py-3.5">
              <div className="flex flex-wrap items-center gap-3">
                <strong className="text-sm font-semibold">{m.groupTitle || m.question}</strong>
                <div className="seg">
                  {m.outcomes.map((o, i) => (
                    <button key={o} className={i === oi ? 'on' : ''} onClick={() => setOi(i)}>
                      {o} {cents(m.prices[i] ?? 0)}
                    </button>
                  ))}
                </div>
              </div>
              <span className="flex items-center gap-1.5">
                <span className="tag tag-muted" title="横轴与悬停时间都是北京时间">横轴 北京时间</span>
                {priceSrc && <span className="tag tag-muted">{priceSrc === 'local' ? '本地数据' : `实时 (${priceSrc})`}</span>}
              </span>
            </div>

            <div className="p-3">
              {option ? <EChart option={option} height={360} /> : <div className="empty" style={{ height: 360 }}>暂无价格数据</div>}
            </div>

            <p className="disclaimer border-t border-[var(--line)] px-5 py-3">
              计价 {when(m.start)} → {when(m.end)}（北京时间） · 最小单位 {m.tickSize} · 最小下单 {m.minSize}
              {m.feeRate ? (
                <>
                  {' '}· 吃单手续费 = 股数 × {m.feeRate} × p(1−p)
                  {m.feeExp && m.feeExp !== 1 ? `^${m.feeExp}` : ''}（50¢ 约 {fmtNumber(m.feeRate * 50,1)}%）
                </>
              ) : m.feeType ? (
                <> · 手续费 <span className="mono">{m.feeType}</span></>
              ) : null}
              {ev && ev.priceToBeat !== undefined && ev.priceToBeat > 0 && (
                <> · 起始价 <strong className="mono text-[var(--ink)]">{fmtNumber(ev.priceToBeat,2)}</strong>（Chainlink）</>
              )}
              {snaps.length > 0 && <> · 本地盘口快照 {snaps.length} 条</>}
              {evSignals.length > 0 && <> · 策略信号 {evSignals.length} 条（图上 ▲）</>}
              {evOrders.length > 0 && <> · 模拟成交 {evOrders.length} 笔（图上 ◆）</>}
              {m.winner >= 0 && <> · 结果 <strong className="text-[var(--ink)]">{m.outcomes[m.winner]}</strong></>}
            </p>
            {ev && <OrderTicket slug={ev.slug} m={m} outcome={oi} presetLimit={presetLimit} />}
          </section>

          {/* v5 W5：已关闭的市场没有盘口，订单簿只占一行（评审：“已关闭”的订单簿占了一整块）。 */}
          {m.closed ? (
            <div className="panel flex flex-wrap items-center gap-2 px-4 py-2.5 text-sm" data-ux-block="predict-book-closed" role="status">
              <span className="text-[var(--ink-2)]">市场已关闭</span>
              <span className="text-[var(--ink-3)]">·</span>
              {m.winner >= 0 ? <span>结果 <strong className="text-[var(--ink)]">{m.outcomes[m.winner]}</strong></span> : <span className="text-[var(--ink-2)]">待结算</span>}
            </div>
          ) : (
          <section className="panel overflow-hidden">
            <div className="flex items-center justify-between border-b border-[var(--line)] px-4 py-3.5">
              <div>
                <strong className="text-sm font-semibold">实时订单簿 · {m.outcomes[oi]}</strong>
                <div className="text-[11px] text-[var(--ink-3)]">点击任意档位一键填入限价（绿买 / 红卖）</div>
              </div>
              {bestBid !== undefined && bestAsk !== undefined && (
                <span className="tag tag-muted mono">价差 {cents(bestAsk - bestBid)}</span>
              )}
            </div>
            {!book ? (
              <div className="empty">加载盘口中…</div>
            ) : (
              <>
                {depthOption && (
                  <div className="border-b border-[var(--line)] bg-[var(--bg-subtle)]/40 px-2 pt-2 pb-1">
                    <EChart option={depthOption} height={155} />
                  </div>
                )}
                <div className="divide-y divide-[var(--line)] text-xs mono">
                  <div className="grid grid-cols-4 bg-[var(--bg-subtle)] px-4 py-2 text-[11px] font-medium text-[var(--ink-3)]">
                    <span className="text-right">买价 (Bid)</span>
                    <span className="text-right">买量</span>
                    <span className="text-right">卖价 (Ask)</span>
                    <span className="text-right">卖量</span>
                  </div>
                  {Array.from({ length: bookRows }, (_, i) => {
                    const bid = book.bids[i]
                    const ask = book.asks[i]
                    const bidW = bid ? Math.min(100, (bid.size / maxBookSize) * 100) : 0
                    const askW = ask ? Math.min(100, (ask.size / maxBookSize) * 100) : 0
                    return (
                      <div key={i} className="grid grid-cols-2">
                        <div
                          onClick={() => bid && pickLevel(bid.price, 'sell')}
                          title={bid ? `点击填入卖出限价 ${cents(bid.price)}` : undefined}
                          className={`relative grid grid-cols-2 px-4 py-1.5 ${bid ? 'cursor-pointer hover:bg-[var(--panel-2)]' : ''}`}
                        >
                          <div
                            className="pointer-events-none absolute inset-y-0 right-0 bg-[var(--us-up)]/14"
                            style={{ width: `${bidW}%` }}
                          />
                          <span className="relative text-right font-medium us-up">{bid ? cents(bid.price) : ''}</span>
                          <span className="relative text-right text-[var(--ink-2)]">{bid ? fmtNumber(bid.size,0) : ''}</span>
                        </div>
                        <div
                          onClick={() => ask && pickLevel(ask.price, 'buy')}
                          title={ask ? `点击填入买入限价 ${cents(ask.price)}` : undefined}
                          className={`relative grid grid-cols-2 border-l border-[var(--line)] px-4 py-1.5 ${ask ? 'cursor-pointer hover:bg-[var(--panel-2)]' : ''}`}
                        >
                          <div
                            className="pointer-events-none absolute inset-y-0 left-0 bg-[var(--us-down)]/14"
                            style={{ width: `${askW}%` }}
                          />
                          <span className="relative text-right font-medium us-down">{ask ? cents(ask.price) : ''}</span>
                          <span className="relative text-right text-[var(--ink-2)]">{ask ? fmtNumber(ask.size,0) : ''}</span>
                        </div>
                      </div>
                    )
                  })}
                </div>
              </>
            )}
          </section>
          )}
        </div>
      )}

      {ev && <NotesBox target={`pm:${ev.slug}`} label={ev.title} />}
    </div>
  )
}


