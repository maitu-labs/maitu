import { Plus } from 'lucide-react'
import type { CustomRule, CustomSpec, RotationSpec, StrategyIndex } from '../../../api/types'
import { IndexOptions, RULE_DEFS, RuleRow } from '../backtest/CustomStrategyRules'

// v6-W4b：草稿页左栏的“规则片”（方案 6.3）。条件行复用 CustomStrategyRules 的 RuleRow（只读引用，不改它）；
// 改动交给页面，页面延迟 600ms 再回测并生成新版本。

const num = (v: number | undefined, d = 0) => (v == null || !Number.isFinite(v) ? d : v)
const NUM_INPUT = 'h-7 w-16 rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs mono text-[var(--ink)]'

function NumField({ label, value, onChange, min = 0, max = 300, step = 1, suffix }: {
  label: string; value: number; onChange: (v: number) => void; min?: number; max?: number; step?: number; suffix?: string
}) {
  return (
    <label className="inline-flex items-center gap-1 text-xs text-[var(--ink-2)]">
      <span>{label}</span>
      <input type="number" className={NUM_INPUT} min={min} max={max} step={step} value={value}
        onChange={(e) => { const v = e.target.valueAsNumber; onChange(Number.isFinite(v) ? Math.min(max, Math.max(min, v)) : min) }} />
      {suffix && <span>{suffix}</span>}
    </label>
  )
}

function RuleGroup({ side, title, rules, logic, onRules, onLogic }: {
  side: 'buy' | 'sell'; title: string; rules: CustomRule[]; logic: 'and' | 'or'
  onRules: (next: CustomRule[]) => void; onLogic: (next: 'and' | 'or') => void
}) {
  return (
    <div className="draft-rule-group" data-side={side}>
      <div className="flex flex-wrap items-center gap-2">
        <strong className="text-sm">{title}</strong>
        <select aria-label={`${title}条件的组合方式`} className="h-7 rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs"
          value={logic} onChange={(e) => onLogic(e.target.value as 'and' | 'or')}>
          <option value="and">全部满足</option>
          <option value="or">任一满足</option>
        </select>
        <button type="button" className="btn btn-sm inline-flex items-center gap-1" disabled={rules.length >= 12}
          onClick={() => onRules([...rules, RULE_DEFS.ma_cross.defaultRule(side)])}>
          <Plus size={13} aria-hidden="true" />加一条
        </button>
      </div>
      {rules.length === 0 && <p className="m-0 text-sm text-[var(--ink-2)]">{side === 'buy' ? '还没有买入条件。' : '没有卖出条件（只靠止损止盈离场）。'}</p>}
      <div className="grid gap-1.5">
        {rules.map((r, i) => (
          <RuleRow key={i} rule={r} side={side}
            onChange={(next) => onRules(rules.map((x, j) => (j === i ? next : x)))}
            onRemove={() => onRules(rules.filter((_, j) => j !== i))} />
        ))}
      </div>
    </div>
  )
}

/** 条件择时的规则片：标的、买入、卖出、止损止盈、仓位节奏（折叠）。 */
export function RuleEditor({ spec, indices, onChange }: { spec: CustomSpec; indices: StrategyIndex[]; onChange: (next: CustomSpec) => void }) {
  const set = (patch: Partial<CustomSpec>) => onChange({ ...spec, ...patch })
  const isIndex = !spec.target.kind || spec.target.kind === 'index'
  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <strong>标的</strong>
        {isIndex ? (
          <select aria-label="标的指数" className="h-8 rounded border border-[var(--line-strong)] bg-[var(--panel)] px-2 text-sm" value={spec.target.code}
            onChange={(e) => set({ target: { kind: 'index', code: e.target.value, name: indices.find((x) => x.code === e.target.value)?.name ?? e.target.value } })}>
            {!indices.some((x) => x.code === spec.target.code) && <option value={spec.target.code}>{spec.target.name || spec.target.code}</option>}
            <IndexOptions indices={indices} />
          </select>
        ) : (
          <span>{spec.target.name} <span className="mono text-[var(--ink-2)]">{spec.target.code}</span></span>
        )}
      </div>
      <RuleGroup side="buy" title="买入" rules={spec.buyRules} logic={spec.buyLogic} onRules={(buyRules) => set({ buyRules })} onLogic={(buyLogic) => set({ buyLogic })} />
      <RuleGroup side="sell" title="卖出" rules={spec.sellRules} logic={spec.sellLogic} onRules={(sellRules) => set({ sellRules })} onLogic={(sellLogic) => set({ sellLogic })} />
      <div className="flex flex-wrap items-center gap-3">
        <NumField label="止损" suffix="%" value={num(spec.stopLossPct)} onChange={(stopLossPct) => set({ stopLossPct })} />
        <NumField label="止盈" suffix="%" value={num(spec.takeProfitPct)} onChange={(takeProfitPct) => set({ takeProfitPct })} />
        <NumField label="移动止盈" suffix="%" value={num(spec.trailingPct)} onChange={(trailingPct) => set({ trailingPct })} />
      </div>
      <details className="draft-pacing">
        <summary className="cursor-pointer text-sm">仓位节奏</summary>
        <div className="mt-2 flex flex-wrap items-center gap-3">
          <NumField label="最大仓位" suffix="%" min={10} max={100} step={10} value={Math.round(num(spec.positionPct, 1) * 100) || 100} onChange={(v) => set({ positionPct: v / 100 })} />
          <NumField label="每次加仓" suffix="%" max={100} step={10} value={Math.round(num(spec.buyStepPct) * 100)} onChange={(v) => set({ buyStepPct: v / 100 })} />
          <NumField label="每次减仓" suffix="%" max={100} step={10} value={Math.round(num(spec.sellStepPct) * 100)} onChange={(v) => set({ sellStepPct: v / 100 })} />
          <NumField label="冷却" suffix="日" max={250} value={num(spec.cooldownDays)} onChange={(cooldownDays) => set({ cooldownDays })} />
          <NumField label="逢跌补仓" suffix="%" value={num(spec.addDropPct)} onChange={(addDropPct) => set({ addDropPct })} />
        </div>
      </details>
    </div>
  )
}

