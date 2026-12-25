import { Wallet } from 'lucide-react'
import type { Overview, StrategyItem } from '../../api/types'
import { pageHref } from '../../navigationModel'
import { TIER_COLOR, TIER_SHORT, VALUATION_ANCHORS, temperatureMissingLine, valuationWindowLabel, zoneOf } from '../../temperature'
import { Panel } from '../../ui/Panel'
import { InsufficientState } from '../../ui/StateViews'
import { HoverTip, Term } from '../../ui/Term'
import { positionRuleNote } from '../../ui/trackRecordModel'
import { AdviceVerdict } from './AdviceVerdict'
import { blockedRemedy, temperatureDimsNote, temperatureMissingDims } from './todayModel'

/**
 * v5 右栏“仓位建议”（方案 6.1）：大字建议仓位 + 估值档 + 温度、一句依据（v11-P2，和策略库同一句）、“按此调模拟盘”。
 * 估值依据、仓位构成、规则说明放进悬停（L1）和 ⓘ（L2），不常驻；估值缺失时不给仓位（不按“合理”档冒充 50%），写清缺什么、一键补齐。
 * “按此调模拟盘”只打开模拟盘的调仓预览，确认后才下单，所有委托经核心风控。
 */
export function PositionPanel({ data, error, onFix, fixBusy, fixMessage, strategy, strategyNote, historyFilling }: {
  data: Overview | undefined
  /** 长历史还没就绪（首次安装的第二遍没做完）：缺广度时写“广度还在补历史”。 */
  historyFilling?: boolean
  /** 首页在用的那条策略；没取到、或和这个仓位不是同一版参数时为空（adviceBasis）。 */
  strategy?: StrategyItem
  /** 依据写不出来时的一句话。 */
  strategyNote?: string
  error: string
  onFix: () => void
  fixBusy: boolean
  fixMessage: string
}) {
  const d = data?.last
  // v7 H3：今天的温度没算出时直说（与研究页同一句，temperatureMissingLine）；上一交易日的温度写明日期，只作参考。
  const tempMissing = d && d.tS == null ? temperatureMissingLine(data?.prev, data?.temperatureBlocked) : null
  const pos = data?.position
  const p = data?.params
  const mode = p?.valuationMode ?? 'erp'
  const zone = d ? zoneOf(d.tS) : null
  const pct = pos ? Math.round(pos.weight * 100) : null
  const base = pos ? Math.round(pos.base * 100) : 0
  const overlay = pos ? Math.round(pos.overlay * 100) : 0
  const ruleNote = positionRuleNote(pos?.rule)
  // 空库初期缺全市场日线时广度算不出，温度按其余三维算：注明（数据异常，常驻），不让人以为四维都在。
  const dimsNote = temperatureDimsNote(temperatureMissingDims(d, p?.weights), historyFilling)
  const win = valuationWindowLabel(Number(p?.valuationWindow ?? 2520))
  const basis = d && d.v != null && mode === 'erp' && d.erp != null
    ? `股债利差 ${(d.erp * 100).toFixed(2)}%，高于${win} ${Math.round(100 - d.v)}% 的时间（越高越便宜）`
    : d && d.v != null && mode !== 'neutral' ? `${win}${VALUATION_ANCHORS[mode]}` : ''
  const split = pct == null ? '' : ruleNote ? `股票 ${pct}% · 现金 ${Math.max(0, 100 - pct)}%（只看估值）` : `底仓 ${base}% · 择时 ${overlay > 0 ? '+' : ''}${overlay}% · 现金 ${Math.max(0, 100 - pct)}%`
  const meta = `${data?.index ?? '沪深300'}${d?.date ? ` · ${d.date.slice(5)}` : ''}`
  return (
    <Panel title={<Term k="positionAdvice">仓位建议</Term>} aria-label="仓位建议" helpKey="position" data-ux-block="position" className="today-position"
      meta={data ? <span className="mono">{meta}</span> : undefined}
      loading={!data && !error} loadingLabel="正在读取仓位建议…" error={!data && error ? `仓位建议加载失败：${error}` : undefined}>
      <div className="px-3 py-2">
        {!d ? <p className="today-empty m-0 p-0">首次初始化完成核心指标后给出仓位建议</p>
          : pos && pct != null ? <>
            <div className="advice-row">
              <b className="advice-num" aria-label={`建议仓位 ${pct}%`}>{pct}%</b>
              {d.tier && (() => {
                const tag = <span className="tag" style={{ color: TIER_COLOR[d.tier], background: `color-mix(in srgb, ${TIER_COLOR[d.tier]} 14%, transparent)` }}>估值{TIER_SHORT[d.tier] ?? d.tier}</span>
                return basis ? <HoverTip tip={<><span className="mt-tip-label">估值依据</span>{basis}</>}>{tag}</HoverTip> : tag
              })()}
              {d.tS != null
                ? <span className="text-xs text-[var(--ink-2)]" title="市场情绪温度：≤20° 冰点，≥80° 过热"><Term k="temperature">温度</Term> <span className="mono">{d.tS.toFixed(1)}°</span> {zone?.label ?? ''}</span>
                : <span className="text-xs text-[var(--warn)]" data-temperature-missing="" title={tempMissing?.title}>{tempMissing?.text}</span>}
            </div>
            {dimsNote && <p className="today-warn m-0 p-0" title={historyFilling ? '市场广度要用每只股票多年的日线，现在只取了最近一年多；更早的历史补完后自动按四维重算' : '温度计有四个维度；缺数的维度不参与，数据补齐后自动按四维重算'}>{dimsNote}</p>}
            <HoverTip tip={<><span className="mt-tip-label">{split}</span>{ruleNote}</>} className="today-alloc-tip">
              <span className="alloc" role="img" aria-label={split}>
                <span style={{ width: `${Math.max(0, Math.min(100, pct))}%`, background: 'var(--accent)' }} />
              </span>
            </HoverTip>
            {strategy ? <AdviceVerdict item={strategy} /> : strategyNote ? <p className="advice-verdict m-0 text-[var(--ink-3)]">{strategyNote}</p> : null}
            <div className="mt-2 flex flex-wrap gap-2">
              <a className="btn h-7 no-underline" href={pageHref('valuation')} title={basis ? `${basis}；点开看估值雷达、温度计四维与算法推导` : '估值雷达、温度计四维、算法推导'}>为什么是 {pct}%？</a>
              <a className="btn btn-primary h-7 no-underline" href={pageHref('sim', { action: 'rebalance' })} data-ux-block="rebalance" title="按这个建议仓位测算模拟盘调仓清单，预览确认后才下单（经风控）"><Wallet size={13} />按此调模拟盘 →</a>
            </div>
          </> : <div className="grid gap-1.5">
            <InsufficientState compact title="仓位建议暂不给出"
              missing={data?.positionBlocked?.reason ?? '估值输入不全，估值档还没算出来'}
              impact="仓位建议（不会按“合理”档冒充 50%）"
              remedy={blockedRemedy(data?.positionBlocked)}
              eta={data?.positionBlocked?.fix.estimate}
              action={{ label: fixBusy ? '正在开始…' : data?.positionBlocked?.fix.label ?? '补齐核心指标', onClick: onFix, disabled: fixBusy }} />
            {d.tS != null && <p className="m-0 text-xs text-[var(--ink-2)]">温度 {d.tS.toFixed(1)}° {zone?.label ?? ''}（只作参考）</p>}
            {fixMessage && <p className="muted m-0 text-xs" role="status">{fixMessage}</p>}
          </div>}
      </div>
    </Panel>
  )
}
