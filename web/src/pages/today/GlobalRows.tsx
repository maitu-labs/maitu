// v8-G6（方案 4.10）：“我的”里 A 股各行下面的“美股 · 加密”，只列有情况的美股自选和加密关注。
// 普通请求，60 秒一次（切到后台停），不占实时推流的名额；没有情况、还没取到、取不到时整块不渲染，首页高度不变。
// 不出现任何金额合计：美元不和人民币持仓加总。
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { homeGlobalApi } from '../../api/endpoints'
import type { HomeGlobal, HomeGlobalRow } from '../../api/types'
import { useUIModules } from '../../hooks/useUIModules'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { useCryptoPalette, useUSStockPalette, type Market } from '../../marketPalette'
import { useAlertFeed } from '../../PriceAlerts'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { hashHref } from '../../ui/stateViewsModel'
import { HoverTip } from '../../ui/Term'
import { dropPerpSignals, foldRows, globalGroups, globalHeadText, globalNames, globalPctText, globalPriceText, globalReasonClass, globalRowHref, globalRowTips, globalToneClass, pairLabel } from './globalRowsModel'

const REFRESH_MS = 60_000

export function GlobalRows() {
  const [data, setData] = useState<HomeGlobal | null>(null)
  const { modules } = useUIModules()
  const usPalette = useUSStockPalette()
  const cryptoPalette = useCryptoPalette()
  const requestId = useRef(0)
  const load = useCallback(() => {
    const id = ++requestId.current
    return homeGlobalApi.get().then(
      next => { if (id === requestId.current) setData(next) },
      () => { if (id === requestId.current) setData(dropPerpSignals) },
    )
  }, [])
  useVisibilityPoll(load, REFRESH_MS, { immediate: true })
  // 告警触发的推送一到就取一次（v8 G7 P2-8），不等下一个 60 秒。推送由外壳统一收（PriceAlerts 的 AlertCenter），这里不另订。
  const alertId = useAlertFeed().recent?.id
  const seenAlert = useRef(alertId)
  useEffect(() => {
    if (alertId === undefined || alertId === seenAlert.current) return
    seenAlert.current = alertId
    void load()
  }, [alertId, load])
  const section = useRef<HTMLElement>(null)
  const groups = globalGroups(data, modules?.crypto === true)
  const shown = !!groups
  const [below, setBelow] = useState(false)
  useEffect(() => {
    const el = section.current
    if (!shown || !el) return
    const seen = new IntersectionObserver(([e]) => setBelow(!e.isIntersecting))
    seen.observe(el)
    return () => seen.disconnect()
  }, [shown])
  if (!groups) return null
  const count = groups.us.length + groups.crypto.length
  const head = globalHeadText(groups)
  // 标题和列表是滚动区的两个直接子元素：A 股异动多、这一组被挤到下面时，标题吸在滚动区底部（today.css）并写出最要紧的一只和原因、其余几只的名字，一进来就看得到，点它滚过去；列表露出来后不再重复写。
  return (
    <>
      <h3 className="myday-global-head">
        <button type="button" className="myday-global-jump" onClick={() => section.current?.scrollIntoView({ block: 'nearest' })}>美股 · 加密{count > 0 && <span className="mono">{count}</span>}{below && <span className="myday-global-names" title={head}>{head}</span>}</button>
        <HelpTip helpKey="my-day-global" label="美股 · 加密" />
      </h3>
      <section ref={section} className="myday-global" data-ux-block="my-day-global" aria-label="美股和加密：有情况的">
        <GlobalList rows={groups.us} palette={usPalette} />
        <GlobalList rows={groups.crypto} palette={cryptoPalette} />
      </section>
    </>
  )
}

function GlobalList({ rows, palette }: { rows: HomeGlobalRow[]; palette: Market }) {
  const [open, setOpen] = useState(false)
  if (!rows.length) return null
  const view = foldRows(rows, open)
  return (
    <>
      <ul className="myday-list">{view.rows.map((row) => <GlobalItem key={row.code} row={row} palette={palette} />)}</ul>
      {view.more > 0 && (
        <button type="button" className="today-more" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          {open ? '收起' : `还有 ${view.more} 只`}
        </button>
      )}
    </>
  )
}

function GlobalItem({ row, palette }: { row: HomeGlobalRow; palette: Market }) {
  const tipId = useId()
  // 加密最多一条普通告警、两种合约信号和一条异动。每种信号都要能进自己的市场。
  const reasons = row.kind === 'crypto' ? row.reasons : row.reasons.slice(0, 2)
  const more = row.reasons.length - reasons.length
  const tips = globalRowTips(row)
  const tone = globalToneClass(row.pct, palette)
  const price = globalPriceText(row)
  const pct = globalPctText(row)
  const href = globalRowHref(row)
  const label = globalNames([row])[0]
  const sev = Math.max(...row.reasons.map((r) => r.sev))
  return (
    <li data-flagged="">
      <span className={`sev s${Math.min(3, sev)}`} aria-label={sev >= 3 ? '需要马上看' : '需要看'} />
      <div className="myday-name">
        {row.kind === 'us'
          ? <SecName kind="us" code={row.code} name={row.name} href={href} className="myday-global-link" title={tips.join('\n')} />
          : <a className="sec myday-global-link hover:underline" href={hashHref(href)} title={tips.join('\n')} data-sec={`crypto:${row.code}`}><span className="sec-name truncate">{pairLabel(row.code)}</span></a>}
        {row.priceLabel && <span className="tag tag-muted">{row.priceLabel}</span>}
      </div>
      {price && <span className={`num mono ${tone}`} data-live-price={row.kind === 'us' ? row.price : undefined} data-live-sec={row.kind === 'us' ? `us:${row.code}` : undefined}>{price}</span>}
      {pct && <span className={`num mono ${tone}`}>{pct}</span>}
      <div className="reasons" data-crypto-reasons={row.kind === 'crypto' || undefined}>
        {reasons.map((r) => {
          const target = row.kind === 'crypto' && globalRowHref(row, r)
          const cls = `tag ${globalReasonClass(r.tone, palette)}`
          return target
            ? <a key={r.kind + r.text} className={`${cls} no-underline hover:underline`} data-market={r.venue || r.market || 'spot'} href={hashHref(target)} title={r.detail}>{r.text}</a>
            : <span key={r.kind + r.text} className={cls}>{r.text}</span>
        })}
        {/* “详情”悬停或聚焦看依据，点它和点这一行一样进对应页面。 */}
        <HoverTip tip={tips.map((line) => <span key={line} className="mt-tip-row">{line}</span>)} className="myday-more" focusable={false} tipId={tipId}>
          <a className="tag tag-muted no-underline" href={hashHref(href)} aria-describedby={tipId} aria-label={`${label} 详情`}>{more > 0 ? `+${more}` : '详情'}</a>
        </HoverTip>
      </div>
    </li>
  )
}
