import { useCallback, useEffect, useRef, useState } from 'react'
import { Link2 } from 'lucide-react'
import { api, ApiError, type SimBindingInfo, type SimBindingMode, type SimBindingPreview, type SimBindingsResp, type SimProposalV6, type SimView } from '../../api'
import { pageHref } from '../../navigationModel'
import { STRATEGY_UPDATING } from '../../strategyStatus'
import { liveSamples, strategyComparison } from '../../strategyLive'
import { money, pct } from '../../fmt'
import { useConfirm, useToast } from '../../ui/Feedback'
import { AIScreenButton } from '../../ui/AIWorkflowButtons'
import BindStrategyDialog, { BIND_MODES, nextEvalText } from '../../ui/BindStrategyDialog'
import { RebalancePreview } from '../../ui/RebalancePreview'
import { ErrorState, LoadingState } from '../../ui/StateViews'
import { proposalWeights } from '../../proposalWeights'

// v6-W1b：持仓页“策略跟踪”分段（方案 6.5）。每条绑定一行：策略名、类型、资金上限、方式、当前目标仓位、名下市值、
// 下次评估时间、上线以来表现、体检标记；行内操作：立即试算、修改、暂停（改为只记录）、停止跟踪。下面是提案历史。
// 旧的“模拟盘策略跟随”（单策略、整账户）与“多因子方案调仓”面板由这里取代。

const MODE_TEXT: Record<string, string> = Object.fromEntries(BIND_MODES.map((m) => [m.mode, m.label]))
const STATUS_TEXT: Record<SimProposalV6['status'], string> = { pending: '待确认', submitted: '已提交模拟委托', rejected: '风控拦截', superseded: '已失效', dismissed: '已忽略', no_orders: '无需调仓' }
const SOURCE_TEXT: Record<string, string> = { builtin: '内置', user: '我的', ai: 'AI' }

/** 上线以来的一句话（不和回测数字同格）。 */
export function bindingLiveText(b: Pick<SimBindingInfo, 'live'> & { kind?: string }): string {
  const l = b.live
  if (l.note) return `上线：${l.note}`
  if (l.verdict === 'none') return '上线：未跟踪'
  const { progress, split } = liveSamples(l)
  const result = strategyComparison(l, b.kind)
  if (result) {
    const count = split ? progress : `到期 ${l.matured} 次`
    return `上线以来${result}（${l.horizon} 日口径，${count}${l.estimated ? `，其中 ${l.estimated} 次按等权估算` : ''}）`
  }
  if (l.verdict === 'unknown') return `上线以来到期 ${l.matured} 次，算不出可比的超额`
  return `上线：已记录 ${l.recorded} · ${progress}${!l.matured && l.firstDue ? ` · 首批约 ${l.firstDue.slice(5)} 到期` : ''}`
}

/** 体检标记：只对需要体检的策略（条件择时、轮动）显示。 */
export function bindingCheckTag(b: Pick<SimBindingInfo, 'checkStatus'>): { text: string; tone: string } | null {
  switch (b.checkStatus) {
    case 'updating': return { text: STRATEGY_UPDATING, tone: 'tag-muted' }
    case 'fail': return { text: '未通过体检', tone: 'tag-bad' }
    case 'caution': return { text: '体检谨慎', tone: 'tag-warn' }
    case 'none': return { text: '未体检', tone: 'tag-muted' }
  }
  return null
}

function targetText(b: SimBindingInfo): string {
  if (!b.target) return '还没有收盘评估过'
  return `目标仓位 ${pct(b.target.weight, 0)}（${b.target.date.slice(5)} 收盘）`
}

type Previews = Record<string, { seq: number; value: SimBindingPreview | string }>

export function bindingPreviewKey(b: SimBindingInfo) {
  return JSON.stringify([b.accountId, b.id, b.strategyKey, b.specVersion, b.allocPct, b.mode, b.updatedAt, b.gone])
}

export function finishPreview(old: Previews, key: string, seq: number, value: SimBindingPreview | string): Previews {
  return old[key]?.seq === seq ? { ...old, [key]: { seq, value } } : old
}

