// V10 右栏：五档盘口（常驻，带挂单量条、委比、委差、外盘内盘）与逐笔成交（自动滚动，主动买红、主动卖绿）。
// v7-W7：五档价位可点——打开设告警并预填这个价（方案 D5，模拟盘没有限价单，不做点价下单）；外盘内盘用紧凑写法不折行。
import { memo, useEffect, useRef } from 'react'
import { quoteKey, useQuoteSnap } from '../../hooks/quoteStore'
import { HelpTip } from '../../ui/HelpTip'
import { Term } from '../../ui/Term'
import { tickSideTotals, type Tick } from './liveModel'
import type { TickFeed } from './feeds'
import { bookStats, collapseAuctionTicks, compactLots, priceDigits } from './watchModel'

const lots = compactLots

export const OrderBook = memo(function OrderBook({ kind, ecode, ticks, onPickPrice }: { kind: string; ecode: string; ticks: Tick[]; onPickPrice?: (price: number) => void }) {
  const snap = useQuoteSnap(quoteKey(kind, ecode))
  const d = priceDigits(kind)
  const asks = (snap?.asks ?? []).slice(0, 5)
  const bids = (snap?.bids ?? []).slice(0, 5)
  const has = asks.some((l) => l.price > 0) || bids.some((l) => l.price > 0)
  const stats = has ? bookStats(bids, asks) : null
  const max = Math.max(1, ...asks.map((l) => l.vol), ...bids.map((l) => l.vol))
  const pre = snap?.preClose ?? 0
  const side = tickSideTotals(ticks)
  const tone = (p: number) => (pre > 0 && p > 0 ? (p > pre ? 'up' : p < pre ? 'down' : '') : '')
  const row = (label: string, level: { price: number; vol: number } | undefined, cls: string) => (
    <tr key={label} className={cls}>
      <td className="l">{label}</td>
      <td className={tone(level?.price ?? 0)}>{level && level.price > 0
        ? (onPickPrice
          ? <button type="button" className="ob-pick" title={`以 ${level.price.toFixed(d)} 设告警`} aria-label={`${label} ${level.price.toFixed(d)}，以这个价设告警`} onClick={() => onPickPrice(level.price)}>{level.price.toFixed(d)}</button>
          : level.price.toFixed(d))
        : ''}</td>
      <td className="v">{level && level.vol > 0 && <s style={{ width: `${(level.vol / max) * 60}%` }} />}<em>{level && level.vol > 0 ? level.vol.toLocaleString('zh-CN') : ''}</em></td>
    </tr>
  )
  return (
    <section className="panel" aria-label="五档盘口" data-ux-block="orderbook">
      <div className="panel-head border-b border-[var(--line)]">
        <span className="inline-flex items-center gap-1"><strong>五档盘口</strong><HelpTip helpKey="orderbook" label="五档盘口" /></span>
        {stats ? (
          <span className="watch-meta" title="委比 =（买盘量 − 卖盘量）÷（买盘量 + 卖盘量）；委差 = 买盘量 − 卖盘量">
            <Term k="orderRatio">委比</Term> <span className={stats.ratio > 0 ? 'up' : stats.ratio < 0 ? 'down' : ''}>{stats.ratio > 0 ? '+' : ''}{(stats.ratio * 100).toFixed(1)}%</span>
            {' · '}委差 <span className={stats.diff > 0 ? 'up' : stats.diff < 0 ? 'down' : ''}>{stats.diff > 0 ? '+' : ''}{stats.diff.toLocaleString('zh-CN')} 手</span>
          </span>
        ) : <span className="watch-meta">单位：手</span>}
      </div>
      {has ? (
        <table className="ob" style={{ ['--ob-row' as string]: 'calc(var(--density-row) * 0.66)' }}>
          <tbody>
            {[4, 3, 2, 1, 0].map((i) => row(`卖${i + 1}`, asks[i], 'ask'))}
            <tr className="sep"><td colSpan={3} /></tr>
            {[0, 1, 2, 3, 4].map((i) => row(`买${i + 1}`, bids[i], 'bid'))}
          </tbody>
        </table>
      ) : (
        <div className="wpad muted text-xs">{!snap ? '正在取五档…' : snap.halted ? '停牌，没有挂单' : snap.trading ? '这一笔快照没有带盘口，下一笔到达后显示。' : '非交易时段没有挂单；开盘前集合竞价开始后显示五档。'}</div>
      )}
      {side.n > 0 && (side.buy > 0 || side.sell > 0) && (
        <div className="ob-foot" title={`按已载入的最近 ${side.n} 笔逐笔成交统计（主动买为外盘、主动卖为内盘）`}>
          <div className="ob-bar" aria-hidden><span style={{ width: `${(side.buy / (side.buy + side.sell)) * 100}%`, background: 'var(--cn-up)' }} /><span style={{ flex: 1, background: 'var(--cn-down)' }} /></div>
          <div className="ob-sides mono"><span className="up"><Term k="outerInner">外盘</Term> {lots(side.buy)}</span><span className="muted">近 {side.n} 笔</span><span className="down"><Term k="outerInner">内盘</Term> {lots(side.sell)}</span></div>
        </div>
      )}
    </section>
  )
})

