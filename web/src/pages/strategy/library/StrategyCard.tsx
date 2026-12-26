import { MoreHorizontal } from 'lucide-react'
import { useState } from 'react'
import type { StrategyItem, StrategyPendingInfo } from '../../../api/types'
import { pageHref } from '../../../navigationModel'
import { SecName } from '../../../ui/SecName'
import { HoverTip } from '../../../ui/Term'
import { Menu, type MenuItem } from './Menu'
import { VerdictDialog } from '../../../ui/VerdictDialog'
import { isStrategyUpdating } from '../../../strategyStatus'
import { strategyVerdict } from '../../../strategyVerdict'
import {
  backtestSpan, canStartTracking, checkText, liveText, pctText, pendingCheckText, SOURCE_LABEL, staleSummaryText, summaryBody, targetLabel, toneOf, tradeProfile, USES_THERMO_TIP,
} from './libraryModel'

export type CardActions = {
  onCopy: (item: StrategyItem) => void
  onHide: (item: StrategyItem, hidden: boolean) => void
  onDelete: (item: StrategyItem) => void
  onActivate: (item: StrategyItem) => void
  /** v6-W7：打开 W1b 的绑定对话框（上模拟盘跟踪）；trackOnly 时默认选“只记录”。 */
  onBind: (item: StrategyItem, trackOnly?: boolean) => void
  /** v7-W5：卡片“立即计算”（不等后台队列）。 */
  onStatNow?: (item: StrategyItem) => void
}

/** 卡片菜单（方案 6.1）：复制并修改、设为首页在用、隐藏 / 取消隐藏、上模拟盘跟踪、删除（内置没有删除）。 */
export function strategyMenuItems(item: StrategyItem, actions: CardActions): MenuItem[] {
  const out: MenuItem[] = []
  if (item.copyable) out.push({ key: 'copy', action: 'copy', label: '复制并修改', onSelect: () => actions.onCopy(item) })
  if (item.kind === 'thermo' && item.homeable && !item.home) out.push({ key: 'activate', action: 'activate', label: '设为首页在用', onSelect: () => actions.onActivate(item) })
  // 已隐藏的卡片上直接有“取消隐藏”按钮（data-action=unhide），菜单里不再重复。
  if (!item.hidden) out.push({ key: 'hide', action: 'hide', label: '隐藏', title: '隐藏后不再出现在列表和对比候选里，可在“已隐藏”里恢复', onSelect: () => actions.onHide(item, true) })
  // v6-W7：打开 W1b 的绑定对话框（选账户、资金上限、方式）。
  out.push({ key: 'bind', action: 'bind', label: item.bindings?.length ? '修改跟踪' : '上模拟盘跟踪', onSelect: () => actions.onBind(item) })
  if (item.source !== 'builtin') out.push({ key: 'delete', action: 'delete', label: '删除', danger: true, onSelect: () => actions.onDelete(item) })
  return out
}

/**
 * v11-P1：策略卡。先一句结论加理由（点开看判断规则），再一句白话规则；回测、体检、上线的数字收在“看数字”里。
 * 回测数字带“回测 起–止”和 data-evidence="backtest"，上线一格带“上线”和 data-evidence="live"，两者不同格。
 * 不适用的体检、没在跟踪的上线不写；没跟踪时给“开始跟踪”（默认只记录，不下单）。
 */
