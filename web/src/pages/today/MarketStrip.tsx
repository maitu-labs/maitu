import { useState } from 'react'
import type { HomeMarket } from '../../api/types'
import { amountCompareShort, amountWhen, arrow, brokenRate, countText, moneyText, pctText, toneOf } from './todayModel'
import { isPreOpenQuote } from '../../preOpenQuote'
import { Sparkline } from './Sparkline'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip, Term } from '../../ui/Term'
import { quoteHash } from '../../quoteTargets'

/**
 * 市场一行带（方案 7.1 第 1 行）：6 个指数的点位与涨跌、沪深成交额与较上一交易日同时、涨平跌家数、涨停跌停与炸板率。
 * 指数经 SSE home 主题 3 秒一跳；家数每轮全市场扫描（60 秒）更新。没扫完时写“正在扫描”，不显示 0。
 */
export function MarketStrip({ data, today, snapshot, onLimit }: {
  data: HomeMarket | null; today: string; snapshot?: string
  /** 点“涨停 n / 跌停 n”：切到右栏“涨停连板”（或“盘中异动”）页签；没有这个页签时不给，涨停数只是文字。 */
  onLimit?: () => void
}) {
  const indices = data?.indices ?? []
  const [expanded, setExpanded] = useState(false)
  const extra = (code: string) => code !== '000001' && code !== '000300'
  const more = indices.filter((q) => extra(q.code)).length
  const b = data?.sufficient ? data.breadth : undefined
  const cmp = amountCompareShort(data?.amount, data?.asOf)
  const scanAt = data?.stale ? '快照' : amountWhen(data?.sufficient ? data.amount : null, data?.asOf, today)
  const pastDay = !!data?.amount?.dataDay && !!today && data.amount.dataDay !== today
  const rate = b ? brokenRate(b) : null
  const traded = b ? b.up + b.flat + b.down : 0
  return (
    <section className="today-strip" aria-label="市场概况" data-ux-block="market-strip" data-snapshot={snapshot ? '' : undefined}>
      {/* v4 P16：先显示上一次的市场带并标清多旧，新数据到达后替换（DOM 在前、order 排到最后一行，不打乱各列的边框规则）。 */}
      {snapshot && <p className="today-strip-snap" role="status">{snapshot}</p>}
      {data?.stale && <p className="today-warn col-span-full order-last" role="status">成交额和涨跌家数 · {data.staleReason}</p>}
      <HelpTip helpKey="market-strip" label="市场概况" className="today-strip-help" />
      {indices.map((q) => {
        const has = q.price > 0
        const idle = isPreOpenQuote(q.time)
        const tone = idle ? 'flat' : toneOf(q.pct)
        const shown = idle && q.preClose > 0 ? q.preClose : q.price // 空报价里的“现价”和昨收可能差几分，写“昨收”就用昨收
        const day = q.time?.slice(0, 10) ?? ''
        return (
          <div key={q.code} className={!expanded && extra(q.code) ? 'idx-extra' : undefined} title={has ? `${q.name} ${q.code} · ${q.time || ''}` : undefined}>
            {/* v7 W1：指数卡点进该指数的看盘页（整张卡是一个链接，外层 div 留给各列的边框规则）。 */}
            <a className="idx-link" href={quoteHash({ kind: 'index', code: q.code })}>
              <div className="idx-name"><span>{q.name}</span><span className="mono text-[var(--ink-3)]">{q.code}</span></div>
              {has ? <>
                <div className={`idx-val ${tone}`} data-live-price={shown} data-live-sec={`index:${q.code}`}>{shown.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}</div>
                {/* 开盘前、休市日是上一交易日的涨跌，写明日期；9:15 前的空报价写“昨收” */}
                <div className={`idx-chg ${tone}`}>{idle ? '昨收' : <>{arrow(q.pct)} {pctText(q.pct)}{day && today && day < today && <span className="ml-1.5 font-normal text-[var(--ink-3)]">{day.slice(5)}</span>}</>}</div>
                <Sparkline points={q.spark} base={q.preClose} tone={tone} />
              </> : <div className="note mt-1">{data?.indicesError ? '报价暂时取不到，自动重试中' : '正在取报价…'}</div>}
            </a>
          </div>
        )
      })}
      {more > 0 && <button className="idx-expand" type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        {expanded ? '收起指数 ↑' : `其余 ${more} 个指数 ↓`}
      </button>}
      <div>
        <div className="idx-name"><span>沪深<Term k="turnoverValue">成交额</Term></span>{scanAt && <span className="mono text-[var(--ink-3)]">{scanAt}</span>}</div>
        {data?.sufficient && data.amount ? <>
          <div className="idx-val">{moneyText(data.amount.today)}</div>
          {cmp.text ? <div className={`idx-chg ${cmp.tone}`} title={cmp.title}>{cmp.text}</div> : pastDay ? null : <div className="note" title="暂无上一交易日的成交额可比">—</div>}
          {data.amount.bj > 0 && <div className="note">北交所另有 {moneyText(data.amount.bj)}</div>}
        </> : <div className="note mt-1">{data?.reason || '正在扫描全市场行情…'}</div>}
      </div>
      <div>
        <div className="idx-name"><span><Term k="breadth">涨跌家数</Term></span>{b && <HoverTip className="text-[var(--ink-3)]" tip={`含 ${countText(b.halted)} 只停牌或未成交，未计入涨平跌家数。`}>{countText(b.total)} 只</HoverTip>}</div>
        {b && traded > 0 ? <>
          <div className="breadth-bar" aria-hidden="true">
            <span style={{ width: `${(b.up / traded) * 100}%`, background: 'var(--cn-up)' }} />
            <span style={{ width: `${(b.flat / traded) * 100}%`, background: 'var(--ink-3)' }} />
            <span style={{ width: `${(b.down / traded) * 100}%`, background: 'var(--cn-down)' }} />
          </div>
          <div className="mono text-xs"><span className="up">涨 {countText(b.up)}</span> · <span>平 {countText(b.flat)}</span> · <span className="down">跌 {countText(b.down)}</span></div>
          {/* v7 W1：“涨停 n · 跌停 n”点了切到右栏“涨停连板”（没装专题数据时是“盘中异动”）页签。 */}
          <div className="mono text-xs">{onLimit
            ? <button type="button" className="idx-limit" onClick={onLimit} title="看今天的涨停、炸板和跌停"><span className="up">涨停 {countText(b.limitUp)}</span> · <span className="down">跌停 {countText(b.limitDown)}</span></button>
            : <><span className="up">涨停 {countText(b.limitUp)}</span> · <span className="down">跌停 {countText(b.limitDown)}</span></>}{rate != null && <> · <span title="炸板率 = 盘中摸到涨停又打开的 ÷（收盘涨停 + 炸板）">炸板率 {Math.round(rate * 100)}%</span></>}</div>
        </> : <div className="note mt-1">{data?.reason || '正在扫描全市场行情…'}</div>}
      </div>
    </section>
  )
}
