import { useEffect, useMemo, useRef, useState } from 'react'
import { Link2 } from 'lucide-react'
import { api, type SimAccount, type SimBindableStrategy, type SimBindingBudget, type SimBindingInfo, type SimBindingMode, type SimBindingPreview, type SimBindingsResp, type SimCheckStatus } from '../api'
import { STRATEGY_UPDATING } from '../strategyStatus'
import { money, pct } from '../fmt'
import { Modal } from './Modal'
import { RebalancePreview } from './RebalancePreview'
import { ErrorState, LoadingState } from './StateViews'

/**
 * 绑定对话框“上模拟盘跟踪”（方案 v6 §6.5）：账户、资金上限（默认 30%，显示折合金额和剩余可分配比例）、
 * 方式（只记录 / 提案审批 / 自动模拟；AI 来源或体检未通过时“自动模拟”不可选并写明原因）、指数标的映射到的 ETF。
 * 保存前可选“先试算”，保存后仍能立即试算。是否允许自动模拟以服务端为准（PUT bindings 会再校验一次），这里只负责把原因写在选项旁边。
 */
export const BIND_MODES: { mode: SimBindingMode; label: string; hint: string }[] = [
  { mode: 'track', label: '只记录', hint: '不出提案、不下单，只在每个交易日收盘后记下目标仓位的变化，攒上线记录' },
  { mode: 'proposal', label: '提案审批', hint: '每个交易日收盘后出一份调仓提案，你批准后才提交模拟委托' },
  { mode: 'auto_sim', label: '自动模拟', hint: '收盘后按提案直接提交模拟委托（仍经过核心风控）' },
]
export const DEFAULT_BIND_ALLOC = 30

export function bindingDefaults(bindings: SimBindingBudget['bindings'], key: string, initialMode: SimBindingMode = 'proposal') {
  const existing = bindings.find(b => b.strategyKey === key)
  const used = bindings.reduce((sum, b) => sum + b.allocPct, 0)
  const percent = (x: number) => Math.max(0, Math.round(x * 10000) / 100)
  return {
    modifying: !!existing, alloc: existing ? percent(existing.allocPct) : DEFAULT_BIND_ALLOC,
    mode: existing?.mode ?? initialMode, free: percent(1 - used), limit: percent(1 - used + (existing?.allocPct ?? 0)),
  }
}

const INDEX_ETF: Record<string, string> = { '000300': '510300' }

/** “自动模拟”不可选的原因（与服务端 AutoSimBlock 同一规则）；空串表示可选。 */
export function autoSimBlockReason(s: Pick<SimBindableStrategy, 'source' | 'kind' | 'pendingNote'> | null, check: SimCheckStatus | undefined): string {
  if (!s) return ''
  if (s.source === 'ai') return 'AI 生成的策略（含它的副本）在 v6 只开放“只记录”和“提案审批”'
  if (s.kind === 'thermo') return ''
  if (check === 'updating' || s.pendingNote === STRATEGY_UPDATING) return STRATEGY_UPDATING
  if (check === 'fail') return '这条策略体检未通过，不能无人值守地自动下单'
  if (check === 'pass' || check === 'caution') return ''
  // v7-W5b：多因子有了 3 项体检（随策略库卡片在后台算，没有“重新体检”按钮），和服务端 AutoSimBlock 同一句。
  if (s.kind === 'multifactor') return '这条多因子方案的当前版本还没有体检结果，打开策略库等它算完（约几分钟）'
  return '这条策略的当前版本还没有体检，请先在策略页做一次体检'
}

/** 能不能上模拟盘：只作参照的内置策略（温度计信号持仓）不行；指数标的只有沪深300 映射到 ETF。 */
export function bindBlockReason(s: SimBindableStrategy): string {
  if (s.source === 'builtin' && s.kind === 'thermo' && !s.copyable) return '只作参照，不能上模拟盘'
  if (s.kind === 'rule' && s.target?.kind === 'index' && s.target.code && !INDEX_ETF[s.target.code]) {
    return `指数 ${s.target.name} ${s.target.code} 没有对应的场内 ETF 映射，请改用对应的场内 ETF`
  }
  if (s.kind === 'rule' && s.target?.kind === 'crypto') return '加密标的只支持回测与告警'
  return ''
}

/** 标的说明：指数映射到 ETF、温度计类映射到沪深300 ETF。 */
export function bindTargetNote(s: SimBindableStrategy | null): string {
  if (s?.kind === 'multifactor') return '多因子按最新收盘截面试算。首次提案或上期尚待处理时，非调仓日也可评估；之后按调仓节奏跟踪。'
  if (!s?.target) return ''
  if (s.kind === 'thermo') return '大盘择时策略在模拟盘上用沪深300ETF 510300 承接目标仓位'
  if (s.target.kind === 'index' && s.target.code && INDEX_ETF[s.target.code]) return `指数标的 ${s.target.name} ${s.target.code} 映射到场内 ETF ${INDEX_ETF[s.target.code]}`
  return ''
}

