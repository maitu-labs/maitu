import { X } from 'lucide-react'
import { type CustomRule, type CustomRuleOp, type CustomRuleType, type CustomSpec, type StrategyIndex } from '../../../api'
import { describeDrawdown, drawdownOps } from '../drawdown.ts'

export type RuleDef = {
  label: string
  group: '趋势均线' | '动量震荡' | '量价波动' | '大盘与估值'
  ops: { id: CustomRuleOp; label: string }[]
  p1Label?: string
  p2Label?: string
  valLabel?: string
  valStep?: number
  defaultRule: (side: 'buy' | 'sell') => CustomRule
}

const fundamentalRule = (type: CustomRuleType, label: string, value: number, lower = false): RuleDef => ({
  group: '大盘与估值', label, valLabel: '阈值 (%)', valStep: 1,
  ops: [{ id: 'gte', label: '≥' }, { id: 'lte', label: '≤' }],
  defaultRule: (side) => ({ type, value, op: (side === 'buy') !== lower ? 'gte' : 'lte' }),
})

export const RULE_DEFS: Record<CustomRuleType, RuleDef> = {
  roe: fundamentalRule('roe', '净资产收益率 ROE', 10),
  div_yield: fundamentalRule('div_yield', '滚动股息率', 3),
  profit_yoy: fundamentalRule('profit_yoy', '净利润同比', 10),
  debt_ratio: fundamentalRule('debt_ratio', '资产负债率', 60, true),
  ma_cross: {
    group: '趋势均线',
    label: '双均线交叉 (MA)',
    ops: [
      { id: 'cross_up', label: '金叉上穿' },
      { id: 'cross_down', label: '死叉下穿' },
      { id: 'gt', label: '快线 > 慢线' },
      { id: 'lt', label: '快线 < 慢线' },
    ],
    p1Label: '快线',
    p2Label: '慢线',
    defaultRule: (side) => ({ type: 'ma_cross', op: side === 'buy' ? 'cross_up' : 'cross_down', param1: 20, param2: 60 }),
  },
  price_ma: {
    group: '趋势均线',
    label: '收盘价与均线',
    ops: [
      { id: 'cross_up', label: '上穿均线' },
      { id: 'cross_down', label: '跌破均线' },
      { id: 'gt', label: '站上均线' },
      { id: 'lt', label: '低于均线' },
    ],
    p1Label: '周期',
    defaultRule: (side) => ({ type: 'price_ma', op: side === 'buy' ? 'gt' : 'lt', param1: 60 }),
  },
  breakout: {
    group: '趋势均线',
    label: '海龟通道突破',
    ops: [
      { id: 'gt', label: '突破 N 日新高' },
      { id: 'lt', label: '跌破 N 日新低' },
    ],
    p1Label: '天数',
    defaultRule: (side) => ({ type: 'breakout', op: side === 'buy' ? 'gt' : 'lt', param1: side === 'buy' ? 20 : 10 }),
  },
  macd: {
    group: '趋势均线',
    label: 'MACD (12,26,9)',
    ops: [
      { id: 'cross_up', label: '金叉' },
      { id: 'cross_down', label: '死叉' },
      { id: 'gt', label: '多头 (DIF>DEA)' },
      { id: 'lt', label: '空头 (DIF<DEA)' },
    ],
    defaultRule: (side) => ({ type: 'macd', op: side === 'buy' ? 'cross_up' : 'cross_down' }),
  },
  rsi: {
    group: '动量震荡',
    label: 'RSI 强弱指标',
    ops: [
      { id: 'lt', label: '<' },
      { id: 'lte', label: '≤' },
      { id: 'gt', label: '>' },
      { id: 'gte', label: '≥' },
      { id: 'cross_up', label: '上穿' },
      { id: 'cross_down', label: '下穿' },
    ],
    p1Label: '周期',
    valLabel: '阈值',
    valStep: 5,
    defaultRule: (side) => ({ type: 'rsi', op: side === 'buy' ? 'lt' : 'gt', param1: 14, value: side === 'buy' ? 30 : 70 }),
  },
  kdj: {
    group: '动量震荡',
    label: 'KDJ 随机指标',
    ops: [
      { id: 'cross_up', label: 'K 上穿 D 金叉' },
      { id: 'cross_down', label: 'K 下穿 D 死叉' },
      { id: 'lt', label: 'J 值 < 阈值' },
      { id: 'gt', label: 'J 值 > 阈值' },
    ],
    p1Label: '周期',
    valLabel: 'J阈值',
    valStep: 5,
    defaultRule: (side) => ({ type: 'kdj', op: side === 'buy' ? 'cross_up' : 'cross_down', param1: 9, value: side === 'buy' ? 15 : 85 }),
  },
  bias: {
    group: '动量震荡',
    label: '乖离率 BIAS %',
    ops: [
      { id: 'lte', label: '≤ (超跌)' },
      { id: 'gte', label: '≥ (超涨)' },
    ],
    p1Label: '均线',
    valLabel: '偏离%',
    valStep: 1,
    defaultRule: (side) => ({ type: 'bias', op: side === 'buy' ? 'lte' : 'gte', param1: 20, value: side === 'buy' ? -8 : 10 }),
  },
  roc: {
    group: '动量震荡',
    label: 'N 日涨跌幅 %',
    ops: [
      { id: 'lt', label: '<' },
      { id: 'gt', label: '>' },
    ],
    p1Label: '天数',
    valLabel: '涨幅%',
    valStep: 1,
    defaultRule: (side) => ({ type: 'roc', op: side === 'buy' ? 'lt' : 'gt', param1: 20, value: side === 'buy' ? -8 : 15 }),
  },
  drawdown: {
    group: '量价波动',
    label: '距高点回撤 %',
    ops: drawdownOps,
    p1Label: '回看日',
    valLabel: '回撤%',
    defaultRule: (side) => ({ type: 'drawdown', op: side === 'buy' ? 'lte' : 'gte', param1: 60, value: side === 'buy' ? 12 : 3 }),
  },
  boll: {
    group: '量价波动',
    label: '布林带 (2σ)',
    ops: [
      { id: 'lt', label: '跌破下轨' },
      { id: 'gt', label: '突破上轨' },
      { id: 'cross_up', label: '上穿中轨' },
      { id: 'cross_down', label: '跌破中轨' },
    ],
    p1Label: '周期',
    defaultRule: (side) => ({ type: 'boll', op: side === 'buy' ? 'lt' : 'gt', param1: 20 }),
  },
  vol_ratio: {
    group: '量价波动',
    label: '量比 (成交量/均量)',
    ops: [
      { id: 'gt', label: '> (放量)' },
      { id: 'lt', label: '< (缩量)' },
    ],
    p1Label: '均量日',
    valLabel: '倍数',
    valStep: 0.2,
    defaultRule: (side) => ({ type: 'vol_ratio', op: side === 'buy' ? 'gt' : 'lt', param1: 20, value: side === 'buy' ? 1.5 : 0.7 }),
  },
  atr_pct: {
    group: '量价波动',
    label: '波动率 ATR %',
    ops: [
      { id: 'lt', label: '< (低波)' },
      { id: 'gt', label: '> (高波)' },
    ],
    p1Label: '周期',
    valLabel: '波幅%',
    valStep: 0.5,
    defaultRule: (side) => ({ type: 'atr_pct', op: side === 'buy' ? 'lt' : 'gt', param1: 14, value: side === 'buy' ? 2.5 : 4.5 }),
  },
  thermo: {
    group: '大盘与估值',
    label: '大盘温度计 (T_s)',
    ops: [
      { id: 'lte', label: '≤ (冷/冰点)' },
      { id: 'gte', label: '≥ (热/过热)' },
    ],
    valLabel: '温度°',
    valStep: 5,
    defaultRule: (side) => ({ type: 'thermo', op: side === 'buy' ? 'lte' : 'gte', value: side === 'buy' ? 25 : 75 }),
  },
  valuation: {
    group: '大盘与估值',
    label: '大盘估值分位 (V)',
    ops: [
      { id: 'lte', label: '≤ (低估)' },
      { id: 'gte', label: '≥ (偏贵)' },
    ],
    valLabel: '分位°',
    valStep: 5,
    defaultRule: (side) => ({ type: 'valuation', op: side === 'buy' ? 'lte' : 'gte', value: side === 'buy' ? 30 : 75 }),
  },
  pe: {
    group: '大盘与估值',
    label: '标的 PE(TTM)',
    ops: [
      { id: 'lte', label: '≤' },
      { id: 'gte', label: '≥' },
    ],
    valLabel: 'PE',
    valStep: 1,
    defaultRule: (side) => ({ type: 'pe', op: side === 'buy' ? 'lte' : 'gte', value: side === 'buy' ? 15 : 30 }),
  },
  pb: {
    group: '大盘与估值',
    label: '标的 PB',
    ops: [
      { id: 'lte', label: '≤' },
      { id: 'gte', label: '≥' },
    ],
    valLabel: 'PB',
    valStep: 0.2,
    defaultRule: (side) => ({ type: 'pb', op: side === 'buy' ? 'lte' : 'gte', value: side === 'buy' ? 1.5 : 4 }),
  },
}

