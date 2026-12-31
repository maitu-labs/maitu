import { useState } from 'react'
import type { MyDay, MyDayRowV4 } from '../../api/types'
import { pageHref } from '../../navigationModel'
import { quoteHash } from '../../quoteTargets'
import { onTabListKeyDown } from '../../ui/tabKeys'
import { blankBefore, noTradeNote } from '../../quoteChange'
import { Panel } from '../../ui/Panel'
import { SecName } from '../../ui/SecName'
import { HoverTip } from '../../ui/Term'
import { hashHref } from '../../ui/stateViewsModel'
import {
  REASON_TONE_CLASS, clockText, defaultMyDayTab, isFlagged, moneyText, myDayTabCounts, myDayTabRows, pctText, positionPair, priceText, rowSummary, signedMoney, toneOf,
  holdingImpact, holdingsWaiting, impactOrder, pastQuoteDay, reasonLine, reasonText, rowChange, staleDay, type MyDayTab,
} from './todayModel'
import { GlobalRows } from './GlobalRows'
import { rowSpeed, speedRows, type SpeedFrame, type SpeedWindow } from './speed'

const TABS: { key: MyDayTab; label: string }[] = [{ key: 'flagged', label: '异动' }, { key: 'hold', label: '持仓' }, { key: 'all', label: '全部' }]

export function holdingNote(h: MyDay['holdings'] | undefined, short = false, missing = 0): string {
  if (!h) return ''
  if (h.pending) return short || !h.accounts ? '待补齐数据' : `${h.accounts} 个模拟账户`
  if (h.count > 0 && h.available && !missing && h.dayPnL == null) return '按收盘计'
  if (h.count > 0) return missing ? `${missing} 只待报价` : '等待报价'
  if (h.accounts) return short ? '空仓' : '模拟盘空仓'
  return short ? '无账户' : '没有模拟盘账户'
}

/**
 * v5 今日页左栏“我的”（方案 6.1）：持仓今日盈亏 · 持仓市值 · 实仓与沪深300 建议并排（v7 W1：不相减、不标颜色）；[异动 N ｜ 持仓 ｜ 全部] 标签；
 * 每行“名称 代码 · 价 · 涨跌 · 原因徽章”。徽章只用接口给的原因（row.reasons），持仓 / 自选只用接口的 group；
 * 后端合成的一句原因（summary）和完整原因放在悬停里，不常驻。异动标签下未触发重点提醒的只计数，点开再列。
 */
