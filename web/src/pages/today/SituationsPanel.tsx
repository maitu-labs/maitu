import { useCallback, useState } from 'react'
import { api } from '../../api'
import type { Situations } from '../../api/types'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { quoteHash } from '../../quoteTargets'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { collapsedSituations, filterSituations, SITUATION_TAG_CLASS, situationDetail, situationsConclusion, situationsMoreLabel, situationsRates, situationsReady, situationTitle } from './situationsModel'
import { pctText, toneOf } from './todayModel'

const COLLAPSED = 8

/**
 * v5 右栏“涨停连板”标签（方案 6.1：原“今天哪些股票有情况”改名放进右栏）。装了专题数据插件（涨停池、异动原因）并同步成功时
 * 代替“盘中异动”：涨停、炸板、跌停和通达信盘中异动按股票合并，自选和持仓排在前面；原因是第三方文本，只按纯文本渲染。
 * 之后某次刷新发现不可用（插件被停用、Key 被清掉）时通知页面换回“盘中异动”。署名与数据时间来自接口，放在悬停里。
 */
export function SituationsList({ initial, live, onUnavailable }: { initial: Situations; live: boolean; onUnavailable: () => void }) {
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
  const source = [data.attribution, data.asOf ? `数据时间 ${data.asOf}` : '', (data.total ?? 0) > data.items.length ? `只列出前 ${data.items.length} 只` : ''].filter(Boolean).join(' · ')
  return (
    <div data-ux-block="situations" aria-label="涨停连板">
      <div className="today-tab-tools">
        <span className="muted text-xs mono" title={[rates, source].filter(Boolean).join('\n') || undefined}>{situationsConclusion(data)}{mineN > 0 ? ` · 我的 ${mineN}` : ''}</span>
        <HelpTip helpKey="situations" label="涨停连板" />
        <div className="ml-auto seg" role="group" aria-label="范围">
          <button type="button" aria-pressed={!mineOnly} onClick={() => setMineOnly(false)}>全部</button>
          <button type="button" aria-pressed={mineOnly} onClick={() => setMineOnly(true)}>我的</button>
        </div>
      </div>
      {data.lagging && <p className="today-warn">最近一次更新没取到，先显示上次的数据</p>}
      {items.length === 0
        ? <p className="today-empty">我的股票今天没有涨跌停、炸板或异动</p>
        : <ul className="today-mini">{items.map((it) => {
          const detail = situationDetail(it)
          return (
            <li key={it.code} title={[situationTitle(it), detail].filter(Boolean).join('\n') || undefined}>
              <div className="flex min-w-0 items-baseline gap-1.5">
                <SecName code={it.code} name={it.name} href={quoteHash({ kind: 'stock', code: it.code })} />
                {it.mine && <span className="tag tag-info shrink-0">我的</span>}
                {it.st && <span className="tag tag-warn shrink-0" title="ST 股涨跌幅限制 5%">ST</span>}
                {it.isNew && <span className="tag tag-muted shrink-0" title="上市后还没开过板的新股，涨停不代表资金认可">新股</span>}
              </div>
              <div className="flex shrink-0 items-baseline justify-end gap-1">
                {it.tags.slice(0, 1).map((t, i) => <span key={`${t.kind}-${i}`} className={`tag shrink-0 ${SITUATION_TAG_CLASS[t.kind] ?? ''}`}>{t.text}</span>)}
                {it.changePct != null && <span className={`mono ${toneOf(it.changePct)}`}>{pctText(it.changePct / 100)}</span>}
              </div>
            </li>
          )
        })}</ul>}
      {all.length > COLLAPSED && (
        <button type="button" className="today-more" onClick={() => setExpanded((v) => !v)}>
          {expanded ? '收起' : situationsMoreLabel(all.length, data.items.length, data.total, mineOnly)}
        </button>
      )}
      {/* 第三方数据的署名（合规与授权，常驻白名单）；数据时间与封板率等在上面一行的悬停里。 */}
      {data.attribution && <p className="today-src" title={source || undefined}>{data.attribution}</p>}
    </div>
  )
}