/** 只比较这次试算与提案。委托按证券和方向分别计数，不能把不同证券的买卖相抵。 */
export function proposalDifference(p: SimProposalV6, preview: SimBindingPreview | string | undefined) {
  if (p.status !== 'pending' || p.mode !== 'proposal' || !preview || typeof preview === 'string' ||
      preview.date !== p.signalDate || (preview.strategyKey ?? preview.plan.strategyKey) !== p.strategyKey) return ''
  const changes: string[] = []
  const budget = preview.budget ?? preview.plan.budget
  if (budget != null && p.plan.budget != null) {
    const cents = Math.round(budget * 100) - Math.round(p.plan.budget * 100)
    if (cents) changes.push(`预算${cents > 0 ? '增加' : '减少'} ${money(Math.abs(cents) / 100)} 元`)
  }
  const quantities = new Map<string, { code: string; side: 'buy' | 'sell'; qty: number }>()
  for (const [orders, sign] of [[p.plan.orders, -1], [preview.plan.orders, 1]] as const) {
    for (const o of orders) {
      const key = `${o.code}:${o.side}`
      quantities.set(key, { ...o, qty: (quantities.get(key)?.qty ?? 0) + sign * o.qty })
    }
  }
  for (const { code, side, qty } of quantities.values()) {
    if (!qty) continue
    const name = preview.names?.[code]
    changes.push(`${name ? name + ' ' : ''}${code} ${qty > 0 ? '多' : '少'}${side === 'buy' ? '买' : '卖'} ${money(Math.abs(qty), 0)} 股`)
  }
  return changes.length ? `与原提案相比，刚才的试算${changes.join('，')}。确认的是原提案，提交时会重新核对。` : ''
}

export function SimReadError({ error, onRetry, className }: { error: Error | string; onRetry?: () => void; className?: string }) {
  if (!(error instanceof ApiError && error.reason === 'missing-core')) {
    return <ErrorState error={error} onRetry={onRetry} className={className} />
  }
  return (
    <div className={`notice flex flex-wrap items-center gap-2 ${className ?? ''}`} role="status">
      <span>{error.message}</span>
      <a className="btn btn-primary" href={pageHref('overview')}>去今日页查看初始化</a>
    </div>
  )
}

