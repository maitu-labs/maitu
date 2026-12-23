import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, ChevronUp, ShieldAlert, ShieldCheck } from 'lucide-react'
import { api, ApiError, type SimRiskRules, type SimRiskUsage } from '../../api'
import { useConfirm, useToast } from '../../ui/Feedback'
import { HelpTip } from '../../ui/HelpTip'
import { EMPTY_RISK_RULES, formatCodeList, parseCodeList, quotaBars, riskSummary, type QuotaBar } from './simRisk'

type Draft = { maxDailyBuy: string; maxPositionPct: string; maxDailyOrders: string; whitelist: string; blacklist: string; rejectST: boolean }

const toDraft = (r: SimRiskRules): Draft => ({
  maxDailyBuy: r.maxDailyBuy ? String(r.maxDailyBuy) : '',
  maxPositionPct: r.maxPositionPct ? String(r.maxPositionPct) : '',
  maxDailyOrders: r.maxDailyOrders ? String(r.maxDailyOrders) : '',
  whitelist: formatCodeList(r.whitelist),
  blacklist: formatCodeList(r.blacklist),
  rejectST: r.rejectST,
})

// 模拟盘全局核心风控：所有账户的手工下单、组合调仓与策略跟单都经后端 sim.Checkers 强制校验。
// v6 W5：持仓页里默认收成一行，展开才是完整面板（行为与请求不变）。
// V15：上方三条额度进度条显示当前账户今天的占用（usage 由账户视图带回，与 sim.Checkers 同口径），规则修改后由 onChanged 刷新。
export default function SimRiskPanel({ usage, names, onChanged }: { usage?: SimRiskUsage | null; names?: Record<string, string>; onChanged?: () => void } = {}) {
  const [rules, setRules] = useState<SimRiskRules | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [busy, setBusy] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const [error, setError] = useState('')
  const confirm = useConfirm()
  const toast = useToast()

  const load = useCallback(() => api.simRisk().then((r) => { setRules(r); setError('') }, (e: Error) => setError(e.message)), [])
  useEffect(() => { load() }, [load])

  const toggleHalt = async () => {
    if (!rules) return
    const halting = !rules.halted
    const ok = await confirm({
      title: halting ? '开启全局熔断' : '解除全局熔断',
      message: halting
        ? '开启后所有模拟账户立即暂停买入与自动跟单（含策略提案确认），人工卖出降仓仍然允许。确定开启？'
        : '解除后恢复正常下单与自动跟单。确定解除？',
      confirmText: halting ? '开启熔断' : '解除熔断',
      danger: halting,
    })
    if (!ok) return
    setBusy(true)
    try {
      setRules(await api.simHalt(halting, halting ? '手动一键熔断' : ''))
      onChanged?.()
      toast.success(halting ? '已开启全局熔断' : '已解除全局熔断')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const save = async () => {
    if (!rules || !draft) return
    const white = parseCodeList(draft.whitelist)
    const black = parseCodeList(draft.blacklist)
    const bad = [...white.invalid, ...black.invalid]
    if (bad.length) { setError(`名单中不是 6 位代码：${bad.join('、')}`); return }
    const num = (s: string) => (s.trim() === '' ? 0 : Number(s))
    const next: SimRiskRules = { ...rules, maxDailyBuy: num(draft.maxDailyBuy), maxPositionPct: num(draft.maxPositionPct),
      maxDailyOrders: Math.trunc(num(draft.maxDailyOrders)), whitelist: white.codes, blacklist: black.codes, rejectST: draft.rejectST }
    if (![next.maxDailyBuy, next.maxPositionPct, next.maxDailyOrders].every((x) => Number.isFinite(x) && x >= 0) || next.maxPositionPct > 100) {
      setError('限额须为非负数，持仓占比须在 0–100 之间')
      return
    }
    setBusy(true)
    try {
      setRules(await api.saveSimRisk(next))
      onChanged?.()
      setDraft(null)
      toast.success('风控规则已保存，对所有模拟账户立即生效')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const bars = quotaBars(usage, names)
  // 三项额度已经画成进度条，标签里只列其余规则（黑白名单、ST、熔断）。
  const summary = riskSummary(usage ? { ...(rules ?? EMPTY_RISK_RULES), maxDailyBuy: 0, maxPositionPct: 0, maxDailyOrders: 0 } : rules ?? EMPTY_RISK_RULES)
  const headline = quotaHeadline(bars, rules?.halted ?? false)
  const open = expanded || !!draft
  // v6 W5（方案 6.5）：默认只占一行——状态 + 三项额度（迷你进度条）+“编辑规则”“一键熔断”；点“展开”才是完整额度面板。
  return (
    <section className={`panel overflow-hidden ${rules?.halted ? 'border-[var(--bad)]' : ''}`} aria-label="模拟盘风控额度" data-ux-block="risk-line">
      <div className={`ph-risk-row ${open ? 'border-b border-[var(--line)]' : ''}`}>
        {rules?.halted ? <ShieldAlert className="h-4 w-4 shrink-0 text-[var(--bad)]" /> : <ShieldCheck className="h-4 w-4 shrink-0 text-[var(--ok)]" />}
        <strong className={`nowrap ${headline.tone === 'bad' ? 'text-[var(--bad)]' : headline.tone === 'warn' ? 'text-[var(--warn)]' : ''}`} data-ux-block="panel-conclusion">{rowHeadline(headline, rules?.halted ?? false)}</strong>
        <HelpTip helpKey="risk-quota" label="风控额度" />
        {bars.length > 0 && <span className="ph-risk-meters">{[bars[1], bars[0], bars[2]].map((bar) => <MiniQuota key={bar.key} bar={bar} />)}</span>}
        <span className="ml-auto" />
        <button type="button" className="btn btn-ghost px-2" aria-expanded={open} onClick={() => { if (open) { setExpanded(false); setDraft(null) } else setExpanded(true) }}>
          {open ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
          {open ? '收起' : '展开'}
        </button>
        {rules && !draft && <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => { setExpanded(true); setDraft(toDraft(rules)) }}>编辑规则</button>}
        {rules && <button type="button" title="模拟盘全局熔断开关" disabled={busy} onClick={toggleHalt}
          className={rules.halted ? 'btn border-[var(--bad)] bg-[var(--bad)] text-white hover:opacity-90' : 'btn text-[var(--warn)]'}>
          <ShieldAlert className="h-3.5 w-3.5" />
          {rules.halted ? '全局熔断中 · 点击解除' : '一键熔断'}
        </button>}
      </div>
      {error && !open && <div className="error mx-3 mb-2" role="alert" onClick={() => setError('')}>{error}</div>}
      {open && <div className="space-y-2 p-3">
      {usage && <p className="muted m-0 mono small">额度日期 {usage.date.slice(5)} · {headline.text}</p>}
      {error && <div className="error" role="alert" onClick={() => setError('')}>{error}</div>}
      {rules?.halted && <div className="notice" role="status">
        已于 {rules.haltedAt || '—'} 开启全局熔断：拒绝一切买入委托与自动跟单，人工卖出（含人工确认的组合调仓卖出）仍可执行，便于止损降仓。被拦截的委托写入审计日志。
      </div>}
      {bars.length > 0 && <div className="mt-1 grid gap-3 md:grid-cols-3">{bars.map((bar) => <QuotaMeter key={bar.key} bar={bar} />)}</div>}
      {!draft && <div className="flex flex-wrap gap-1.5 small">
        {summary.length ? summary.map((s) => <span key={s} className="tag tag-muted">{s}</span>) : !usage && <span className="muted">未设置额外限额</span>}
      </div>}
      {draft && <div className="space-y-2">
        <div className="form-grid">
          <label className="field"><span>单日买入金额上限（元，0 不限）</span><input className="input mono" inputMode="decimal" value={draft.maxDailyBuy} onChange={(e) => setDraft({ ...draft, maxDailyBuy: e.target.value })} /></label>
          <label className="field"><span>单标的持仓占比上限（%，0 不限）</span><input className="input mono" inputMode="decimal" value={draft.maxPositionPct} onChange={(e) => setDraft({ ...draft, maxPositionPct: e.target.value })} /></label>
          <label className="field"><span>单日委托笔数上限（0 不限）</span><input className="input mono" inputMode="numeric" value={draft.maxDailyOrders} onChange={(e) => setDraft({ ...draft, maxDailyOrders: e.target.value })} /></label>
          <label className="field"><span>白名单（非空时只能买入名单内证券）</span><textarea className="input mono" rows={2} value={draft.whitelist} onChange={(e) => setDraft({ ...draft, whitelist: e.target.value })} placeholder="如 510300, 600519" /></label>
          <label className="field"><span>黑名单（禁止买入，卖出不受限）</span><textarea className="input mono" rows={2} value={draft.blacklist} onChange={(e) => setDraft({ ...draft, blacklist: e.target.value })} /></label>
          <label className="field-check"><input type="checkbox" checked={draft.rejectST} onChange={(e) => setDraft({ ...draft, rejectST: e.target.checked })} /><span>禁止买入 ST / *ST / 退市整理股</span></label>
        </div>
        <div className="flex gap-2">
          <button type="button" className="btn btn-primary" disabled={busy} onClick={save}>保存规则</button>
          <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => setDraft(null)}>取消</button>
        </div>
      </div>}
      </div>}
    </section>
  )
}

/** 收起时那一行的状态词：熔断 / 哪项到上限 / 哪项接近上限 / 风控正常。 */
function rowHeadline(h: { text: string; tone: 'bad' | 'warn' | 'ok' }, halted: boolean): string {
  if (halted) return '已全局熔断'
  return h.tone === 'ok' ? '风控正常' : h.text
}

/** 一行里的迷你额度：标签 已用 / 上限 + 一根短进度条（没设上限时不画比例）。 */
function MiniQuota({ bar }: { bar: QuotaBar }) {
  const percent = bar.ratio == null ? 0 : Math.min(100, Math.round(bar.ratio * 1000) / 10)
  const label = bar.key === 'position' ? '单只最高' : bar.label
  return (
    <span className="ph-mini-quota" data-ux-block="risk-quota" data-quota={bar.key} title={`${bar.hint}。${bar.remainText}`}>
      <span className="text-[var(--ink-2)]">{label}</span>
      <strong className={`mono tabular-nums ${bar.tone === 'bad' ? 'text-[var(--bad)]' : bar.tone === 'warn' ? 'text-[var(--warn)]' : 'text-[var(--ink)]'}`}>{bar.usedText}</strong>
      {bar.limitText !== '不限' && <span className="muted mono">/ {bar.limitText}</span>}
      <span className="ph-mini-bar" role="progressbar" aria-label={`${bar.label}：已用 ${bar.usedText}，上限 ${bar.limitText}`}
        aria-valuemin={0} aria-valuemax={100} aria-valuenow={bar.ratio == null ? undefined : percent} aria-valuetext={bar.ratio == null ? `已用 ${bar.usedText}，未设上限` : `${percent}%`}>
        <span style={{ width: bar.ratio == null ? '0%' : `${percent}%`, background: TONE_COLOR[bar.tone] }} />
      </span>
    </span>
  )
}

const TONE_COLOR: Record<QuotaBar['tone'], string> = { ok: 'var(--ok)', warn: 'var(--warn)', bad: 'var(--bad)', none: 'var(--line-strong)' }

/** 一条额度进度条：标签 · 已用 / 上限，下面一句“还剩多少”。没设上限时不画比例，只写已用量。 */
function QuotaMeter({ bar }: { bar: QuotaBar }) {
  const percent = bar.ratio == null ? 0 : Math.min(100, Math.round(bar.ratio * 1000) / 10)
  return (
    <div data-ux-block="risk-quota" data-quota={bar.key} title={bar.hint}>
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="text-[var(--ink-2)]">{bar.label}</span>
        <span className="mono tabular-nums"><strong className="text-[var(--ink)]">{bar.usedText}</strong><span className="muted"> / {bar.limitText}</span></span>
      </div>
      <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-[var(--line)]" role="progressbar" aria-label={`${bar.label}：已用 ${bar.usedText}，上限 ${bar.limitText}`}
        aria-valuemin={0} aria-valuemax={100} aria-valuenow={bar.ratio == null ? undefined : percent} aria-valuetext={bar.ratio == null ? `已用 ${bar.usedText}，未设上限` : `${percent}%`}>
        <div className="h-full rounded-full transition-[width] motion-reduce:transition-none" style={{ width: bar.ratio == null ? '0%' : `${percent}%`, background: TONE_COLOR[bar.tone] }} />
      </div>
      <div className={`mt-0.5 text-[11px] ${bar.tone === 'bad' ? 'text-[var(--bad)]' : bar.tone === 'warn' ? 'text-[var(--warn)]' : 'text-[var(--ink-3)]'}`}>{bar.remainText}</div>
    </div>
  )
}

/** 面板第一行结论：熔断 / 哪项用完 / 哪项接近上限 / 额度充足 / 没设上限。 */
function quotaHeadline(bars: QuotaBar[], halted: boolean): { text: string; tone: 'bad' | 'warn' | 'ok' } {
  if (halted) return { text: '已全局熔断：今天不能买入，只能人工卖出降仓', tone: 'bad' }
  const full = bars.filter((b) => b.tone === 'bad')
  if (full.length) return { text: `${full.map((b) => b.label).join('、')}已到上限，再下单会被拦下`, tone: 'bad' }
  const near = bars.filter((b) => b.tone === 'warn')
  if (near.length) return { text: `${near.map((b) => b.label).join('、')}已用到 80% 以上`, tone: 'warn' }
  if (bars.every((b) => b.tone === 'none')) return { text: '没有设置额度上限，只做基础检查', tone: 'ok' }
  return { text: '今天的风控额度充足', tone: 'ok' }
}