export function StrategyCard({ item, actions, statNow = false, statBusy = false }: {
  item: StrategyItem & StrategyPendingInfo
  actions: CardActions
  /** v7-W5：排队超过 30 秒（或页面已停止轮询）时显示“立即计算”。 */
  statNow?: boolean
  statBusy?: boolean
}) {
  const updating = isStrategyUpdating(item)
  const bt = updating ? null : item.backtest
  const [showRule, setShowRule] = useState(false)
  const verdict = strategyVerdict(item)
  const stale = updating ? '' : item.pendingNote === verdict.text && bt?.dataTo
    ? `数据截至 ${bt.dataTo}`
    : staleSummaryText(item)
  const check = checkText(updating ? null : item.check)
  const checkPending = pendingCheckText(item)
  const target = targetLabel(item)
  const profile = tradeProfile(bt?.available ? bt : null)
  const benchDD = bt?.benchMaxDD ?? (item.check?.dataTo && bt?.dataTo && item.check.dataTo !== bt.dataTo ? null : item.check?.backtest?.benchMaxDD)
  const usesThermo = item.kind !== 'thermo' && item.uses?.includes('thermo')
  const href = pageHref('strategy-edit', { key: item.key })
  return (
    <article className="panel strat-card" data-strategy-card={item.key} data-home={item.home ? 'true' : undefined} data-check={check.status} aria-label={item.name}>
      <div className="strat-card-head">
        <h3 className="strat-card-name" data-strategy-name><a href={href}>{item.name}</a></h3>
        <span className="tag tag-muted" data-strategy-kind>{item.kindLabel}</span>
        <span className={`tag ${item.source === 'builtin' ? 'tag-muted' : 'tag-cold'}`} data-strategy-source>{SOURCE_LABEL[item.source] ?? item.source}</span>
        {item.home && <span className="tag tag-ok">首页在用</span>}
        {usesThermo && <HoverTip tip={USES_THERMO_TIP} className="tag tag-muted">用到大盘温度</HoverTip>}
        {check.status === 'fail' && <span className="tag tag-warn">未通过体检</span>}
      </div>
      <button type="button" className="strat-verdict" data-verdict={verdict.level} aria-haspopup="dialog" title="点开看怎么判断的" onClick={() => setShowRule(true)}>
        <b className="strat-verdict-label">{verdict.label}</b>
        <span data-evidence={bt?.available ? 'backtest' : undefined}>{verdict.text}</span>
      </button>
      {stale && <div className="strat-card-sub" data-stat-stale={bt?.dataTo}>{stale}</div>}
      <p className="strat-card-summary" title={item.summary}>
        {target && <SecName code={target.code} name={target.name} className="mr-1.5" />}
        {/* 白话规则以“名称 代码：”开头时（服务端统一的写法），开头那段换成名称 + 代码标签，不重复写 */}
        {summaryBody(item.summary, target)}
      </p>
      {bt?.available && (
        <details className="strat-card-more">
          <summary>看数字<span className="strat-card-sub"> · {backtestSpan(bt)}{item.kind === 'multifactor' && ' · 对照沪深300 全收益（含分红）'}</span></summary>
          <dl>
            <div><dt>年化</dt><dd><b className={`mono ${toneOf(bt.cagr)}`} data-evidence="backtest">{pctText(bt.cagr) || '算不出'}</b>
              {bt.benchCagr != null && <span className="strat-card-sub"> 基准 {pctText(bt.benchCagr)}</span>}</dd></div>
            {bt.oosCagr != null && <div><dt>样本外</dt><dd><b className={`mono ${toneOf(bt.oosCagr)}`} data-evidence="backtest">{pctText(bt.oosCagr)}</b>
              {bt.oosBenchCagr != null && <span className="strat-card-sub"> 基准 {pctText(bt.oosBenchCagr)}</span>}</dd></div>}
            {bt.maxDD != null && <div><dt>最大回撤</dt><dd><b className="mono down" data-evidence="backtest">{pctText(bt.maxDD)}</b>
              {benchDD != null && <span className="strat-card-sub"> 基准 {pctText(benchDD)}</span>}</dd></div>}
            {profile && <div><dt>交易</dt><dd>{profile}</dd></div>}
            {check.status !== 'unsupported' && <div><dt>体检</dt><dd>
              {checkPending ? <span data-check-pending="">{checkPending}</span> : <>{check.text}{check.reason && <span className="strat-card-reason"> · {check.reason}</span>}</>}</dd></div>}
            {item.live?.tracking && <div><dt>上线</dt><dd><b data-evidence="live">{liveText(item.live, item.kind)}</b></dd></div>}
          </dl>
        </details>
      )}
      {statNow && actions.onStatNow && (
        <button type="button" className="btn btn-ghost h-7 px-2 self-start" data-action="stat-now" disabled={statBusy}
          onClick={() => actions.onStatNow?.(item)}>{statBusy ? '正在计算…' : '立即计算'}</button>
      )}
      <div className="strat-card-actions">
        <div className="flex items-center gap-2">
          <a className="btn h-8 px-3 no-underline" href={href}>打开</a>
          {item.bindings?.length ? <button type="button" className="btn btn-ghost h-8 px-2.5" data-action="edit-binding" onClick={() => actions.onBind(item)}>修改跟踪</button>
            : canStartTracking(item) && <button type="button" className="btn btn-ghost h-8 px-2.5" data-action="track" title="每个交易日收盘后记下它的信号，攒上线成绩；默认只记录，不下单" onClick={() => actions.onBind(item, true)}>开始跟踪</button>}
        </div>
        {item.hidden && <button type="button" className="btn btn-ghost h-8 px-2.5" data-action="unhide" onClick={() => actions.onHide(item, false)}>取消隐藏</button>}
        <Menu label={<MoreHorizontal className="h-4 w-4" aria-label="更多操作" />} title="更多操作" items={strategyMenuItems(item, actions)}
          buttonAttrs={{ 'data-strategy-menu': '' }} />
      </div>
      {showRule && <VerdictDialog name={item.name} verdict={verdict} onClose={() => setShowRule(false)} />}
    </article>
  )
}