export function SimFollowPanel({ view, reload }: { view: SimView; reload: () => void }) {
  const accountId = view.account.id
  const [data, setData] = useState<SimBindingsResp | null>(null)
  const [proposals, setProposals] = useState<SimProposalV6[]>([])
  const [previews, setPreviews] = useState<Previews>({})
  const previewSeq = useRef(0), loadSeq = useRef(0)
  const [dialog, setDialog] = useState<{ editing?: SimBindingInfo } | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<Error | string>('')
  const confirm = useConfirm(), toast = useToast()

  const updateBindings = useCallback((next: SimBindingsResp) => {
    setData(next)
    const current = new Set(next.bindings.map(bindingPreviewKey))
    setPreviews(old => Object.fromEntries(Object.entries(old).filter(([k]) => current.has(k))))
  }, [])
  const load = useCallback(async (signal?: AbortSignal) => {
    const seq = ++loadSeq.current
    const [b, p] = await Promise.all([api.simBindings(accountId, signal), api.simProposalsV6(accountId, signal)])
    if (signal?.aborted || seq !== loadSeq.current) return
    updateBindings(b)
    setProposals(p)
  }, [accountId, updateBindings])
  useEffect(() => {
    const ctrl = new AbortController()
    load(ctrl.signal).catch((e: Error) => { if (!ctrl.signal.aborted) setError(e) })
    return () => ctrl.abort()
  }, [load, view.orders])

  const run = async (action: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try { await action(); await load(); reload() }
    catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      // 批不了的提案服务端已标成“已失效”并写明原因：重新读一次，让它从待确认里消失，原因留在提案历史里。
      await load().catch(() => {})
    }
    finally { setBusy(false) }
  }
  const put = (next: { strategyKey: string; allocPct: number; mode: SimBindingMode }[]) => api.putSimBindings(accountId, next, data?.bindings ?? [])
  const current = () => (data?.bindings ?? []).map((b) => ({ strategyKey: b.strategyKey, allocPct: b.allocPct, mode: b.mode }))
  const pause = (b: SimBindingInfo) => void run(async () => {
    await put(current().map((x) => x.strategyKey === b.strategyKey ? { ...x, mode: 'track' as const } : x))
    toast.info(`「${b.strategyName}」改为只记录：不再出提案，继续记上线记录`)
  })
  const unbind = async (b: SimBindingInfo) => {
    const owned = b.ownedValue > 0
      ? `这条策略名下还有 ${b.ownedCodes} 只持仓（约 ${money(b.ownedValue, 0)} 元）。停止跟踪后它们不会被自动卖出，会一直留在账户里，需要时请手工卖出。`
      : '停止后不再出提案，也不再记上线记录；已有的记录保留。'
    if (!await confirm({ title: `停止跟踪「${b.strategyName}」`, message: owned, confirmText: '停止跟踪', danger: true })) return
    await run(async () => {
      await put(current().filter((x) => x.strategyKey !== b.strategyKey))
      toast.info('已停止跟踪')
    })
  }
  const preview = async (b: SimBindingInfo) => {
    const key = bindingPreviewKey(b), seq = ++previewSeq.current
    setPreviews((p) => ({ ...p, [key]: { seq, value: '' } }))
    try {
      const r = await api.previewSimBinding(accountId, b.strategyKey)
      setPreviews((p) => finishPreview(p, key, seq, r))
    } catch (e) {
      setPreviews((p) => finishPreview(p, key, seq, e instanceof Error ? e.message : String(e)))
    }
  }
  const resolve = (p: SimProposalV6, approve: boolean) => void run(async () => {
    if (approve) {
      const result = await api.approveSimProposal(accountId, p.id)
      toast.success(`已提交 ${result.ids.length} 笔模拟委托`)
    } else {
      await api.dismissSimProposal(accountId, p.id)
      toast.info('已忽略调仓提案')
    }
  })

  const bindings = data?.bindings ?? []
  const equity = view.state.equity
  return <section className="panel overflow-hidden" aria-label="策略跟踪" data-ux-block="strategy-bindings">
    <div className="panel-head flex-wrap gap-2 border-b border-[var(--line)]">
      <h2 className="m-0 text-base font-semibold">策略跟踪</h2>
      {data && <span className="muted text-xs">已分配资金上限 {Math.round(data.allocUsed * 100)}% / 100% · 下次评估 {nextEvalText(data.nextEvalAt) || '下一个交易日收盘后'}</span>}
      <button type="button" className="btn btn-primary ml-auto" data-action="bind" disabled={busy || bindings.length >= (data?.max ?? 4)}
        onClick={() => setDialog({})}><Link2 className="h-3.5 w-3.5" />跟踪一条策略</button>
    </div>
    {error && <SimReadError error={error} className="mx-4 my-3" />}
    {!data ? <div className="p-4"><LoadingState rows={2} label="正在读取跟踪的策略…" /></div> : bindings.length === 0 ? (
      <p className="muted m-0 px-4 py-3 text-sm">还没有跟踪的策略。点“跟踪一条策略”，选一条策略、给它一个资金上限，它就只动自己范围内的持仓。</p>
    ) : (
      <div className="divide-y divide-[var(--line)]">
        {bindings.map((b) => {
          const check = bindingCheckTag(b)
          const pv = previews[bindingPreviewKey(b)]?.value
          return <div key={b.strategyKey} className="grid gap-1.5 px-4 py-3 text-sm" data-binding={b.strategyKey}>
            <div className="flex flex-wrap items-center gap-2">
              <strong>{b.strategyName}</strong>
              {b.kindLabel && <span className="tag tag-muted">{b.kindLabel}</span>}
              {b.source && <span className="tag tag-muted">{SOURCE_TEXT[b.source] ?? b.source}</span>}
              {check && <span className={`tag ${check.tone}`}>{check.text}</span>}
              {b.hold?.long && <span className="tag tag-bad" data-field="hold-long" title="补齐之前不会出新提案。到“系统 → 数据健康”看原因并补数。">{b.hold.long}</span>}
              {b.gone && <span className="tag tag-bad">策略已删除</span>}
            </div>
            <div className="muted flex flex-wrap gap-x-3 gap-y-0.5 text-xs">
              <span data-field="alloc">资金上限 {pct(b.allocPct, 0)}（约 {money(equity * b.allocPct, 0)} 元）</span>
              <span data-field="mode">方式 {MODE_TEXT[b.mode] ?? b.mode}</span>
              <span>{targetText(b)}</span>
              <span>名下市值 {b.ownedValue > 0 ? `约 ${money(b.ownedValue, 0)} 元（${b.ownedCodes} 只）` : '0（还没有归它的持仓）'}</span>
              <span data-field="next-eval">下次评估 {nextEvalText(b.nextEvalAt) || '下一个交易日收盘后'}</span>
              <span data-evidence="live">{bindingLiveText(b)}</span>
            </div>
            {b.hold && <p className="m-0 text-xs text-[var(--warn)]" data-field="hold" title={b.hold.tip}>{b.hold.text}</p>}
            {b.migrated && <p className="m-0 text-xs text-[var(--warn)]" data-field="migrated">从旧的单策略跟随迁来，资金上限沿用 100%（整个账户）；可以点“修改”调低，让它只用一部分资金。</p>}
            {b.mode === 'auto_sim' && b.autoBlocked && <p className="m-0 text-xs text-[var(--warn)]">收盘时改出提案，需要你确认：{b.autoBlocked}</p>}
            <div className="flex flex-wrap gap-2">
              <button type="button" className="btn btn-ghost" data-action="preview" disabled={busy || b.gone || pv === ''} onClick={() => void preview(b)}>{pv === '' ? '试算中…' : '立即试算'}</button>
              <button type="button" className="btn btn-ghost" data-action="edit" disabled={busy || b.gone} onClick={() => setDialog({ editing: b })}>修改</button>
              {b.mode !== 'track' && <button type="button" className="btn btn-ghost" data-action="pause" disabled={busy} onClick={() => pause(b)}>暂停（只记录）</button>}
              <button type="button" className="btn btn-ghost" data-action="unbind" disabled={busy} onClick={() => void unbind(b)}>停止跟踪</button>
            </div>
            {typeof pv === 'string' && pv !== '' && <ErrorState error={pv} />}
            {pv && typeof pv === 'object' && <div className="grid gap-1">
              <p className="muted m-0 text-xs">立即试算：按 {pv.date} 收盘算出的清单，只预览，不生成提案、不下单。{pv.gap && <span className="text-[var(--warn)]" data-field="gap"> 那天{pv.gap}，只供参考。</span>}</p>
              <RebalancePreview orders={pv.plan.orders} info={pv} names={pv.names} prices={pv.plan.prices} checks={pv.checks} note={pv.plan.note} date={pv.date}
                emptyReason={pv.plan.emptyReason || '未生成委托'} />
            </div>}
          </div>
        })}
      </div>
    )}
    <div className="border-t border-[var(--line)] px-4 py-2 text-sm font-semibold">提案历史</div>
    {proposals.length === 0 ? <p className="muted m-0 px-4 pb-3 text-xs">还没有调仓提案。提案审批和自动模拟的策略在交易日收盘同步后出提案。</p> : (
      <div className="max-h-96 divide-y divide-[var(--line)] overflow-auto">
        {proposals.map((p) => {
          const pending = p.mode === 'proposal' && p.status === 'pending'
          const binding = pending && bindings.find(b => b.accountId === accountId && b.strategyKey === p.strategyKey)
          const difference = binding && proposalDifference(p, previews[bindingPreviewKey(binding)]?.value)
          return <details key={p.id} open={pending || undefined} className="px-4 py-2 text-sm">
            <summary className="cursor-pointer">
              <time className="mono" dateTime={p.signalDate}>{p.signalDate}</time>
              <span className="ml-2">{p.strategyName || p.plan.strategyName || `策略 #${p.strategyId}`}</span>
              <span className={`tag ml-2 ${pending ? 'tag-warn' : p.status === 'rejected' ? 'tag-bad' : 'tag-muted'}`}>{STATUS_TEXT[p.status]}</span>
              <span className="muted ml-2 text-xs">{MODE_TEXT[p.mode] ?? p.mode} · {p.plan.orders.length} 笔</span>
              {p.checkStatus === 'fail' && <span className="tag tag-bad ml-2">未通过体检</span>}
            </summary>
            {p.reason && <p className="muted my-2 whitespace-pre-line text-xs">{p.reason}</p>}
            {p.plan.orders.length > 0 && <div className="mt-2">
              <RebalancePreview orders={p.plan.orders} info={p.plan} names={view.names} prices={p.plan.prices} note={p.plan.note} busy={busy}
                weights={proposalWeights(p, view)}
                onConfirm={pending ? () => resolve(p, true) : undefined}
                actions={pending ? <>
                  {difference && <p role="status" className="m-0 basis-full text-xs text-[var(--warn)]">{difference}</p>}
                  <AIScreenButton orders={p.plan.orders} />
                  <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => resolve(p, false)}>忽略</button>
                </> : undefined} />
            </div>}
          </details>
        })}
      </div>
    )}
    {dialog && <BindStrategyDialog accountId={accountId} editing={dialog.editing} onClose={() => setDialog(null)}
      onSaved={(resp) => { ++loadSeq.current; updateBindings(resp); reload() }} />}
  </section>
}
