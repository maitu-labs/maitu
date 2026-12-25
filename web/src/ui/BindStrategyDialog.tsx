import { useEffect, useMemo, useState } from 'react'
import { Link2 } from 'lucide-react'
import { api, type SimAccount, type SimBindableStrategy, type SimBindingInfo, type SimBindingMode, type SimBindingPreview, type SimBindingsResp, type SimCheckStatus } from '../api'
import { STRATEGY_UPDATING } from '../pages/strategy/library/libraryModel'
import { money } from '../fmt'
import { Modal } from './Modal'
import { RebalancePreview } from './RebalancePreview'
import { ErrorState, LoadingState } from './StateViews'

/**
 * 绑定对话框“上模拟盘跟踪”（方案 v6 §6.5）：账户、资金上限（默认 30%，显示折合金额和剩余可分配比例）、
 * 方式（只记录 / 提案审批 / 自动模拟；AI 来源或体检未通过时“自动模拟”不可选并写明原因）、指数标的映射到的 ETF。
 * 确定后显示“下次评估”和“立即试算”。是否允许自动模拟以服务端为准（PUT bindings 会再校验一次），这里只负责把原因写在选项旁边。
 */
export const BIND_MODES: { mode: SimBindingMode; label: string; hint: string }[] = [
  { mode: 'track', label: '只记录', hint: '不出提案、不下单，只在每个交易日收盘后记下目标仓位的变化，攒上线记录' },
  { mode: 'proposal', label: '提案审批', hint: '每个交易日收盘后出一份调仓提案，你批准后才提交模拟委托' },
  { mode: 'auto_sim', label: '自动模拟', hint: '收盘后按提案直接提交模拟委托（仍经过核心风控）' },
]
export const DEFAULT_BIND_ALLOC = 30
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
  if (!s?.target) return ''
  if (s.kind === 'thermo') return '大盘择时策略在模拟盘上用沪深300ETF 510300 承接目标仓位'
  if (s.target.kind === 'index' && s.target.code && INDEX_ETF[s.target.code]) return `指数标的 ${s.target.name} ${s.target.code} 映射到场内 ETF ${INDEX_ETF[s.target.code]}`
  if (s.kind === 'multifactor') return '多因子方案只在调仓日（每月 / 每周最后一个交易日）出提案，范围是归它名下的持仓加本期目标'
  return ''
}

const SOURCE_TEXT: Record<string, string> = { builtin: '内置', user: '我的', ai: 'AI' }

export function nextEvalText(iso: string): string {
  if (!iso) return ''
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(iso)
  return m ? `${m[2]}-${m[3]} ${m[4]}:${m[5]}（收盘同步后）` : iso
}

export type BindStrategyDialogProps = {
  /** 固定账户（持仓页“策略跟踪”分段）；不给时在对话框里选账户（策略库、编辑页入口，W7 接入）。 */
  accountId?: number
  /** 预选的策略（策略库入口）；编辑已有绑定时给 editing。 */
  strategyKey?: string
  editing?: SimBindingInfo
  /** v6-W7：打开时预选的方式（草稿页“保存并只记录”预选 track）；不给时是“提案审批”。 */
  initialMode?: SimBindingMode
  onClose: () => void
  onSaved?: (resp: SimBindingsResp) => void
}

