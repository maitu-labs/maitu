import { useCallback, useState } from 'react'
import { api } from '../../api'
import type { Situations } from '../../api/types'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { quoteHash } from '../../quoteTargets'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { collapsedSituations, filterSituations, SITUATION_TAG_CLASS, situationDetail, situationsConclusion, situationsRates, situationsReady, situationTitle } from './situationsModel'
import { pctText, toneOf } from './todayModel'

const COLLAPSED = 8

/**
 * T2“今天哪些股票有情况”：装了专题数据插件（涨停池、异动原因）并同步成功时替换“盘中异动”卡片。
 * 涨停、炸板、跌停和通达信盘中异动按股票合并，自选和持仓排在前面；原因是第三方文本，只按纯文本渲染。
 * 之后某次刷新发现不可用（插件被停用、Key 被清掉）时通知页面换回“盘中异动”。署名文字来自接口。
 */
export function SituationsPanel({ initial, live, onUnavailable }: { initial: Situations; live: boolean; onUnavailable: () => void }) {
  const [data, setData] = useState<Situations>(initial)
  const [mineOnly, setMineOnly] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const load = useCallback(async () => {
    try {
      const d = await api.homeSituations()
      if (situationsReady(d)) setData(d)
      else onUnavailable()
    } catch {
      // 刷新失败保留上一次的数据，下一轮再试。
    }
  }, [onUnavailable])
  useVisibilityPoll(() => load(), live ? 60_000 : null)
  const all = filterSituations(data.items, mineOnly)
  const items = expanded ? all : collapsedSituations(all, COLLAPSED)
  const mineN = data.mineCount ?? 0
  const rates = situationsRates(data)
  return (
    <section className="panel" aria-label="今天哪些股票有情况" data-ux-block="situations">
      <div className="panel-head border-b border-[var(--line)]">
        <h2 className="m-0 text-base font-semibold">今天哪些股票有情况</h2>
        <HelpTip helpKey="situations" label="今天哪些股票有情况" />
        <div className="ml-auto seg" role="group" aria-label="范围">
          <button type="button" aria-pressed={!mineOnly} onClick={() => setMineOnly(false)}>全部</button>
          <button type="button" aria-pressed={mineOnly} onClick={() => setMineOnly(true)}>我的</button>
        </div>
      </div>
      <p className="today-concl">{situationsConclusion(data)}{mineN > 0 ? <>；<b>{mineN} 只与你有关</b>，排在前面</> : ''}。</p>
      {rates && <p className="muted m-0 border-b border-[var(--line)] px-3 py-1.5 text-xs" title="封板率：触及涨停后封住的比例；晋级率：昨天 N−1 板的股票今天晋级到 N 板的比例">{rates}</p>}
      {items.length === 0
        ? <p className="muted m-0 p-3 text-xs">你的自选和持仓今天没有上涨停、跌停或炸板，也没有盘中异动。</p>
        : <ul className="today-mini">{items.map((it) => {
          const detail = situationDetail(it)
          return (
            <li key={it.code} title={situationTitle(it) || undefined}>
              <div className="flex min-w-0 items-baseline gap-1.5">
                <SecName code={it.code} name={it.name} href={quoteHash({ kind: 'stock', code: it.code })} />
                {it.mine && <span className="tag tag-info shrink-0">我的</span>}
                {it.st && <span className="tag tag-warn shrink-0" title="ST 股涨跌幅限制 5%">ST</span>}
                {it.isNew && <span className="tag tag-muted shrink-0" title="上市后还没开过板的新股，涨停不代表资金认可">新股</span>}
              </div>
              {it.changePct != null ? <span className={`mono ${toneOf(it.changePct)}`}>{pctText(it.changePct / 100)}</span> : <span />}
              <div className="col-span-2 flex min-w-0 flex-wrap items-baseline gap-1">
                {it.tags.map((t, i) => <span key={`${t.kind}-${i}`} className={`tag shrink-0 ${SITUATION_TAG_CLASS[t.kind] ?? ''}`}>{t.text}</span>)}
                {detail && <span className="min-w-0 truncate text-[var(--ink-2)]">{detail}</span>}
              </div>
            </li>
          )
        })}</ul>}
      {all.length > COLLAPSED && (
        <button type="button" className="btn btn-ghost m-2 h-7 px-2 text-xs" onClick={() => setExpanded((v) => !v)}>
          {expanded ? '收起' : `展开全部 ${all.length} 只`}
        </button>
      )}
      <p className="muted m-0 border-t border-[var(--line)] px-3 py-2 text-[11px]">
        {data.attribution}{data.asOf ? ` · 数据时间 ${data.asOf}` : ''}
        {(data.total ?? 0) > data.items.length ? ` · 只列出前 ${data.items.length} 只` : ''}
        {data.lagging && <span className="text-[var(--warn)]"> · 最近一次更新没取到，先显示上次的数据</span>}
      </p>
    </section>
  )
}