export const RULE_GROUPS: RuleDef['group'][] = ['趋势均线', '动量震荡', '量价波动', '大盘与估值']

export const DEFAULT_SPEC: CustomSpec = {
  target: { kind: 'index', code: '000300', name: '沪深300' },
  buyLogic: 'or',
  buyRules: [
    { type: 'thermo', op: 'lte', value: 30 },
    { type: 'drawdown', op: 'lte', param1: 60, value: 12 },
  ],
  sellLogic: 'or',
  sellRules: [
    { type: 'thermo', op: 'gte', value: 75 },
    { type: 'bias', op: 'gte', param1: 20, value: 10 },
  ],
  positionPct: 1.0,
  buyStepPct: 0.3,
  sellStepPct: 0.5,
  cooldownDays: 5,
  addDropPct: 4,
  stopLossPct: 0,
  takeProfitPct: 0,
  trailingPct: 12,
  from: '2014-01-01',
  split: '2021-01-01',
  costBps: 5,
  execLag: 1,
}

export function copySpec(spec: CustomSpec): CustomSpec {
  const next = structuredClone(spec)
  next.buyRules ??= []
  next.sellRules ??= []
  return next
}

export function RuleRow({
  rule,
  side,
  onChange,
  onRemove,
}: {
  rule: CustomRule
  side: 'buy' | 'sell'
  onChange: (next: CustomRule) => void
  onRemove: () => void
}) {
  const def = RULE_DEFS[rule.type] ?? RULE_DEFS.ma_cross
  const showVal = def.valLabel && !(rule.type === 'kdj' && (rule.op === 'cross_up' || rule.op === 'cross_down'))
  return (
    <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-2 text-xs">
      <select
        className="h-7 rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs font-medium text-[var(--ink)]"
        value={rule.type}
        onChange={(e) => {
          const nextType = e.target.value as CustomRuleType
          onChange(RULE_DEFS[nextType].defaultRule(side))
        }}
      >
        {RULE_GROUPS.map((grp) => (
          <optgroup key={grp} label={grp}>
            {(Object.keys(RULE_DEFS) as CustomRuleType[])
              .filter((k) => RULE_DEFS[k].group === grp)
              .map((k) => (
                <option key={k} value={k}>
                  {RULE_DEFS[k].label}
                </option>
              ))}
          </optgroup>
        ))}
      </select>

      {/* v6-W6：周期、阈值框放得下三位数（200、120）加上下箭头，左栏窄时整行换行。 */}
      {def.p1Label && (
        <label className="inline-flex items-center gap-1 text-[11px] text-[var(--ink-2)]">
          <span>{def.p1Label}</span>
          <input
            type="number"
            min={2}
            max={500}
            className="h-7 w-[5.25rem] rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs mono text-[var(--ink)]"
            value={rule.param1 ?? 20}
            onChange={(e) => onChange({ ...rule, param1: Math.max(1, e.target.valueAsNumber || 1) })}
          />
        </label>
      )}

      <select
        className="h-7 rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs text-[var(--ink)]"
        value={rule.op}
        onChange={(e) => onChange({ ...rule, op: e.target.value as CustomRuleOp })}
      >
        {def.ops.map((o) => (
          <option key={o.id} value={o.id}>
            {o.label}
          </option>
        ))}
      </select>

      {def.p2Label && (
        <label className="inline-flex items-center gap-1 text-[11px] text-[var(--ink-2)]">
          <span>{def.p2Label}</span>
          <input
            type="number"
            min={2}
            max={500}
            className="h-7 w-[5.25rem] rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs mono text-[var(--ink)]"
            value={rule.param2 ?? 60}
            onChange={(e) => onChange({ ...rule, param2: Math.max(1, e.target.valueAsNumber || 1) })}
          />
        </label>
      )}

      {showVal && (
        <label className="inline-flex items-center gap-1 text-[11px] text-[var(--ink-2)]">
          <span>{def.valLabel}</span>
          <input
            type="number"
            step={rule.type === 'drawdown' ? 'any' : def.valStep ?? 1}
            min={rule.type === 'drawdown' ? 0 : undefined}
            className="h-7 w-[5.25rem] rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs mono text-[var(--ink)]"
            value={rule.type === 'drawdown' ? Math.abs(rule.value ?? 0) : rule.value ?? 0}
            onChange={(e) => {
              const v = e.target.valueAsNumber
              if (!Number.isNaN(v)) onChange({ ...rule, value: rule.type === 'drawdown' ? Math.abs(v) : v })
            }}
          />
        </label>
      )}

      <button
        type="button"
        onClick={onRemove}
        title="删除此条件"
        aria-label="删除此条件"
        className="ml-auto rounded p-1 text-[var(--ink-3)] hover:bg-[var(--panel-2)] hover:text-[var(--bad)]"
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}

export function describeRules(rules: CustomRule[], logic: 'and' | 'or', side: 'buy' | 'sell') {
  return rules.map(rule => {
    if (rule.type === 'drawdown') return describeDrawdown(rule)
    const def = RULE_DEFS[rule.type]
    const defaults = def.defaultRule(side)
    const args = [def.p1Label ? rule.param1 ?? defaults.param1 : undefined, def.p2Label ? rule.param2 ?? defaults.param2 : undefined].filter(v => v != null)
    const threshold = def.valLabel ? ` ${rule.value ?? defaults.value ?? 0}` : ''
    return `${def.label}${args.length ? `(${args.join(', ')})` : ''} ${def.ops.find(op => op.id === rule.op)?.label ?? rule.op}${threshold}`
  }).join(logic === 'and' ? ' 且 ' : ' 或 ')
}

export function IndexOptions({ indices }: { indices: StrategyIndex[] }) {
  return <>
    {['境内宽基', '海外与宏观'].map((group, i) => <optgroup key={group} label={group}>
      {indices.filter(({ code }) => code.startsWith('global:') === (i === 1)).map(({ code, name }) => <option key={code} value={code}>{name}</option>)}
    </optgroup>)}
  </>
}