export function MyDayPanel({ data, error, onRetry, suggested, today, minutes, onWindow, frame }: {
  minutes: SpeedWindow
  onWindow: (n: SpeedWindow) => void
  frame: SpeedFrame | null
  data: MyDay | null
  error: string
  onRetry: () => void
  /** 建议仓位（0–1）；估值缺失、给不出仓位时为 null。 */
  suggested: number | null
  today: string
}) {
  const [picked, setPicked] = useState<MyDayTab | null>(null)
  const [showQuiet, setShowQuiet] = useState(false)
  const [order, setOrder] = useState<Map<string, number>>()
  const all = data?.rows ?? []
  const tab = picked ?? defaultMyDayTab(all)
  const counts = myDayTabCounts(all)
  const view = myDayTabRows(all, tab, showQuiet, order)
  const rows = minutes && frame ? speedRows(view.rows, frame.order) : view.rows
  const mine = data?.counts?.mine ?? all.length
  const h = data?.holdings
  const pos = positionPair(h?.stockWeight, suggested)
  // 只有接口说某个来源不可用时才露出（数据异常属于常驻白名单），原因原文来自接口。
  const sourceNotes = Object.values(data?.sources ?? {}).filter((s) => s && !s.available && s.reason).map((s) => s!.reason)
  // 开盘前、休市日报价还是上一交易日的：标明是哪天，不写成今天的盈亏，也不把刷新时刻当成报价时刻
  const past = pastQuoteDay(all, today).slice(5)
  const blankDay = blankBefore(all.map((r) => ({ time: r.quoteTime })))
  const byImpact = () => {
    onWindow(0)
    setPicked('hold')
    setOrder(impactOrder(all, blankDay))
    setShowQuiet(false)
  }
  const heading = past ? `持仓 ${past} 盈亏` : '持仓今日盈亏'
  const missing = h?.waiting || all.filter((r) => r.group === 'hold' && r.value == null).length
  const asOf = !data ? '' : past ? `${past} 收盘` : clockText(data.asOf, today)
  const tabs = data && mine > 0 ? (
    <div className="today-tabs" role="tablist" aria-label="我的：筛选" onKeyDown={(e) => onTabListKeyDown(e)}>
      {TABS.map((t) => (
        <button key={t.key} type="button" role="tab" aria-selected={tab === t.key} tabIndex={tab === t.key ? 0 : -1}
          onClick={() => { setPicked(t.key); setShowQuiet(false); setOrder(undefined) }}>
          {t.label}<span className="mono">{t.key === 'hold' && h?.pending ? '待补齐' : counts[t.key]}</span>
        </button>
      ))}
    </div>
  ) : null
  return (
    <Panel title="我的" helpKey="my-day" data-ux-block="my-day" aria-label="我的今天" className="today-col today-mine"
      meta={asOf ? <span className="mono">{asOf}</span> : undefined} actions={tabs}
      loading={!data && !error} loadingLabel="正在汇总自选和持仓…" error={!data && error ? error : undefined} onRetry={onRetry}>
      <div className="myday-kpis">
        <div className="myday-impact">
          {counts.hold ? (
            <button type="button" className="k" onClick={byImpact} title="按盈亏金额从大到小看持仓，盈利和亏损都算">
              {heading} <span aria-hidden="true">›</span>
            </button>
          ) : <div className="k">{heading}</div>}
          {holdingsWaiting(all) ? <div className="v v-note" title="集合竞价 9:15 开始后才有今天的报价">等待开盘</div> : h?.available && h.count > 0 && h.dayPnL != null
            ? <div className={`v ${toneOf(h.dayPnL)}`} title={past ? `今天还没有报价：这是 ${past} 收盘相对它前一天的变动` : '模拟盘持仓按昨收到现价的变动计算'}>{signedMoney(h.dayPnL)}{h.dayPnLPct != null && <span className="xs pct"> {pctText(h.dayPnLPct)}</span>}</div>
            : <div className="v v-note" title={h?.note || undefined}>{holdingNote(h, false, missing)}</div>}
        </div>
        <div>
          <div className="k">持仓市值{h?.count ? ` · ${h.count} 只` : ''}</div>
          {h?.available && h.count > 0 && h.value != null ? <div className="v">{moneyText(h.value)}</div> : <div className="v v-note" title={h?.note || undefined}>{holdingNote(h, true)}</div>}
        </div>
        <div>
          <div className="k">仓位 / 建议</div>
          {pos.actual
            ? <div className="v" title={pos.title}><span className="xs text-[var(--ink-3)]">实仓 </span>{pos.actual}{pos.advice && <span className="xs block text-[var(--ink-3)]">{pos.advice}</span>}</div>
            : <div className="v v-note" title={pos.advice ? '开模拟盘后对比实际仓位' : '估值数据不全，建议仓位暂时给不出'}>{pos.advice || '暂无建议'}</div>}
        </div>
      </div>
      {mine === 0 ? (
        <>
          <div className="flex flex-wrap gap-2 p-3 text-xs" data-empty="">
            <a className="btn btn-primary no-underline" href={pageHref('screener')}>从选股方案挑股票 →</a>
            <a className="btn no-underline" href={pageHref('quote')}>去看盘页加自选</a>
          </div>
          <GlobalRows />
        </>
      ) : (
        <div className="myday-body" role="tabpanel" aria-label={TABS.find((t) => t.key === tab)?.label}>
          <div className="myday-sort">
            <div className="seg" role="group" aria-label="涨速区间">
              {([0, 5, 30] as const).map((n) => (
                <button key={n} type="button" aria-pressed={minutes === n} onClick={() => { setOrder(undefined); onWindow(n) }}>
                  {n ? `近 ${n} 分` : '今日'}
                </button>
              ))}
            </div>
            <HoverTip tip="按近 5 或 30 个交易分钟的涨跌从高到低排列。每 30 秒更新顺序，再点一次立即重排。">涨速{minutes ? ' ↓' : ''}</HoverTip>
            {tab === 'hold' && counts.hold > 0 && <>
              <div className="seg" role="group" aria-label="持仓排序">
                <button type="button" aria-pressed={!minutes && !order} onClick={() => { setOrder(undefined); onWindow(0) }}>异动优先</button>
                <button type="button" aria-pressed={!!order} onClick={byImpact} title="按盈亏绝对值排序，再点一次更新顺序">影响金额</button>
              </div>
              {h && h.accounts > 1 && <span>{h.accounts} 个模拟账户合计</span>}
            </>}
          </div>
          {view.rows.length === 0
            ? <p className="today-empty">{tab === 'hold' ? h?.pending ? h.note : '模拟盘没有持仓' : past ? 'A 股自选和持仓上一交易日以来都没有情况' : 'A 股自选和持仓今天都没有情况'}</p>
            : <ul className="myday-list">{rows.map((row) => <MyDayItem key={`${row.kind}:${row.code}`} row={row} today={today} blankDay={blankDay} showImpact={tab === 'hold'} speed={rowSpeed(row, minutes, frame)} />)}</ul>}
          {tab === 'flagged' && view.quiet > 0 && (
            <button type="button" className="today-more" aria-expanded={showQuiet} onClick={() => setShowQuiet((v) => !v)}>
              {showQuiet ? '收起其余证券' : `其余 ${view.quiet} 只未触发重点提醒`}
            </button>
          )}
          {/* v8-G6：美股、加密有情况才出现。A 股没有异动时默认落在“全部”，所以“全部”里也放；“持仓”是人民币持仓，不放。 */}
          {tab !== 'hold' && <GlobalRows />}
        </div>
      )}
      {sourceNotes.length > 0 && <p className="today-warn" role="status">{sourceNotes.join('；')}</p>}
    </Panel>
  )
}