/** 轮动的规则片：标的池、回看、排名指标、调仓频率、持有数、权重、避险。 */
export function RotationEditor({ spec, names, onChange }: { spec: RotationSpec; names: Record<string, string>; onChange: (next: RotationSpec) => void }) {
  const set = (patch: Partial<RotationSpec>) => onChange({ ...spec, ...patch })
  const select = 'h-7 rounded border border-[var(--line-strong)] bg-[var(--panel)] px-1.5 text-xs'
  return (
    <div className="grid gap-3 text-sm">
      <div className="grid gap-1">
        <strong>标的池</strong>
        <div className="flex flex-wrap gap-1.5">
          {spec.universe.map((code) => (
            <span key={code} className="draft-pool-chip">
              {names[code] ? `${names[code]} ` : ''}<span className="mono">{code}</span>
              {spec.universe.length > 2 && (
                <button type="button" className="draft-pool-x" aria-label={`从标的池去掉 ${code}`} onClick={() => set({ universe: spec.universe.filter((c) => c !== code), top: Math.min(spec.top, spec.universe.length - 1) })}>×</button>
              )}
            </span>
          ))}
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <NumField label="回看" suffix="日" min={2} max={500} value={spec.lookback} onChange={(lookback) => set({ lookback })} />
        <label className="inline-flex items-center gap-1 text-xs text-[var(--ink-2)]">排名按
          <select className={select} value={spec.factor} onChange={(e) => set({ factor: e.target.value as RotationSpec['factor'] })}>
            <option value="roc">涨幅</option><option value="sharpe">夏普比率</option><option value="slope_r2">趋势强度</option>
          </select>
        </label>
        <label className="inline-flex items-center gap-1 text-xs text-[var(--ink-2)]">调仓
          <select className={select} value={spec.frequency} onChange={(e) => set({ frequency: e.target.value as RotationSpec['frequency'], every: e.target.value === 'days' ? spec.every || 20 : spec.every })}>
            <option value="monthly">每月</option><option value="weekly">每周</option><option value="days">每 N 个交易日</option>
          </select>
        </label>
        {spec.frequency === 'days' && <NumField label="N" min={1} max={250} value={spec.every || 20} onChange={(every) => set({ every })} />}
        <NumField label="持有" suffix="只" min={1} max={spec.universe.length} value={spec.top} onChange={(top) => set({ top })} />
        <label className="inline-flex items-center gap-1 text-xs text-[var(--ink-2)]">权重
          <select className={select} value={spec.weighting} onChange={(e) => set({ weighting: e.target.value as RotationSpec['weighting'] })}>
            <option value="equal">等权</option><option value="inverse_vol">波动倒数</option>
          </select>
        </label>
        <label className="inline-flex items-center gap-1 text-xs text-[var(--ink-2)]">避险
          <select className={select} value={spec.filter} onChange={(e) => set({ filter: e.target.value as RotationSpec['filter'], filterMA: e.target.value === 'ma' ? spec.filterMA || 60 : spec.filterMA })}>
            <option value="none">不避险</option><option value="positive">涨幅为负时空仓</option><option value="ma">跌破均线时空仓</option>
          </select>
        </label>
        {spec.filter === 'ma' && <NumField label="均线" suffix="日" min={2} max={500} value={spec.filterMA || 60} onChange={(filterMA) => set({ filterMA })} />}
      </div>
    </div>
  )
}
