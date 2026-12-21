// v8-G2（方案 4.6）：美股与加密共用的“概况”标签。一行四个涨跌幅、一条 52 周区间位置条、一行近 1 年最大回撤；不画新图。
// 数字全由服务端算（同一个 Go 函数），这里只格式化与上色；出不出、怎么写见 overviewModel.ts。
import { useEffect, useState } from 'react'
import type { MarketOverview } from '../api/types'
import { globalOverviewApi } from '../api/endpoints'
import { marketPalette, type Market } from '../marketPalette'
import { HelpTip } from './HelpTip'
import {
  fmtOvPct, fmtOvPrice, overviewAsOf, overviewCells, overviewDrawdown, overviewRange, type OverviewUnit,
} from './overviewModel'

/**
 * 取概况：key 变了重新取（换证券、换交易所）。返回 undefined 表示还在取，null 表示取不到（标签不出现），否则是数据。
 * 换 key 时不会先显示上一只的数据。
 */
function useOverviewFetch(kind: 'us' | 'crypto', id: string | null, venue = '', market = ''): MarketOverview | null | undefined {
  const key = id ? `${kind}:${venue}:${market}:${id}` : null
  const [state, setState] = useState<{ key: string; data: MarketOverview | null } | null>(null)
  useEffect(() => {
    if (!key || !id) return
    const ctrl = new AbortController()
    const req = kind === 'us' ? globalOverviewApi.usOverview(id, ctrl.signal) : globalOverviewApi.cryptoOverview(id, venue, market, ctrl.signal)
    req.then(
      (data) => setState({ key, data }),
      () => { if (!ctrl.signal.aborted) setState({ key, data: null }) },
    )
    return () => ctrl.abort()
  }, [key, kind, id, venue, market])
  if (!key) return null
  return state && state.key === key ? state.data : undefined
}

/** 美股概况（日线是美东日期、按拆股前复权，只算已定稿的）。 */
export function useUSOverview(code: string | null): MarketOverview | null | undefined {
  return useOverviewFetch('us', code)
}

/** 加密概况（本地 1d K 线，只算已收完的 UTC 日线；venue、market 与页面当前选择一致）。 */
export function useCryptoOverview(symbol: string | null, venue: string, market: string): MarketOverview | null | undefined {
  return useOverviewFetch('crypto', symbol, venue, market)
}

/**
 * 概况面板。data 为 undefined 时显示“正在算”；null 时页签本来不该出现，这里只兜底一句话。
 * 区间、回撤与“不足 1 年”这几行是数据句子，用正文字号（T4）；只有“截至”时间用 T6。
 */
export function OverviewPanel({ data, unit, market, palette }: {
  data: MarketOverview | null | undefined
  unit: OverviewUnit
  market: 'us' | 'crypto'
  palette: Market
}) {
  if (data === undefined) return <p className="m-0 px-3 py-2 text-sm text-[var(--ink-3)]" role="status">正在按本地日线算概况…</p>
  if (!data) return <p className="m-0 px-3 py-2 text-sm text-[var(--ink-3)]" role="status">概况暂时算不出，稍后再试。</p>
  const colors = marketPalette(palette)
  const tone = (v: number) => (v > 0 ? colors.upClass : v < 0 ? colors.downClass : '')
  const cells = overviewCells(data, unit)
  const range = overviewRange(data)
  const dd = overviewDrawdown(data)
  const asOf = overviewAsOf(data, market)
  return (
    <section className="text-sm" data-ux-block="overview" data-asof={data.asOf} aria-label="概况">
      <div className="flex flex-wrap items-baseline gap-x-6 gap-y-1 px-3 pt-2 pb-1.5">
        {cells.map((c) => (
          <div key={c.key} className="flex items-baseline gap-2" data-cell={c.key}>
            <span className="text-[var(--ink-3)]">{c.label}</span>
            <b className={`mono font-semibold ${tone(c.value)}`}>{fmtOvPct(c.value)}</b>
          </div>
        ))}
        <span className="ml-auto flex items-center gap-1.5">
          {asOf && <span className="mono text-xs text-[var(--ink-3)]">{asOf}</span>}
          <HelpTip helpKey="overview" label="概况" />
        </span>
      </div>
      {range && (
        <div className="px-3 py-1.5" data-cell="range52">
          <div className="flex items-center gap-3 text-xs">
            <span className="shrink-0 text-[var(--ink-3)]">52 周</span>
            <span className="mono shrink-0" title={range.lowDate ? `最低价出现在 ${range.lowDate}` : undefined}>
              低 {fmtOvPrice(range.low)}{range.lowDate && <span className="ml-1 text-[var(--ink-3)]">{range.lowDate}</span>}
            </span>
            <div className="relative h-1.5 min-w-24 flex-1 rounded-full bg-[var(--line-strong)]" role="meter" aria-label="收盘价在 52 周区间里的位置"
              aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(range.pos)}>
              <span className="absolute top-1/2 h-3 w-1 -translate-x-1/2 -translate-y-1/2 rounded-sm bg-[var(--accent)]" style={{ left: `${range.pos}%` }} />
            </div>
            <span className="mono shrink-0" title={range.highDate ? `最高价出现在 ${range.highDate}` : undefined}>
              高 {fmtOvPrice(range.high)}{range.highDate && <span className="ml-1 text-[var(--ink-3)]">{range.highDate}</span>}
            </span>
          </div>
          <p className="m-0 mt-1 text-base text-[var(--ink-2)]">
            收盘价在 52 周区间的 <b className="mono">{range.pos.toFixed(0)}%</b> 处
            {range.fromHigh != null && range.fromHigh < 0 && <> · 距 52 周高点 <b className={`mono ${tone(range.fromHigh)}`}>{fmtOvPct(range.fromHigh, 1)}</b></>}
            {range.fromHigh != null && range.fromHigh >= 0 && <> · 收在 52 周高点</>}
          </p>
        </div>
      )}
      {dd && (
        <p className="m-0 px-3 py-1.5 text-base text-[var(--ink-2)]" data-cell="drawdown">
          近 1 年最大回撤 <b className={`mono ${tone(dd.value)}`}>{fmtOvPct(dd.value, 1)}</b>
          {dd.text && <span className="mono text-[var(--ink-3)]">{dd.text}</span>}
        </p>
      )}
      {data.note && <p className="m-0 px-3 pt-0.5 pb-2 text-base text-[var(--ink-3)]">{data.note}</p>}
    </section>
  )
}
