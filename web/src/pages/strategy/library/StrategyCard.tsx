import { MoreHorizontal } from 'lucide-react'
import type { StrategyItem, StrategyPendingInfo } from '../../../api/types'
import { pageHref } from '../../../navigationModel'
import { SecName } from '../../../ui/SecName'
import { HoverTip } from '../../../ui/Term'
import { Menu, type MenuItem } from './Menu'
import {
  backtestEmptyText, backtestSpan, checkText, liveText, pctText, pendingCheckText, SOURCE_LABEL, staleSummaryText, summaryBody, targetLabel, toneOf, tradeProfile, USES_THERMO_TIP,
} from './libraryModel'

export type CardActions = {
  onCopy: (item: StrategyItem) => void
  onHide: (item: StrategyItem, hidden: boolean) => void
  onDelete: (item: StrategyItem) => void
  onActivate: (item: StrategyItem) => void
  /** v6-W7：打开 W1b 的绑定对话框（上模拟盘跟踪）。 */
  onBind: (item: StrategyItem) => void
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
  out.push({ key: 'bind', action: 'bind', label: '上模拟盘跟踪', onSelect: () => actions.onBind(item) })
  if (item.source !== 'builtin') out.push({ key: 'delete', action: 'delete', label: '删除', danger: true, onSelect: () => actions.onDelete(item) })
  return out
}

/**
 * v6-W6（方案 6.1、2.1）：策略卡。5 项信息：标题行（名称 + 类型 + 来源 + 状态）、一句白话规则、回测数字、交易画像、两段可信度。
 * 回测数字带“回测 起–止”抬头和 data-evidence="backtest"，上线一格带“上线”和 data-evidence="live"，两者不同格。
 * 不写“推荐”，不写“战绩”；超额不在前端相减，只并排写策略年化和基准年化。
 */
export function StrategyCard({ item, actions, statNow = false, statBusy = false }: {
  item: StrategyItem & StrategyPendingInfo
  actions: CardActions
  /** v7-W5：排队超过 30 秒（或页面已停止轮询）时显示“立即计算”。 */
  statNow?: boolean
  statBusy?: boolean
}) {
  const bt = item.backtest
  const empty = backtestEmptyText(item)
  const stale = staleSummaryText(item)
  const check = checkText(item.check)
  const checkPending = pendingCheckText(item)
  const target = targetLabel(item)
  const profile = tradeProfile(bt?.available ? bt : null)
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
      <p className="strat-card-summary" title={item.summary}>
        {target && <SecName code={target.code} name={target.name} className="mr-1.5" />}
        {/* 白话规则以“名称 代码：”开头时（服务端统一的写法），开头那段换成名称 + 代码标签，不重复写 */}
        {summaryBody(item.summary, target)}
      </p>
      <div className="strat-card-bt">
        <div className="strat-card-label">{backtestSpan(bt?.available ? bt : null)}</div>
        {empty
          ? <div className="strat-card-empty">{empty}</div>
          : bt && (
            <div className="strat-card-nums">
              <span>年化 <b className={`mono ${toneOf(bt.cagr)}`} data-evidence="backtest">{pctText(bt.cagr) || '算不出'}</b>
                {bt.benchCagr != null && <span className="strat-card-sub"> · 基准 {pctText(bt.benchCagr)}</span>}</span>
              {bt.oosCagr != null && <span>样本外 <b className={`mono ${toneOf(bt.oosCagr)}`} data-evidence="backtest">{pctText(bt.oosCagr)}</b>
                {bt.oosBenchCagr != null && <span className="strat-card-sub"> · 基准 {pctText(bt.oosBenchCagr)}</span>}</span>}
              {bt.maxDD != null && <span>回撤 <b className="mono down" data-evidence="backtest">{pctText(bt.maxDD)}</b></span>}
            </div>
          )}
        {profile && <div className="strat-card-sub">{profile}</div>}
        {stale && <div className="strat-card-sub" data-stat-stale={bt?.dataTo}>{stale}</div>}
        {statNow && actions.onStatNow && (
          <button type="button" className="btn btn-ghost h-7 px-2 mt-1" data-action="stat-now" disabled={statBusy}
            onClick={() => actions.onStatNow?.(item)}>{statBusy ? '正在计算…' : '立即计算'}</button>
        )}
      </div>
      <div className="strat-card-foot">
        <span>体检 {checkPending ? <b data-check-pending="">{checkPending}</b> : check.tip
          ? <HoverTip tip={check.tip}><b>{check.text}</b></HoverTip>
          : <b className={check.status === 'fail' ? 'text-[var(--warn)]' : ''}>{check.text}</b>}
          {check.reason && <span className="strat-card-reason" title={check.reason}> · {check.reason}</span>}</span>
        <span>上线 <b data-evidence="live">{liveText(item.live)}</b></span>
      </div>
      <div className="strat-card-actions">
        <a className="btn h-8 px-3 no-underline" href={href}>打开</a>
        {item.hidden && <button type="button" className="btn btn-ghost h-8 px-2.5" data-action="unhide" onClick={() => actions.onHide(item, false)}>取消隐藏</button>}
        <Menu label={<MoreHorizontal className="h-4 w-4" aria-label="更多操作" />} title="更多操作" items={strategyMenuItems(item, actions)}
          buttonAttrs={{ 'data-strategy-menu': '' }} />
      </div>
    </article>
  )
}