const SOURCE_TEXT: Record<string, string> = { builtin: '内置', user: '我的', ai: 'AI' }

export function nextEvalText(iso: string): string {
  if (!iso) return ''
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(iso)
  return m ? `${m[2]}-${m[3]} ${m[4]}:${m[5]}（收盘同步后）` : iso
}

/** 先给目标和买卖单，逐单风控与原持仓留在展开项。 */
export function bindingOrderSummary(p: SimBindingPreview) {
  const { orders, emptyReason } = p.plan
  if (!orders.length) return emptyReason || '未生成委托'
  const buys = orders.filter(o => o.side === 'buy').length
  const sells = orders.length - buys
  return [buys && `买入 ${buys} 笔`, sells && `卖出 ${sells} 笔`].filter(Boolean).join(' · ')
}

function BindingTrial({ p }: { p: SimBindingPreview }) {
  const { orders, prices, reservedCash } = p.plan
  const failed = p.checks.filter(Boolean).length
  const count = p.protected?.length ?? 0
  return <section className="grid min-w-0 gap-2 rounded-lg border border-[var(--line)] p-3 text-xs" aria-label="试算结果" aria-live="polite">
    <strong>{p.date} 收盘 · {p.mode === 'track' ? '只记录，假如调仓' : '预计调仓'}</strong>
    {p.gap && <span className="text-[var(--warn)]">{p.gap}，结果仅供参考</span>}
    {p.targetWeight != null && p.allocPct != null && <div>目标仓位 {pct(p.targetWeight, 1)} · 占账户 {pct(p.targetWeight * p.allocPct, 1)}</div>}
    {p.budget != null && <div>资金上限 {money(p.budget, 0)} 元{reservedCash ? ` · 其他挂单占款 ${money(reservedCash, 0)} 元` : ''}</div>}
    <div className="font-medium">{bindingOrderSummary(p)}</div>
    {orders.length > 0 && <ul className="m-0 grid max-h-32 gap-1 overflow-y-auto p-0">
      {orders.map((o, i) => <li key={i} className="flex flex-wrap items-baseline justify-between gap-x-2">
        <span>{p.names?.[o.code] || '名称待补'} {o.code}</span>
        <span className="mono">{o.side === 'buy' ? '买' : '卖'} {o.qty} 股{prices?.[o.code] ? ` · 约 ${money(prices[o.code] * o.qty, 0)} 元` : ''}</span>
      </li>)}
    </ul>}
    {failed > 0 && <span className="text-[var(--bad)]">{failed} 笔未通过风控预检</span>}
    {(orders.length > 0 || count > 0) && <details>
      <summary className="cursor-pointer text-[var(--accent)]">逐单风控与不会动的持仓（{count} 只）</summary>
      <RebalancePreview orders={orders} info={p} names={p.names} prices={prices}
        checks={p.checks} note={p.plan.note} date={p.date} emptyReason={bindingOrderSummary(p)} />
    </details>}
  </section>
}

export type BindStrategyDialogProps = {
  /** 固定账户（持仓页“策略跟踪”分段）；不给时在对话框里选账户（策略库、编辑页入口，W7 接入）。 */
  accountId?: number
  /** 从策略库或详情进来时，优先选中已在跟踪的账户，仍可换账户。 */
  preferredAccountId?: number
  /** 预选的策略（策略库入口）；编辑已有绑定时给 editing。 */
  strategyKey?: string
  specVersion?: string
  editing?: SimBindingInfo
  /** v6-W7：打开时预选的方式（草稿页“保存并只记录”预选 track）；不给时是“提案审批”。 */
  initialMode?: SimBindingMode
  onClose: () => void
  onSaved?: (resp: SimBindingsResp) => void
}