/** 一行：名称、现价、涨跌、原因。导出供测试直接渲染。 */
export function MyDayItem({ row, today, blankDay, showImpact, speed }: { row: MyDayRowV4; today: string; blankDay: string; showImpact?: boolean; speed?: ReturnType<typeof rowSpeed> }) {
  const amount = showImpact ? holdingImpact(row, blankDay) : null
  const change = rowChange(row, blankDay)
  const tone = toneOf(change.state === 'value' ? change.pct : null)
  const flagged = isFlagged(row)
  const reasons = row.reasons.slice(0, speed ? 1 : 2)
  // 悬停：后端合成的一句原因 + 每条原因的时间、文字、细节（都来自接口）。整行悬停（鼠标）和行尾的“+N / 详情”（键盘可聚焦）都能看到。
  const stale = staleDay(row.quoteTime, blankDay)
  const said = rowSummary(row)
  const summary = said && stale ? `按 ${stale} 收盘：${said}` : said
  const lines = row.reasons.map((r) => reasonLine(r, stale))
  const title = [summary, ...lines].filter(Boolean).join('\n')
  const more = row.reasons.length - reasons.length
  return (
    <li data-flagged={flagged ? '' : undefined} title={title || undefined}>
      <span className={`sev s${Math.min(3, row.sev)}`} aria-label={row.sev >= 3 ? '需要马上看' : row.sev >= 2 ? '需要看' : row.sev >= 1 ? '留意' : '没有情况'} />
      <div className="myday-name">
        <SecName code={row.code} name={row.name} href={quoteHash({ kind: row.kind, code: row.code })} />
        {!showImpact && <span className="tag tag-muted">{row.group === 'hold' ? '持仓' : '自选'}</span>}
      </div>
      <span className={`num mono ${tone}`} data-live-price={row.price ?? undefined} data-live-sec={`${row.kind}:${row.code}`}>{priceText(row.price) || (row.quoteNote
        ? row.quoteNote === '停牌' ? <span className="text-[var(--ink-2)]">停牌</span> : <span className="text-[var(--warn)]" title={row.quoteNote === '报价待核' ? '各行情源给出的价格都偏离本地收盘过大，暂不显示' : '按上一个收盘价估值，不计入今日盈亏'}>{row.quoteNote}</span>
        : <span className="text-[var(--ink-3)]" title="暂时取不到报价">无报价</span>)}</span>
      <span className={`num mono ${tone}`}>{change.state === 'value' ? pctText(change.pct)
        : change.state === 'noTrade' ? <span className="text-[var(--ink-3)]" title={noTradeNote({ date: row.quoteTime?.slice(0, 10) ?? '', time: row.quoteTime ?? '' }, today).price}>{change.text}</span> : ''}</span>
      {(speed || amount != null || reasons.length > 0) && <div className="reasons">
        {speed && <HoverTip tip={speed.tip} className="myday-speed">
          {speed.minutes} 分 <b className={`mono ${toneOf(speed.change)}`}>{pctText(speed.change) || '—'}</b>
        </HoverTip>}
        {amount != null && <span className={`mono myday-amount ${toneOf(amount)}`} title={`${staleDay(row.quoteTime, today) || '今日'}盈亏 ${amount.toFixed(2)} 元`}>{signedMoney(amount)}</span>}
        {reasons.map((r, i) => r.href
          ? <a key={i} data-kind={r.kind} className={`tag ${REASON_TONE_CLASS[r.tone] ?? 'tag-muted'} no-underline`} href={hashHref(r.href)}>{reasonText(r, stale)}</a>
          : <span key={i} data-kind={r.kind} className={`tag ${REASON_TONE_CLASS[r.tone] ?? 'tag-muted'}`}>{reasonText(r, stale)}</span>)}
        {(more > 0 || summary) && (
          <HoverTip tip={<>{summary && <span className="mt-tip-label">{summary}</span>}{lines.map((l, i) => <span key={i} className="mt-tip-row">{l}</span>)}</>} className="myday-more">
            <span className="tag tag-muted">{more > 0 ? `+${more}` : '详情'}</span>
          </HoverTip>
        )}
      </div>}
    </li>
  )
}