export default function BindStrategyDialog({ accountId, strategyKey, editing, initialMode, onClose, onSaved }: BindStrategyDialogProps) {
  const [accounts, setAccounts] = useState<SimAccount[] | null>(null)
  const [account, setAccount] = useState(accountId ?? 0)
  const [equity, setEquity] = useState<number | null>(null)
  const [current, setCurrent] = useState<SimBindingsResp | null>(null)
  const [strategies, setStrategies] = useState<SimBindableStrategy[] | null>(null)
  const [key, setKey] = useState(editing?.strategyKey ?? strategyKey ?? '')
  const [alloc, setAlloc] = useState(editing ? Math.round(editing.allocPct * 100) : DEFAULT_BIND_ALLOC)
  const [mode, setMode] = useState<SimBindingMode>(editing?.mode ?? initialMode ?? 'proposal')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState<SimBindingsResp | null>(null)
  const [preview, setPreview] = useState<SimBindingPreview | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    api.bindableStrategies(ctrl.signal).then((r) => setStrategies(r.items ?? []), (e: Error) => { if (!ctrl.signal.aborted) setError(e.message) })
    if (accountId == null) {
      api.simAccounts().then((r) => { setAccounts(r.accounts ?? []); setAccount((cur) => cur || r.accounts?.[0]?.id || 0) }, (e: Error) => setError(e.message))
    }
    return () => ctrl.abort()
  }, [accountId])
  useEffect(() => {
    if (!account) return
    const ctrl = new AbortController()
    setCurrent(null)
    setEquity(null)
    api.simBindings(account, ctrl.signal).then(setCurrent, (e: Error) => { if (!ctrl.signal.aborted) setError(e.message) })
    api.simAccount(account, ctrl.signal).then((v) => setEquity(v.state.equity), () => setEquity(null))
    return () => ctrl.abort()
  }, [account])

  const others = useMemo(() => (current?.bindings ?? []).filter((b) => b.strategyKey !== key), [current, key])
  const otherAlloc = others.reduce((sum, b) => sum + b.allocPct, 0)
  const remaining = Math.max(0, Math.round((1 - otherAlloc) * 100))
  const selected = strategies?.find((s) => s.key === key) ?? null
  const candidates = useMemo(() => (strategies ?? []).filter((s) => s.key === key || (!s.hidden && !others.some((b) => b.strategyKey === s.key))), [strategies, others, key])
  const autoReason = editing && editing.strategyKey === key ? (editing.autoBlocked ?? autoSimBlockReason(selected, editing.checkStatus)) : autoSimBlockReason(selected, selected?.check?.status)
  const blocked = selected ? bindBlockReason(selected) : ''
  const full = !editing && (current?.bindings.length ?? 0) >= (current?.max ?? 4) && !current?.bindings.some((b) => b.strategyKey === key)
  const allocValid = Number.isFinite(alloc) && alloc >= 1 && alloc <= remaining
  const canSave = !!account && !!key && !blocked && allocValid && !full && !(mode === 'auto_sim' && autoReason) && !busy

  const save = async () => {
    if (!current) return
    setBusy(true)
    setError('')
    try {
      const list = current.bindings.filter((b) => b.strategyKey !== key).map((b) => ({ strategyKey: b.strategyKey, allocPct: b.allocPct, mode: b.mode }))
      list.push({ strategyKey: key, allocPct: alloc / 100, mode })
      const resp = await api.putSimBindings(account, list)
      setSaved(resp)
      setCurrent(resp)
      onSaved?.(resp)
    } catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const tryNow = async () => {
    setBusy(true)
    setError('')
    setPreview(null)
    try { setPreview(await api.previewSimBinding(account, key)) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }

  const footer = saved
    ? <div className="flex flex-wrap items-center justify-end gap-2">
        <button type="button" className="btn" data-action="preview" disabled={busy} onClick={() => void tryNow()}>{busy ? '试算中…' : '立即试算'}</button>
        <button type="button" className="btn btn-primary" onClick={onClose}>完成</button>
      </div>
    : <div className="flex flex-wrap items-center justify-end gap-2">
        <button type="button" className="btn btn-ghost" onClick={onClose}>取消</button>
        <button type="button" className="btn btn-primary" data-action="bind" disabled={!canSave} onClick={() => void save()}>{editing ? '保存跟踪设置' : '开始跟踪'}</button>
      </div>

  return (
    <Modal title={editing ? `修改跟踪：${editing.strategyName}` : '上模拟盘跟踪'} description="策略只动自己范围内、归它名下的持仓；所有委托都经过核心风控"
      icon={<Link2 className="h-4 w-4" />} size="lg" onClose={onClose} footer={footer}>
      {/* v6-W7：单列 minmax(0,1fr)，下拉框满宽：策略名很长时不再把整块撑宽（试算后预览出来会横向溢出）。 */}
      <div className="grid grid-cols-[minmax(0,1fr)] gap-3 text-sm" data-ux-block="bind-strategy">
        {accountId == null && (
          <label className="grid gap-1">模拟账户
            {accounts == null ? <span className="muted text-xs">加载中…</span> : accounts.length === 0
              ? <a href="#/portfolio">先创建模拟账户</a>
              : <select className="w-full min-w-0" value={account} disabled={!!saved} onChange={(e) => { setAccount(+e.target.value); setSaved(null); setPreview(null) }}>
                  {accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
                </select>}
          </label>
        )}
        <label className="grid gap-1">策略
          {strategies == null ? <LoadingState rows={1} label="正在读取策略…" /> : (
            <select className="w-full min-w-0" value={key} disabled={!!editing || !!saved} onChange={(e) => { setKey(e.target.value); setMode('proposal') }}>
              <option value="" disabled>选择一条策略</option>
              {candidates.map((s) => <option key={s.key} value={s.key}>{s.name} · {s.kindLabel} · {SOURCE_TEXT[s.source] ?? s.source}</option>)}
            </select>
          )}
        </label>
        {selected?.summary && <p className="muted m-0 text-xs">{selected.summary}</p>}
        {blocked && <p className="m-0 text-xs text-[var(--bad)]" role="alert">{blocked}</p>}
        {bindTargetNote(selected) && <p className="muted m-0 text-xs">{bindTargetNote(selected)}</p>}
        {full && <p className="m-0 text-xs text-[var(--bad)]" role="alert">这个账户已经跟踪了 {current?.max ?? 4} 条策略，先停止一条再加。</p>}
        <label className="grid gap-1">资金上限（%）
          <span className="flex flex-wrap items-center gap-2">
            <input type="number" className="w-24" min={1} max={remaining} step={5} value={alloc} disabled={!!saved} aria-invalid={!allocValid}
              onChange={(e) => setAlloc(e.target.valueAsNumber)} />
            <span className="muted text-xs">
              {equity != null && Number.isFinite(alloc) ? `约 ${money(equity * alloc / 100, 0)} 元 · ` : ''}还可分配 {remaining}%（其他策略已占 {Math.round(otherAlloc * 100)}%）
            </span>
          </span>
          {!allocValid && <span className="text-xs text-[var(--bad)]">资金上限须在 1%–{remaining}% 之间；各策略合计不超过 100%</span>}
        </label>
        <fieldset className="grid gap-1.5 border-0 p-0">
          <legend className="mb-1">方式</legend>
          {BIND_MODES.map((m) => {
            const reason = m.mode === 'auto_sim' ? autoReason : ''
            return (
              <label key={m.mode} className={`flex items-start gap-2 ${reason ? 'opacity-70' : ''}`}>
                <input type="radio" name="bind-mode" data-mode={m.mode} checked={mode === m.mode} disabled={!!reason || !!saved} aria-disabled={reason ? 'true' : undefined}
                  onChange={() => setMode(m.mode)} />
                <span className="grid">
                  <span>{m.label}</span>
                  <span className="muted text-xs">{reason ? `不可选：${reason}` : m.hint}</span>
                </span>
              </label>
            )
          })}
        </fieldset>
        {error && <ErrorState error={error} />}
        {saved && (
          <div className="rounded-lg border border-[var(--ok)] px-3 py-2 text-xs" role="status">
            已开始跟踪。下次评估：{nextEvalText(saved.nextEvalAt) || '下一个交易日收盘同步后（约 15:30）'}。想现在看看会怎么调，点“立即试算”（只预览，不生成提案）。
          </div>
        )}
        {preview && <RebalancePreview orders={preview.plan.orders} info={preview} names={preview.names} prices={preview.plan.prices}
          checks={preview.checks} note={preview.plan.note} date={preview.date} />}
      </div>
    </Modal>
  )
}