export default function BindStrategyDialog({ accountId, preferredAccountId, strategyKey, specVersion, editing, initialMode, onClose, onSaved }: BindStrategyDialogProps) {
  const [accounts, setAccounts] = useState<SimAccount[] | null>(null)
  const [account, setAccount] = useState(accountId ?? preferredAccountId ?? 0)
  const [current, setCurrent] = useState<SimBindingBudget | null>(null)
  const equity = current?.equity
  const [strategies, setStrategies] = useState<SimBindableStrategy[] | null>(null)
  const [key, setKey] = useState(editing?.strategyKey ?? strategyKey ?? '')
  const [inputAlloc, setAlloc] = useState<number>()
  const [inputMode, setMode] = useState<SimBindingMode>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState<SimBindingsResp | null>(null)
  const [preview, setPreview] = useState<SimBindingPreview | null>(null)

  const trial = useRef<AbortController | null>(null)
  const [trying, setTrying] = useState(false)
  const resetTrial = () => {
    trial.current?.abort()
    setTrying(false)
    setPreview(null)
    setError('')
  }
  useEffect(() => () => trial.current?.abort(), [])

  useEffect(() => {
    const ctrl = new AbortController()
    api.bindableStrategies(ctrl.signal).then((r) => setStrategies(r.items ?? []), (e: Error) => { if (!ctrl.signal.aborted) setError(e.message) })
    if (accountId == null) {
      api.simAccounts().then(({ accounts }) => {
        if (ctrl.signal.aborted) return
        setAccounts(accounts ?? [])
        setAccount(cur => accounts?.some(a => a.id === cur) ? cur : accounts?.[0]?.id ?? 0)
      }, (e: Error) => { if (!ctrl.signal.aborted) setError(e.message) })
    }
    return () => ctrl.abort()
  }, [accountId])
  useEffect(() => {
    if (!account) return
    const ctrl = new AbortController()
    setCurrent(null)
    api.simBindingBudget(account, ctrl.signal).then((r) => { if (!ctrl.signal.aborted) setCurrent(r) },
      (e: Error) => { if (!ctrl.signal.aborted) setError(e.message) })
    return () => ctrl.abort()
  }, [account])

  const others = useMemo(() => (current?.bindings ?? []).filter((b) => b.strategyKey !== key), [current, key])
  const defaults = bindingDefaults(current?.bindings ?? [], key, initialMode)
  const { modifying, limit: remaining } = defaults
  const alloc = inputAlloc ?? defaults.alloc
  const mode = inputMode ?? defaults.mode
  const free = saved ? bindingDefaults(saved.bindings, key).free : defaults.free
  const selected = strategies?.find((s) => s.key === key) ?? null
  const candidates = useMemo(() => (strategies ?? []).filter((s) => s.key === key || (!s.hidden && !others.some((b) => b.strategyKey === s.key))), [strategies, others, key])
  const autoReason = editing && editing.strategyKey === key ? (editing.autoBlocked ?? autoSimBlockReason(selected, editing.checkStatus)) : autoSimBlockReason(selected, selected?.check?.status)
  const expected = editing?.specVersion ?? (key === strategyKey ? specVersion : undefined)
  const changed = selected && expected && selected.specVersion !== expected
  const blocked = editing && current && !modifying ? '跟踪设置已变化，请刷新后重新确认'
    : changed ? '策略版本已变，请刷新后重新确认' : selected ? bindBlockReason(selected) : ''
  const full = !modifying && (current?.bindings.length ?? 0) >= (current?.max ?? 4)
  const allocValid = Number.isFinite(alloc) && alloc >= 1 && alloc <= remaining
  const draft = { strategyKey: key, allocPct: alloc / 100, mode, specVersion: selected?.specVersion }
  const canSave = !!current && !!selected && !!account && !!key && !blocked && allocValid && !full && !(mode === 'auto_sim' && autoReason) && !busy && !trying

  const save = async () => {
    if (!current) return
    setBusy(true)
    setError('')
    try {
      const list = current.bindings.filter((b) => b.strategyKey !== key).map((b) => ({ strategyKey: b.strategyKey, allocPct: b.allocPct, mode: b.mode }))
      list.push(draft)
      const resp = await api.putSimBindings(account, list, current.bindings)
      setSaved(resp)
      setPreview(null)
      onSaved?.(resp)
    } catch (e) {
      setPreview(null)
      setError(e instanceof Error ? e.message : String(e))
    }
    finally { setBusy(false) }
  }
  const tryNow = async () => {
    resetTrial()
    const ctrl = new AbortController()
    trial.current = ctrl
    setTrying(true)
    try {
      const result = saved ? await api.previewSimBinding(account, key) : await api.previewBindingDraft(account, draft, ctrl.signal)
      if (!ctrl.signal.aborted) setPreview(result)
    } catch (e) {
      if (!ctrl.signal.aborted) setError(e instanceof Error ? e.message : String(e))
    } finally {
      if (!ctrl.signal.aborted) setTrying(false)
    }
  }

  const footer = saved
    ? <div className="flex flex-wrap items-center justify-end gap-2">
        <button type="button" className="btn" data-action="preview" disabled={trying} onClick={() => void tryNow()}>{trying ? '试算中…' : '立即试算'}</button>
        <button type="button" className="btn btn-primary" onClick={onClose}>完成</button>
      </div>
    : <div className="flex flex-wrap items-center justify-end gap-2">
        <button type="button" className="btn btn-ghost" onClick={onClose}>取消</button>
        <button type="button" className="btn" data-action="try-binding" disabled={!canSave} onClick={() => void tryNow()}>{trying ? '试算中…' : '先试算'}</button>
        <button type="button" className="btn btn-primary" data-action="bind" disabled={!canSave} onClick={() => void save()}>{!current || modifying ? '保存跟踪设置' : '开始跟踪'}</button>
      </div>

  return (
    <Modal title={!current ? '跟踪设置' : modifying ? '修改跟踪' : '上模拟盘跟踪'}
      icon={<Link2 className="h-4 w-4" />} size="lg" onClose={onClose} footer={footer}>
      {/* v6-W7：单列 minmax(0,1fr)，下拉框满宽：策略名很长时不再把整块撑宽（试算后预览出来会横向溢出）。 */}
      <div className="grid grid-cols-[minmax(0,1fr)] gap-2 text-sm" data-ux-block="bind-strategy">
        {accountId == null && (
          <label className="grid gap-1">模拟账户
            {accounts == null ? <span className="muted text-xs">加载中…</span> : accounts.length === 0
              ? <a href="#/portfolio">先创建模拟账户</a>
              : <select className="w-full min-w-0" value={account} disabled={busy || !!saved} onChange={(e) => { resetTrial(); setCurrent(null); setAlloc(undefined); setMode(undefined); setAccount(+e.target.value) }}>
                  {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
                </select>}
          </label>
        )}
        <label className="grid gap-1">策略
          {strategies == null ? <LoadingState rows={1} label="正在读取策略…" /> : (
            <select className="w-full min-w-0" value={key} disabled={!current || busy || !!editing || modifying || !!saved} onChange={(e) => { resetTrial(); setKey(e.target.value); setAlloc(undefined); setMode(undefined) }}>
              <option value="" disabled>选择一条策略</option>
              {candidates.map((s) => <option key={s.key} value={s.key}>{s.name} · {s.kindLabel} · {SOURCE_TEXT[s.source] ?? s.source}</option>)}
            </select>
          )}
        </label>
        {blocked && <p className="m-0 text-xs text-[var(--bad)]" role="alert">{blocked}</p>}
        {selected && <details className="muted text-xs"><summary className="cursor-pointer">已保存版本 · 策略与调仓范围</summary>{selected.summary}。{bindTargetNote(selected)} 只调整归本策略的持仓。</details>}
        {full && <p className="m-0 text-xs text-[var(--bad)]" role="alert">这个账户已经跟踪了 {current?.max ?? 4} 条策略，先停止一条再加。</p>}
        <label className="grid gap-1">资金上限（%）
          <span className="flex flex-wrap items-center gap-2">
            <input type="number" className="w-24" min={1} max={remaining} step={5} value={current && Number.isFinite(alloc) ? alloc : ''} disabled={!current || busy || !!saved} aria-invalid={!allocValid}
              onChange={(e) => { resetTrial(); setAlloc(e.target.valueAsNumber) }} />
            <span className="muted text-xs">
              {equity != null && Number.isFinite(alloc) && `约 ${money(equity * alloc / 100, 0)} 元`}
            </span>
          </span>
          {current && <span className="muted text-xs">账户剩余 {free}%{modifying && ` · 本策略可调上限 ${remaining}%`}</span>}
          {!allocValid && <span className="text-xs text-[var(--bad)]">资金上限须在 1%–{remaining}% 之间；各策略合计不超过 100%</span>}
        </label>
        <fieldset className="m-0 grid min-w-0 gap-1 border-0 p-0">
          <legend className="sr-only">方式</legend>
          <div className="flex flex-wrap justify-between gap-1">
            {BIND_MODES.map((m) => {
              const reason = m.mode === 'auto_sim' ? autoReason : ''
              return <label key={m.mode} title={reason || m.hint} className="flex items-center gap-1 text-xs">
                <input type="radio" name="bind-mode" data-mode={m.mode} checked={!!current && mode === m.mode} disabled={!current || !!reason || busy || !!saved}
                  onChange={() => { resetTrial(); setMode(m.mode) }} />
                {m.label}
              </label>
            })}
          </div>
          <div className="muted text-xs">{BIND_MODES.find(m => m.mode === mode)?.hint}</div>
          {autoReason && <details className="muted text-xs"><summary className="cursor-pointer">为何不能自动模拟？</summary>{autoReason}</details>}
        </fieldset>
        {error && <ErrorState error={error} />}
        {saved && (
          <div className="rounded-lg border border-[var(--ok)] px-3 py-2 text-xs" role="status">
            {modifying ? '已保存跟踪设置' : '已开始跟踪'}。下次评估：{nextEvalText(saved.nextEvalAt) || '下一个交易日收盘同步后（约 15:30）'}。想现在看看会怎么调，点“立即试算”（只预览，不生成提案）。
          </div>
        )}
        {preview && !changed && <BindingTrial p={preview} />}
      </div>
    </Modal>
  )
}