export function TickList({ kind, feed, preClose, halted = false }: { kind: string; feed: TickFeed; preClose: number; halted?: boolean }) {
  const box = useRef<HTMLDivElement>(null)
  const d = priceDigits(kind)
  const newest = feed.ticks[feed.ticks.length - 1]?.id ?? 0
  const seen = useRef(0)
  // 新成交出现在最上面；用户往下翻看历史时不打断
  useEffect(() => {
    const el = box.current
    if (el && el.scrollTop < 24) el.scrollTop = 0
  }, [newest])
  const fresh = seen.current
  useEffect(() => { seen.current = newest }, [newest])
  // 集合竞价 0 手的虚拟撮合合并成一行“竞价试撮”
  const list = halted ? [] : collapseAuctionTicks(feed.ticks).slice(-120).reverse() // 停牌时行情源仍可能给一行 0 手的占位
  return (
    <section className="panel flex flex-1 flex-col" aria-label="逐笔成交" data-ux-block="ticks">
      <div className="panel-head border-b border-[var(--line)]">
        <span className="inline-flex items-center gap-1"><strong>逐笔成交</strong><HelpTip helpKey="ticks" label="逐笔成交" /></span>
        <span className="watch-meta">{feed.gap ? '推送间隔内成交过多，中间可能有遗漏 · ' : ''}单位：手</span>
      </div>
      {!feed.available ? (
        <div className="wpad muted text-xs">{feed.reason || '这只证券没有逐笔成交'}</div>
      ) : list.length === 0 ? (
        <div className="wpad muted text-xs">{feed.loading ? '正在取逐笔成交…' : halted ? '停牌，没有成交' : feed.reason ? `逐笔暂时取不到：${feed.reason}` : '今天还没有成交'}</div>
      ) : (
        <div ref={box} className="ticks" role="log" aria-label="最新逐笔在最上面">
          {list.map((t) => (
            <div key={t.id} className={fresh > 0 && t.id > fresh ? (t.side === 'sell' ? 'flash-down' : 'flash-up') : ''}>
              <span className="faint">{t.time}</span>
              <span className={preClose > 0 ? (t.price > preClose ? 'up' : t.price < preClose ? 'down' : '') : ''}>{t.price.toFixed(d)}</span>
              <span className="v">{t.trial ? <span className="faint" title={`集合竞价虚拟撮合，未成交（合并 ${t.trial} 笔）`}>竞价试撮</span> : t.lots.toLocaleString('zh-CN')}</span>
              <span className={t.trial ? 'faint' : t.side === 'buy' ? 'up' : t.side === 'sell' ? 'down' : 'faint'} title={t.side === 'buy' ? '主动买' : t.side === 'sell' ? '主动卖' : '中性'}>{t.side === 'buy' ? 'B' : t.side === 'sell' ? 'S' : '·'}</span>
            </div>
          ))}
        </div>
      )}
    </section>
  )
}
