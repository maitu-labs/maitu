import { useCallback, useEffect, useId, useRef, useState, useSyncExternalStore, type FormEvent } from 'react'
import { BellPlus, X } from 'lucide-react'
import { api, type AlertMetric, type AlertTarget, type AlertWatchStatus, type CalendarDigest, type CompositeAlert, type CompositeCondition, type CompositeMetric, type CryptoSymbolsResp, type PriceAlert, type PriceAlertInput, type PriceAlertLog, type USAlertWatchItem, type USQuote } from './api'
import { usAlertWatchApi } from './api/endpoints'
import { queryCache } from './hooks/useQuery'
import { PRICE_ALERTS_KEY } from './kline/alertLevels'
import { useLiveStream } from './hooks/useLiveStream'
import { useConfirm, useToast } from './ui/Feedback'
import { useSystemNotifier } from './hooks/useSystemNotifier'
import { usePushFailureNotice } from './hooks/usePushFailureNotice'
import { useNotifyStatus } from './hooks/useNotifyStatus'
import { alertNoticeContent } from './systemNotify'
import { alertJumpLabel } from './alertNotify'
import { ErrorBoundary } from './ui/ErrorBoundary'
import CompositeConditionRow from './CompositeConditionRow'
import { describeCondition, isCloseMetric, isPerpMetric, PERP_NOTE } from './compositeConditions'
import { deleteCompositeRule, mergeWatchSnapshot, missedAlertLogs, watchSnapshot } from './priceAlertsModel'
import { ErrorState, LoadingState } from './ui/StateViews'
import { SecName } from './ui/SecName'
import { ChannelHint } from './ui/ChannelHint'
import { HoverTip } from './ui/Term'
import { hashHref } from './ui/stateViewsModel'
import { quoteKey, useQuoteFeed, useQuoteSnap, type QuoteSnap } from './hooks/quoteStore'
import { useVisibilityPoll } from './hooks/useVisibilityPoll'
import { useStreamStatus } from './hooks/streamHub'
import { spotAlertQuote, alertMetricsFor, alertTargetHref, batchQuotable, stalledNote, PRICE_PRESETS, presetLabel, presetOp, presetThreshold, quoteText, triggerDistance, usAlertQuote, usWatchLine, US_SESSION_NOTE, type AlertQuote } from './alertTargetModel'

const metrics: Record<AlertMetric, string> = { price: '价格', change_pct: '涨跌幅 (%)', pe_pct: '近 5 年 PE 分位 (%)', rsi14: 'RSI(14)' }
const kinds = { stock: 'A 股', fund: '场内 ETF', crypto: '加密现货', us: '美股' }
const formatTime = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', dateStyle: 'short', timeStyle: 'short' })
const inputClass = 'rounded-md border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2.5 py-1.5 text-sm text-[var(--ink)]'
const closeCompositeMetrics = { has: (metric: CompositeMetric) => isCloseMetric(metric) }
type CompositePreset = { name: string; conditions: CompositeCondition[] }

function CompositeAlertPanel({ preset }: { preset?: CompositePreset }) {
  const toast = useToast()
  const confirm = useConfirm()
  const [items, setItems] = useState<CompositeAlert[]>([])
  const [editing, setEditing] = useState<CompositeAlert | null>(null)
  const [formOpen, setFormOpen] = useState(Boolean(preset))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const blank = (): CompositeCondition => ({ kind: 'stock', code: '', metric: 'price', op: 'gte', threshold: 0 })
  const [name, setName] = useState(preset?.name ?? '')
  const [logic, setLogic] = useState<'and' | 'or'>('and')
  const [conditions, setConditions] = useState<CompositeCondition[]>(() => preset?.conditions.map((c) => ({ ...c })) ?? [blank(), blank()])
  const [cooldownMin, setCooldownMin] = useState(60)
  useEffect(() => { api.compositeAlerts().then(setItems, (e: Error) => setError(e.message)) }, [])
  const start = (item?: CompositeAlert) => {
    setEditing(item ?? null); setFormOpen(true); setName(item?.name ?? ''); setLogic(item?.logic ?? 'and'); setConditions(item?.conditions?.length ? item.conditions : [blank(), blank()]); setCooldownMin(item?.cooldownMin ?? 60); setError('')
  }
  const save = async () => {
    setBusy(true); setError('')
    try {
      const saved = await api.saveCompositeAlert({ name, logic, conditions, enabled: editing?.enabled ?? true, cooldownMin, muteStart: editing?.muteStart ?? '', muteEnd: editing?.muteEnd ?? '' }, editing?.id)
      setItems((all) => editing ? all.map((item) => item.id === saved.id ? saved : item) : [saved, ...all]); setEditing(null); setFormOpen(false); toast.success('复合告警已保存')
    } catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const remove = async (rule: CompositeAlert) => {
    setBusy(true)
    try {
      if (!await deleteCompositeRule(rule, confirm, api.deleteCompositeAlert)) return
      setItems(all => all.filter(item => item.id !== rule.id))
      if (editing?.id === rule.id) {
        setEditing(null)
        setFormOpen(false)
      }
      setError('')
    } catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  return <div className="grid min-w-0 gap-3">
    {error && <ErrorState error={error} />}
    {formOpen ? <div className="grid min-w-0 gap-3 rounded-lg border border-[var(--line)] p-3 text-sm [&_input]:min-w-0 [&_select]:min-w-0">
      <div className="grid gap-3 sm:grid-cols-3"><label className="grid gap-1">名称<input className={inputClass} value={name} onChange={(e) => setName(e.target.value)} maxLength={80} /></label><label className="grid gap-1">逻辑<select className={inputClass} value={logic} onChange={(e) => setLogic(e.target.value as 'and' | 'or')}><option value="and">全部满足（AND）</option><option value="or">任一满足（OR）</option></select></label><label className="grid gap-1">冷却（分钟）<input className={inputClass} type="number" min={1} max={10080} value={cooldownMin} onChange={(e) => setCooldownMin(Number(e.target.value) || 0)} /></label></div>
      <div className="grid gap-2">{conditions.map((condition, index) => <CompositeConditionRow key={index} condition={condition} canRemove={conditions.length > 2} onChange={(next) => setConditions((all) => all.map((item, i) => i === index ? next : item))} onRemove={() => setConditions((all) => all.filter((_, i) => i !== index))} />)}</div>
      {conditions.some((condition) => closeCompositeMetrics.has(condition.metric)) && <p className="muted m-0 text-xs">收盘评估：均线、RSI、估值、温度计档位、因子排名和新闻排雷在交易日收盘同步后计算。</p>}
      {conditions.some((condition) => isPerpMetric(condition.metric)) && <p className="muted m-0 text-xs">{PERP_NOTE}</p>}
      <div className="flex flex-wrap justify-between gap-2"><button type="button" className="btn btn-ghost" onClick={() => setConditions((all) => all.length < 8 ? [...all, blank()] : all)}>添加条件</button><div className="flex gap-2"><button type="button" className="btn" onClick={() => { setEditing(null); setFormOpen(false) }}>取消</button><button type="button" className="btn btn-primary" disabled={busy} onClick={() => void save()}>{busy ? '保存中…' : '保存复合告警'}</button></div></div>
    </div> : <button type="button" className="btn btn-primary self-start" disabled={busy} onClick={() => start()}>新建复合告警</button>}
    {items.length === 0 ? <p className="muted text-sm">还没有复合告警。</p> : <ul className="m-0 grid list-none divide-y divide-[var(--line)] p-0">{items.map((item) => <li key={item.id} className="flex flex-wrap items-center justify-between gap-2 py-3 text-sm"><div><strong>{item.name}</strong><div className="muted text-xs">{item.logic.toUpperCase()} · {item.conditions.length} 个条件 · 冷却 {item.cooldownMin} 分钟</div><div className="muted text-xs">{item.conditions.map(describeCondition).join('；')}</div>{item.conditions.some((condition) => closeCompositeMetrics.has(condition.metric)) && <span className="tag tag-muted mt-1">收盘评估</span>}{item.dailyNote && <div className="muted text-xs">{item.dailyNote}</div>}{item.conditions.some((condition) => condition.metric === 'factor_rank') && <div className="muted text-xs">无当日截面排名时不触发</div>}{item.conditions.filter((condition) => condition.metric === 'factor_rank' && condition.kind !== 'stock').map((condition, conditionIndex) => <div className="muted text-xs" key={`${condition.code}-${conditionIndex}`}>综合因子排名条件不适用于此标的</div>)}</div><div className="flex gap-2"><button type="button" className="btn btn-ghost" disabled={busy} onClick={() => start(item)}>编辑</button><button type="button" className="btn btn-ghost" disabled={busy} onClick={() => void remove(item)}>删除</button></div></li>)}</ul>}
  </div>
}

// ---------- v7-W3：现价、距触发、触发记录可点（方案 5.4 节） ----------

type QuoteTargetRef = { kind: AlertTarget['kind']; code: string }

/** 行情快照 → 告警用的现价。快照的 changePct 是比率，这里换成百分数；昨收缺失时涨跌幅算不出。 */
function snapQuote(snap: QuoteSnap | undefined): AlertQuote | undefined {
  if (!snap || !(snap.price > 0)) return undefined
  return { price: snap.price, changePct: snap.preClose > 0 ? snap.changePct * 100 : null, trading: snap.trading, time: snap.time, halted: snap.halted }
}

/**
 * 设告警弹窗里那一只 A 股、场内 ETF 的现价：订阅行情推流（与看盘页同一份快照，只调用 useQuoteFeed / useQuoteSnap）。
 * 弹窗通常是从看盘页的焦点证券打开的，和看盘页订阅的是同一只，不多占单连接 80 只证券的名额。
 */
function useDialogQuote(target: QuoteTargetRef | null): AlertQuote | undefined {
  const cn = target && (target.kind === 'stock' || target.kind === 'fund') ? target : null
  useQuoteFeed(cn ? [cn] : [])
  const snap = useQuoteSnap(cn ? quoteKey(cn.kind, cn.code) : null)
  const crypto = useCryptoDialogQuote(target?.kind === 'crypto' ? target : null)
  const us = useUSDialogQuote(target?.kind === 'us' ? target.code : null)
  if (!target) return undefined
  if (target.kind === 'us') return us
  return target.kind === 'crypto' ? crypto : snapQuote(snap)
}

/**
 * v8-G4：设美股告警时弹窗里的现价：打开时先取一次美股证券接口，之后跟美股报价推流 us:quote:{代码}（美股页开着时就是同一个主题，不多占轮询），断线时 15 秒取一次兜底。
 */
function useUSDialogQuote(code: string | null): AlertQuote | undefined {
  const [quote, setQuote] = useState<USQuote | null>(null)
  // 先取一次当前报价：休市时推流只给新主题补一帧，美股页已经订阅了同一主题时弹窗收不到这一帧。
  useEffect(() => {
    setQuote(null)
    if (!code) return
    const ctrl = new AbortController()
    api.securityUS(code, ctrl.signal).then((r) => {
      const q = r.quote
      if (q) setQuote((prev) => (prev && prev.ts >= q.ts ? prev : q))
    }, () => {})
    return () => ctrl.abort()
  }, [code])
  useLiveStream<{ us_quote: USQuote }>(code ? `us:quote:${code}` : null, {
    us_quote: (q) => { if (q.symbol === code) setQuote((prev) => (prev && prev.ts > q.ts ? prev : q)) },
  }, async () => {
    if (!code) return {}
    const r = await api.securityUS(code)
    return r.quote ? { us_quote: r.quote } : {}
  }, { fallbackMs: 15_000 })
  return usAlertQuote(quote)
}

/** v8-G4：规则表里美股规则的监控状态与现价（GET /api/alerts/us-watch，约 30 秒一次，后台标签页暂停）。 */
function useUSAlertWatch(active: boolean): Record<string, USAlertWatchItem> {
  const [items, setItems] = useState<Record<string, USAlertWatchItem>>({})
  useVisibilityPoll(async () => {
    const res = await usAlertWatchApi.get().catch(() => null)
    if (res) setItems(res.items ?? {})
  }, active ? 30_000 : null, { immediate: true, key: active ? 'us' : '' })
  return items
}

// 基础价格接口没有 24 小时涨跌。弹窗单独查默认现货交易所的滚动行情，规则列表不增加请求。
function useCryptoDialogQuote(target: QuoteTargetRef | null) {
  const code = target?.code ?? null
  const [snapshot, setSnapshot] = useState<CryptoSymbolsResp | null>(null)
  useVisibilityPoll(async ({ active }) => {
    if (!code) return
    const data = await api.cryptoSymbols({ venue: 'auto', symbols: [code] }).catch(() => null)
    if (active()) setSnapshot(data)
  }, code ? 60_000 : null, { immediate: true, key: code ?? '' })
  const prices = useCryptoQuotes(target ? [target] : [])
  return code ? spotAlertQuote(code, snapshot, prices[code]) : undefined
}

/** 加密交易对的现价：用加密页已有的报价接口，30 秒刷新一次，后台标签页暂停。最多 10 只。 */
function useCryptoQuotes(targets: QuoteTargetRef[]): Record<string, AlertQuote> {
  const symbols = uniqueTargets(targets.filter((t) => t.kind === 'crypto')).slice(0, 10).map((t) => t.code)
  const [quotes, setQuotes] = useState<Record<string, AlertQuote>>({})
  const key = symbols.join(',')
  useVisibilityPoll(async () => {
    const next: Record<string, AlertQuote> = {}
    await Promise.all(symbols.map((symbol) => api.cryptoPrice(symbol).then((tick) => {
      if (tick.price > 0) next[symbol] = { price: tick.price, changePct: tick.pct24h ?? null, source: tick.source }
    }, () => {})))
    setQuotes(next)
  }, symbols.length ? 30_000 : null, { immediate: true, key })
  return quotes
}

/**
 * 规则表的现价（键为 kind:code）。A 股、ETF 一次批量取（GET /api/news/quotes，最多 50 只）：不走行情推流，
 * 因为单连接最多 80 只证券、超了整次订阅被拒，看盘页自选已经用到 70 只，规则表再加会把看盘页的推流挤掉。
 * 加密用加密页的报价接口。30 秒刷新一次，后台标签页暂停。
 */
function useRuleQuotes(targets: QuoteTargetRef[]): Record<string, AlertQuote> {
  const cn = uniqueTargets(targets.filter(batchQuotable)).slice(0, 50)
  const crypto = useCryptoQuotes(targets)
  const [quotes, setQuotes] = useState<Record<string, AlertQuote>>({})
  const key = cn.map((t) => t.code).join(',')
  useVisibilityPoll(async () => {
    const res = await api.newsQuotes(cn.map((t) => t.code)).catch(() => null)
    if (!res) return
    const next: Record<string, AlertQuote> = {}
    for (const t of cn) {
      const q = res[t.code]
      // 这个接口的 changePct 是比率，换成百分数。
      if (q && q.price > 0) next[`${t.kind}:${t.code}`] = { price: q.price, changePct: q.changePct * 100, trading: q.trading, time: q.time, halted: q.halted }
    }
    setQuotes(next)
  }, cn.length ? 30_000 : null, { immediate: true, key })
  const out = { ...quotes }
  for (const [symbol, q] of Object.entries(crypto)) out[`crypto:${symbol}`] = q
  return out
}

function uniqueTargets(targets: QuoteTargetRef[]): QuoteTargetRef[] {
  const seen = new Set<string>()
  return targets.filter((t) => {
    const k = `${t.kind}:${t.code}`
    if (!t.code || seen.has(k)) return false
    seen.add(k)
    return true
  })
}

/** 现价元素的统一标记（方案 7.2 第 1 项）：data-live-price=价格数值，data-live-sec=kind:code。只标价格，不标涨跌幅。 */
function livePriceAttrs(target: QuoteTargetRef, price: number) {
  return { 'data-live-price': String(price), 'data-live-sec': `${target.kind}:${target.code}` }
}

/** 规则表一行的“现价 1,519.00 · 距触发 +2.0%”；只有价格、涨跌幅两种盘中指标有，取不到现价就不显示。 */
function RuleDistance({ rule, quote }: { rule: PriceAlert; quote: AlertQuote | undefined }) {
  const d = triggerDistance(rule, quote)
  if (!d || !quote) return null
  const tone = d.state === 'near' ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'
  return <div className="text-xs" data-alert-part="distance">
    {/* 规则表的现价批量取、约 30 秒一次，不是看盘页那条推流（v7-W3 评审第 3 条）。 */}
    <HoverTip tip={`约 30 秒刷新一次${quote.time ? `，行情时间 ${quote.time.slice(-8)}` : ''}`}><span className="mono" {...(rule.metric === 'price' ? livePriceAttrs(rule, quote.price) : {})}>{d.current}</span></HoverTip>
    {d.distance && <span className="muted"> · </span>}{d.tip ? <HoverTip tip={d.tip} className={`mono ${tone}`}>{d.distance}</HoverTip> : <span className={`mono ${tone}`}>{d.distance}</span>}
  </div>
}

/** v8-G4：美股规则的监控状态一行（已暂停、取不到报价、休市）；监控中不另写。 */
function USWatchLine({ item }: { item: USAlertWatchItem | undefined }) {
  const line = usWatchLine(item)
  if (!line) return null
  return <div className={`text-xs ${line.tone === 'warn' ? 'text-[var(--warn)]' : 'muted'}`} data-alert-part="us-watch" data-state={item?.state}>{line.text}</div>
}

/** 规则表的“名称 代码”，点进该证券的看盘页（加密进加密行情页；加密没有中文名时只写交易对）。 */
function AlertTargetName({ kind, code, name }: { kind: string; code: string; name: string }) {
  const href = alertTargetHref(kind, code) || undefined
  if (kind === 'crypto' && (!name || name === code)) return href ? <a className="font-semibold hover:underline" href={hashHref(href)}>{code}</a> : <strong>{code}</strong>
  return <SecName code={code} name={name} kind={kind} href={href} className="font-semibold" />
}

/** 触发记录的文字：服务端写成“贵州茅台 600519，价格 …”（旧记录代码在前），名称已经在行首单独写了，去掉重复的前缀。 */
function logDetail(item: PriceAlertLog): string {
  for (const prefix of [`${item.name} ${item.code}，`, `${item.code} ${item.name}，`, `${item.code} ，`, `${item.code}，`]) {
    if (item.message.startsWith(prefix)) return item.message.slice(prefix.length)
  }
  return item.message
}

/** 触发记录一行：整行是一个链接，进该证券的看盘页（加密进加密行情页）；代码不合法时是纯文字。 */
function AlertLogRow({ item }: { item: PriceAlertLog }) {
  const href = alertTargetHref(item.kind, item.code, item.id)
  const body = <>
    <span className="min-w-0">
      {item.kind === 'crypto' && (!item.name || item.name === item.code)
        ? <strong className="mono">{item.code}</strong>
        : <SecName code={item.code} name={item.name} kind={item.kind} className="font-semibold" />}
      {item.kind === 'crypto' && <span className="tag tag-muted ml-1.5">现货</span>}
      <span className="ml-1.5">{logDetail(item)}</span>
    </span>
    <time className="muted shrink-0 text-xs" dateTime={new Date(item.triggeredAt).toISOString()}>{formatTime.format(item.triggeredAt)}</time>
  </>
  const cls = 'flex flex-wrap items-baseline justify-between gap-2 py-3'
  return href
    ? <a className={`${cls} -mx-2 rounded-md px-2 text-[var(--ink)] no-underline hover:bg-[var(--bg-subtle)]`} href={hashHref(href)} data-jump="alert-log" title={item.kind === 'crypto' ? '进加密现货' : item.kind === 'us' ? '进美股页' : '进看盘'}>{body}</a>
    : <div className={cls}>{body}</div>
}

type AlertSection = 'rules' | 'logs' | 'composite'
/** 紧凑形态（消息中心“告警”标签）里请外层打开完整的告警窗口：新建、编辑某条规则、管理复合告警。 */
type EditorRequest = { edit?: PriceAlert; section?: AlertSection }

type AlertManagerProps = {
  target?: AlertTarget
  onClose: () => void
  recent?: PriceAlertLog
  watchStatuses?: AlertWatchStatus[]
  startWithForm?: boolean
  composite?: CompositePreset
  notePreset?: string
  onSaved?: (alert: PriceAlert) => void
  /** 从这条规则直接进入编辑。 */
  editRule?: PriceAlert
  initialSection?: AlertSection
  /** v5 W2：紧凑形态（消息中心里，宽约 400px）。表单不在这里展开，改由 onOpenEditor 打开完整窗口。 */
  compact?: boolean
  onOpenEditor?: (request: EditorRequest) => void
  /** v7-W7：新建时预填的阈值与方向（看盘页点五档价位打开）；只作表单初值。 */
  prefillThreshold?: number
  prefillOp?: 'gte' | 'lte'
}

/** 告警的规则、触发记录与复合告警（告警窗口的正文；v5 W2 起消息中心“告警”标签以紧凑形态复用）。 */
function AlertManager({ target, onClose, recent, watchStatuses = [], startWithForm = false, composite, notePreset, onSaved, editRule, initialSection, compact = false, onOpenEditor, prefillThreshold, prefillOp }: AlertManagerProps) {
  const toast = useToast()
  const [items, setItems] = useState<PriceAlert[]>([])
  const [logs, setLogs] = useState<PriceAlertLog[]>([])
  const [section, setSection] = useState<AlertSection>(initialSection ?? (composite ? 'composite' : compact ? 'logs' : 'rules'))
  const [editing, setEditing] = useState<PriceAlert | null>(editRule ?? null)
  const [creating, setCreating] = useState(startWithForm || editRule !== undefined)
  const [kind, setKind] = useState<AlertTarget['kind']>(editRule?.kind ?? target?.kind ?? 'stock')
  const [metric, setMetric] = useState<AlertMetric>(editRule?.metric ?? 'price')
  const [deleting, setDeleting] = useState<number>()
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(!target)
  const [error, setError] = useState('')

  useEffect(() => {
    if (target) return
    let active = true
    Promise.all([api.priceAlerts(), api.priceAlertLogs()]).then(([rules, history]) => {
      if (active) { setItems(rules); setLogs(history) }
    }, (e: Error) => { if (active) setError(e.message) }).finally(() => { if (active) setLoading(false) })
    return () => { active = false }
  }, [target])

  const startEdit = (item: PriceAlert | null) => {
    if (compact && onOpenEditor) { onOpenEditor(item ? { edit: item } : {}); return }
    setEditing(item)
    setCreating(true)
    setKind(item?.kind ?? 'stock')
    setMetric(item?.metric ?? 'price')
    setError('')
  }
  const update = async (action: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try { await action() }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const save = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const data = new FormData(e.currentTarget)
    const rule: PriceAlertInput = {
      kind, code: target?.code ?? String(data.get('code')), name: target?.name ?? String(data.get('name')),
      metric, op: data.get('op') === 'lte' ? 'lte' : 'gte', threshold: Number(data.get('threshold')),
      cooldownMin: Number(data.get('cooldown')), enabled: editing?.enabled ?? true, note: String(data.get('note')),
    }
    void update(async () => {
      const result = await api.savePriceAlert(rule, editing?.id)
      if (result.kind === 'us' || editing?.kind === 'us') queryCache.invalidate(PRICE_ALERTS_KEY)
      if (target) { toast.success('已设盯盘告警'); onSaved?.(result); onClose(); return }
      setItems((all) => editing ? all.map((item) => item.id === result.id ? result : item) : [result, ...all])
      // 从某条规则直接进入编辑（消息中心里点“编辑”）：保存后关窗口，回到消息中心的列表。
      if (editRule) { toast.success('告警已保存'); onClose(); return }
      setCreating(false)
    })
  }
  const history = recent && !logs.some(({ id }) => id === recent.id) ? [recent, ...logs] : logs
  // v7-W3：表单顶部的现价（设告警或编辑一条规则时）与规则表的“现价 · 距触发”。只在看得到的时候订阅。
  const formTarget: QuoteTargetRef | null = creating ? (target ?? (editing ? { kind: editing.kind, code: editing.code } : null)) : null
  const ruleTargets: QuoteTargetRef[] = !creating && !loading && section === 'rules' ? items.filter((item) => item.enabled && (item.metric === 'price' || item.metric === 'change_pct')) : []
  const formQuote = useDialogQuote(formTarget)
  // 弹窗现价来自推流（A 股、ETF）：推流断开时变灰并写明停在哪一刻；加密走 30 秒一次的报价接口，不受推流影响。
  const streamStatus = useStreamStatus()
  const formStalled = formTarget && formTarget.kind !== 'crypto' && formQuote ? stalledNote(streamStatus, formQuote.time) : ''
  const cnRuleQuotes = useRuleQuotes(ruleTargets)
  // v8-G4：美股规则的监控状态与现价（插件未运行写“已暂停”，常规时段内取不到报价写上次取到的时间）。
  const usWatch = useUSAlertWatch(ruleTargets.some((t) => t.kind === 'us'))
  const ruleQuotes: Record<string, AlertQuote> = { ...cnRuleQuotes }
  for (const [code, item] of Object.entries(usWatch)) {
    const q = usAlertQuote(item.quote)
    if (q) ruleQuotes[`us:${code}`] = q
  }
  const thresholdInput = useRef<HTMLInputElement>(null)
  const opSelect = useRef<HTMLSelectElement>(null)
  const switchMetric = (next: AlertMetric) => {
    if (next !== metric && thresholdInput.current) thresholdInput.current.value = ''
    setMetric(next)
  }
  const applyPreset = (pct: number) => {
    if (!formTarget || !formQuote) return
    const value = presetThreshold(formTarget.kind, formQuote.price, pct)
    if (value == null) return
    if (thresholdInput.current) thresholdInput.current.value = String(value)
    if (opSelect.current) opSelect.current.value = presetOp(pct)
  }
  const sections: { key: AlertSection; label: string }[] = compact
    ? [{ key: 'logs', label: '触发记录' }, { key: 'rules', label: '规则' }, { key: 'composite', label: '复合告警' }]
    : [{ key: 'rules', label: '规则' }, { key: 'logs', label: '触发记录' }, { key: 'composite', label: '复合告警' }]

  return <>
      {error && <ErrorState error={error} />}
      {watchStatuses.map((status) => <div className="error" role="alert" key={status.topic}>{status.topic}：{status.message}</div>)}
      {creating ? <form onSubmit={save} key={editing?.id ?? 'new'} className="grid gap-4 text-sm">
        {kind === 'crypto' && <p className="m-0 text-xs text-[var(--ink-2)]" data-alert-part="crypto-market">只监控默认现货，不跟随图表切换交易所或永续。</p>}
        {formTarget && formQuote && <p className="m-0 text-sm" data-alert-part="quote" data-stalled={formStalled ? '' : undefined}><span className={`mono ${formStalled ? 'text-[var(--ink-3)]' : ''}`} {...livePriceAttrs(formTarget, formQuote.price)} data-live-stale={formStalled ? '' : undefined}>{quoteText(formTarget.kind, formQuote)}</span>{formStalled && <span className="muted ml-2 text-xs">{formStalled}</span>}</p>}
        {!target && <div className="grid gap-3 sm:grid-cols-3">
          <label className="grid gap-1">类别<select className={inputClass} value={kind} onChange={(e) => {
            const next = e.target.value as AlertTarget['kind']
            setKind(next)
            if (!alertMetricsFor(next).includes(metric)) switchMetric('price')
          }}>{Object.entries(kinds).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select></label>
          <label className="grid gap-1">代码<input className={inputClass} name="code" defaultValue={editing?.code} placeholder={kind === 'crypto' ? 'BTCUSDT' : kind === 'fund' ? '510300' : kind === 'us' ? 'AAPL' : '600519'} maxLength={24} required /></label>
          <label className="grid gap-1">名称（可选）<input className={inputClass} name="name" defaultValue={editing?.name} maxLength={80} /></label>
        </div>}
        <div className="grid gap-3 sm:grid-cols-3">
          <label className="grid gap-1">指标<select className={inputClass} value={metric} onChange={(e) => switchMetric(e.target.value as AlertMetric)}>
            {alertMetricsFor(kind).map((value) => <option key={value} value={value}>{kind === 'crypto' && value === 'change_pct' ? '24 小时涨跌幅 (%)' : metrics[value]}</option>)}
          </select></label>
          <label className="grid gap-1">触发方向<select ref={opSelect} className={inputClass} name="op" defaultValue={editing?.op ?? prefillOp ?? 'gte'}><option value="gte">上穿或达到</option><option value="lte">下穿或达到</option></select></label>
          <label className="grid gap-1">阈值<input ref={thresholdInput} className={inputClass} name="threshold" type="number" step="any" defaultValue={editing?.threshold ?? prefillThreshold} required /></label>
        </div>
        {metric === 'price' && formTarget && formQuote && <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="按现价设阈值" data-alert-part="presets">
          {PRICE_PRESETS.map((pct) => <button key={pct} type="button" className="btn h-7 px-2.5 text-xs mono" title={`阈值设为现价 ${presetLabel(pct)}，方向${pct > 0 ? '上穿或达到' : '下穿或达到'}`} onClick={() => applyPreset(pct)}>{presetLabel(pct)}</button>)}
        </div>}
        <div className="grid gap-3 sm:grid-cols-[10rem_1fr]">
          <label className="grid gap-1">冷却（分钟）<input className={inputClass} name="cooldown" type="number" min={1} max={10080} defaultValue={editing?.cooldownMin ?? 60} required /></label>
          <label className="grid gap-1">备注（可选）<input className={inputClass} name="note" defaultValue={editing?.note ?? notePreset} maxLength={300} /></label>
        </div>
        <p className="muted m-0 text-xs">首次取值建立基线，穿越阈值时触发。{metric === 'pe_pct' || metric === 'rsi14' ? '收盘同步后检查。' : kind === 'crypto' ? '涨跌幅使用交易对的 24 小时变化。' : kind === 'us' ? (metric === 'change_pct' ? '涨跌幅相对上一个常规时段收盘。' : '') : '在 A 股交易时段检查。'}</p>
        {kind === 'us' && <p className="m-0 text-xs text-[var(--ink-2)]" data-alert-part="us-session">{US_SESSION_NOTE}</p>}
        {kind === 'us' && metric === 'price' && prefillThreshold != null && <p className="m-0 text-xs" data-alert-part="us-risk">
          按保存时的价格固定监控，不随风险地图调整。若已越过阈值，需重新穿越才提醒。
        </p>}
        <ChannelHint feature="alert" />
        <div className="flex justify-end gap-2">
          <button type="button" className="btn" onClick={target ? onClose : () => { setCreating(false); setError('') }}>取消</button>
          <button type="submit" className="btn btn-primary" disabled={busy}>{busy ? '保存中…' : '保存告警'}</button>
        </div>
      </form> : <>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="seg" aria-label="告警视图">
            {sections.map(({ key, label }) => <button key={key} type="button" className={section === key ? 'on' : ''} aria-pressed={section === key} onClick={() => setSection(key)}>{label}</button>)}
          </div>
          <button type="button" className="btn" disabled={loading} onClick={() => startEdit(null)}><BellPlus className="h-4 w-4" /> 新建告警</button>
        </div>
        <ChannelHint feature="alert" />
        {loading ? <LoadingState inline label="正在读取告警…" className="px-3 py-3" /> : section === 'rules' ? (
          items.length === 0 ? <p className="muted text-sm">还没有盯盘告警。</p> : <ul className="m-0 grid list-none divide-y divide-[var(--line)] p-0">
            {items.map((item) => <li key={item.id} className="flex flex-wrap items-center justify-between gap-2 py-3 text-sm">
              <div className="min-w-0 break-words">
                <AlertTargetName kind={item.kind} code={item.code} name={item.name} />
                {item.kind === 'crypto' && <span className="tag tag-muted ml-1.5">默认现货</span>}
                <div className="muted text-xs">{metrics[item.metric]} {item.op === 'gte' ? '≥' : '≤'} {item.threshold} · 冷却 {item.cooldownMin} 分钟{item.kind === 'us' && <span className="tag tag-muted ml-1.5" data-alert-part="us-session">仅常规时段</span>}</div>
                {item.kind === 'us' && item.enabled && <USWatchLine item={usWatch[item.code]} />}
                {item.enabled && <RuleDistance rule={item} quote={ruleQuotes[`${item.kind}:${item.code}`]} />}
                {item.note && <div className="muted text-xs">{item.note}</div>}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <label className="flex items-center gap-1 text-xs"><input type="checkbox" checked={item.enabled} disabled={busy} onChange={() => void update(async () => {
                  const result = await api.savePriceAlert({ ...item, enabled: !item.enabled }, item.id)
                  if (item.kind === 'us') queryCache.invalidate(PRICE_ALERTS_KEY)
                  setItems((all) => all.map((a) => a.id === result.id ? result : a))
                })} />启用</label>
                <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => startEdit(item)}>编辑</button>
                {deleting === item.id ? <>
                  <button type="button" className="btn btn-ghost" onClick={() => setDeleting(undefined)}>取消</button>
                  <button type="button" className="btn" disabled={busy} onClick={() => void update(async () => {
                    await api.deletePriceAlert(item.id)
                    if (item.kind === 'us') queryCache.invalidate(PRICE_ALERTS_KEY)
                    setItems((all) => all.filter((a) => a.id !== item.id)); setDeleting(undefined)
                  })}>确认删除</button>
                </> : <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => setDeleting(item.id)}>删除</button>}
              </div>
            </li>)}
          </ul>
        ) : section === 'composite' ? (compact && onOpenEditor
          // 复合告警的条件行很宽，消息中心里不展开编辑器，打开完整窗口管理。
          ? <div className="grid justify-items-start gap-2 py-2 text-sm"><p className="muted m-0 text-xs">多个条件同时（或任一）满足时提醒。</p><button type="button" className="btn" onClick={() => onOpenEditor({ section: 'composite' })}>管理复合告警</button></div>
          : <ErrorBoundary resetKey="composite-alerts" onClose={onClose}><CompositeAlertPanel preset={composite} /></ErrorBoundary>)
          : history.length === 0 ? <p className="muted text-sm">暂无触发记录。</p> : <ul className="m-0 grid list-none divide-y divide-[var(--line)] p-0">
          {history.map((item) => <li key={item.id} className="text-sm"><AlertLogRow item={item} /></li>)}
        </ul>}
      </>}
  </>
}

function AlertDialog(props: AlertManagerProps) {
  const { target, onClose, editRule } = props
  const dialog = useRef<HTMLDialogElement>(null)
  const title = useId()
  useEffect(() => { dialog.current?.showModal() }, [])
  // v7-W3：窗口里的证券名称和触发记录是站内链接，点了跳页时关掉窗口（模态窗口不会自己让开）。
  useEffect(() => {
    window.addEventListener('hashchange', onClose)
    return () => window.removeEventListener('hashchange', onClose)
  }, [onClose])
  return <dialog ref={dialog} aria-labelledby={title} onCancel={onClose}
    className="m-auto max-h-[85dvh] w-[min(44rem,calc(100%-2rem))] overflow-auto whitespace-normal rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] text-[var(--ink)] shadow-xl backdrop:bg-black/50">
    <div className="grid gap-4 p-4 sm:p-5">
      <div className="flex items-center justify-between gap-3">
        <h2 id={title} className="m-0 text-base font-semibold">{target ? `设告警 · ${target.name || target.code}` : editRule ? `编辑告警 · ${editRule.code} ${editRule.name}`.trim() : '盯盘告警'}
          {target?.kind === 'us' && target.name && target.name !== target.code && <span className="mono muted ml-1.5">{target.code}</span>}
        </h2>
        <button type="button" className="btn btn-ghost" aria-label="关闭告警窗口" onClick={onClose}><X className="h-4 w-4" /></button>
      </div>
      <AlertManager {...props} compact={false} onOpenEditor={undefined} />
    </div>
  </dialog>
}

/** 就地设告警（弹窗，不跳页）。label / className 可定制按钮；note 预填备注（例如资讯标题）；onSaved 在保存成功后回调。 */
export function SetAlertButton({ target, label = '设告警', className = 'btn', note, onSaved }: { target?: AlertTarget; label?: string; className?: string; note?: string; onSaved?: (alert: PriceAlert) => void }) {
  const [open, setOpen] = useState(false)
  return <>
    <button type="button" className={className} onClick={() => setOpen(true)}><BellPlus className="h-3.5 w-3.5" />{label}</button>
    {open && <ErrorBoundary resetKey="alert-dialog" onClose={() => setOpen(false)}><AlertDialog target={target} startWithForm notePreset={note} onSaved={onSaved} onClose={() => setOpen(false)} /></ErrorBoundary>}
  </>
}

// 预填复合告警规则并打开编辑器（如永续面板「设为告警」）；保存前仍由后端完整校验。
export function SetCompositeAlertButton({ preset, label = '设为告警' }: { preset: CompositePreset; label?: string }) {
  const [open, setOpen] = useState(false)
  return <>
    <button type="button" className="btn h-7 px-2 text-xs" onClick={() => setOpen(true)}><BellPlus className="h-3.5 w-3.5" />{label}</button>
    {open && <ErrorBoundary resetKey="alert-dialog" onClose={() => setOpen(false)}><AlertDialog composite={preset} onClose={() => setOpen(false)} /></ErrorBoundary>}
  </>
}

// ---------- v5 W2：告警推流的共享状态（消息中心“告警”标签与角标用） ----------

type AlertFeed = {
  /** 消息中心“告警”标签上次看过之后新到的触发与暂停条数。 */
  unread: number
  /** 最近一条触发记录（列表里还没刷新到时补在最前）。 */
  recent?: PriceAlertLog
  calendar?: CalendarDigest
  watchStatuses: Record<string, AlertWatchStatus>
}

let alertFeed: AlertFeed = { unread: 0, watchStatuses: {} }
let alertsViewing = false
const alertFeedListeners = new Set<() => void>()

function updateAlertFeed(update: (current: AlertFeed) => AlertFeed) {
  const next = update(alertFeed)
  if (next === alertFeed) return
  alertFeed = next
  for (const listener of alertFeedListeners) listener()
}

function subscribeAlertFeed(listener: () => void) {
  alertFeedListeners.add(listener)
  return () => { alertFeedListeners.delete(listener) }
}

/** 告警推流的共享状态：未读条数、最近一条触发、暂停中的监控。推流由 AlertCenter（外壳常驻）维护。 */
export function useAlertFeed(): AlertFeed {
  return useSyncExternalStore(subscribeAlertFeed, () => alertFeed, () => alertFeed)
}

/** 消息中心“告警”标签打开 / 关闭：打开期间新到的触发直接看得到，不计未读；打开时清零。 */
export function setAlertsViewing(viewing: boolean) {
  alertsViewing = viewing
  if (viewing) updateAlertFeed((current) => (current.unread ? { ...current, unread: 0 } : current))
}

function bumpUnread(current: AlertFeed): number {
  return alertsViewing ? 0 : current.unread + 1
}

/**
 * v5 W2：消息中心的“告警”标签（盯盘告警的触发记录 + 规则列表 + 新建）。新建、编辑与复合告警在完整的告警窗口里做（消息中心太窄放不下表单）。
 */
export function AlertsTab() {
  const feed = useAlertFeed()
  const [calendar, setCalendar] = useState<CalendarDigest[]>([])
  useEffect(() => {
    let active = true
    void api.calendarReminders().then(result => { if (active) setCalendar(result.recent ?? []) }, () => {})
    return () => { active = false }
  }, [feed.calendar])
  const [editor, setEditor] = useState<EditorRequest | null>(null)
  const [version, setVersion] = useState(0)
  useEffect(() => {
    setAlertsViewing(true)
    return () => setAlertsViewing(false)
  }, [])
  const closeEditor = useCallback(() => { setEditor(null); setVersion((value) => value + 1) }, [])
  return <div className="grid gap-3 p-3" data-ux-block="alerts-tab">
    {calendar.length > 0 && <section className="panel grid gap-2 p-3 text-xs" aria-label="日历提醒">
      <div className="flex justify-between"><strong>日历提醒</strong><a href="#/news?tab=calendar">打开日历</a></div>
      {calendar.map((batch, index) => <details key={batch.at} open={index === 0}>
        <summary className="cursor-pointer">{batch.at.slice(5, 16).replace('T', ' ')} · {batch.lines.length} 项</summary>
        {batch.lines.map((line, i) => <div className="mt-1 break-words" key={i}>{line}</div>)}
      </details>)}
    </section>}
    <AlertManager key={version} compact onOpenEditor={setEditor} onClose={() => {}} recent={feed.recent} watchStatuses={Object.values(feed.watchStatuses)} />
    {editor && <ErrorBoundary resetKey="alert-dialog" onClose={closeEditor}>
      <AlertDialog onClose={closeEditor} startWithForm={!editor.section} editRule={editor.edit} initialSection={editor.section} recent={feed.recent} />
    </ErrorBoundary>}
  </div>
}

/**
 * createTarget：⌘K“设价格告警”预填的对象（v4 P13）；不传时是空白表单。
 * v5 W2：顶栏不再有单独的告警（闹钟）按钮，规则与触发记录在消息中心的“告警”标签。这个组件仍常驻在外壳上：
 * 维护告警推流（触发时弹提示、计未读），并承载 ⌘K 打开的新建告警窗口。导出名与 props 不变。
 */
export function AlertCenter({ createOpen, createTarget, onCreateClose }: { createOpen: boolean; createTarget?: AlertTarget; onCreateClose: () => void }) {
  const toast = useToast()
  // v7 N2：告警触发的提示可点进该证券的看盘页（加密进行情页）；系统通知开着时也走系统通知（与资讯同一个开关、同一套多标签页去重）。
  const sys = useSystemNotifier()
  // 外壳先把推送渠道状态读进共享缓存（首屏由 bootstrap 预置），打开设告警弹窗时提示立即出现，不会晚一拍。
  useNotifyStatus()
  const announce = (entry: PriceAlertLog, live: boolean) => {
    const href = alertTargetHref(entry.kind, entry.code, entry.id)
    toast.info(entry.message, href ? { action: { label: alertJumpLabel(entry.kind), onClick: () => { location.hash = href } }, durationMs: 8000 } : undefined)
    // 断线重连后补拉的旧触发只在站内提示，不弹系统通知。
    if (!live) return
    void sys.allowed().then((ok) => {
      if (ok) sys.show(alertNoticeContent(entry), `alert-${entry.id}`, () => { if (href) location.hash = href })
    })
  }
  const watchStatusEvents = useRef(new Set<string>())
  useEffect(() => {
    let active = true
    api.alertWatchStatuses().then((items) => {
      if (!active) return
      const snapshot = watchSnapshot(items, watchStatusEvents.current)
      updateAlertFeed((current) => ({ ...current, watchStatuses: mergeWatchSnapshot(snapshot, current.watchStatuses) }))
    }).catch(() => { /* SSE remains available when the snapshot cannot be read. */ })
    return () => { active = false }
  }, [])
  // P9-B1：告警流挂在全局单连接上，切页重建连接存在短暂空窗（alerts 无快照回放）。
  // 非首次（重新）连接后补拉监控状态与最近触发日志，补齐空窗内漏推的告警。
  const lastLogId = useRef(0)
  // 外发（机器人）最终没发出去的提示：连上时查一次，之后收到 notify_failed 再查。
  const checkPushFailures = usePushFailureNotice()
  const refillAlerts = (first: boolean) => {
    checkPushFailures()
    if (first) {
      if (lastLogId.current === 0) api.priceAlertLogs(1).then((items) => { lastLogId.current = Math.max(lastLogId.current, items[0]?.id ?? 0) }, () => {})
      return
    }
    api.alertWatchStatuses().then((items) => updateAlertFeed((current) => ({ ...current, watchStatuses: Object.fromEntries(items.map((item) => [item.topic, item])) })), () => {})
    const baseline = lastLogId.current
    api.priceAlertLogs(10).then((items) => {
      const missed = missedAlertLogs(items, baseline, lastLogId.current)
      if (missed.length === 0) return
      lastLogId.current = Math.max(lastLogId.current, ...missed.map((item) => item.id))
      updateAlertFeed((current) => ({ ...current, recent: missed[missed.length - 1], unread: alertsViewing ? 0 : current.unread + missed.length }))
      for (const entry of missed.slice(-3)) announce(entry, false)
    }, () => {})
  }
  useLiveStream<{ calendar_reminder: CalendarDigest; alert_triggered: PriceAlertLog; alert_watch_paused: AlertWatchStatus; alert_watch_resumed: AlertWatchStatus; notify_failed: unknown }>('alerts', {
    alert_triggered: (entry) => {
      lastLogId.current = Math.max(lastLogId.current, entry.id)
      updateAlertFeed((current) => ({ ...current, recent: entry, unread: bumpUnread(current) }))
      announce(entry, true)
    },
    calendar_reminder: (calendar) => {
      updateAlertFeed(current => ({ ...current, calendar, unread: bumpUnread(current) }))
      toast.info(`日历提醒 · ${calendar.lines.length} 项`, { action: { label: '查看日历', onClick: () => { location.hash = '#/news?tab=calendar' } } })
    },
    notify_failed: () => checkPushFailures(true),
    alert_watch_paused: (status) => {
      watchStatusEvents.current.add(status.topic)
      updateAlertFeed((current) => ({ ...current, watchStatuses: { ...current.watchStatuses, [status.topic]: status }, unread: bumpUnread(current) }))
      toast.error(status.message)
    },
    alert_watch_resumed: (status) => {
      watchStatusEvents.current.add(status.topic)
      updateAlertFeed((current) => {
        const next = { ...current.watchStatuses }
        delete next[status.topic]
        return { ...current, watchStatuses: next }
      })
    },
  }, async () => ({}), { onReconnect: ({ first }) => refillAlerts(first) })
  return createOpen
    ? <ErrorBoundary resetKey="alert-dialog" onClose={onCreateClose}><AlertDialog key={`new:${createTarget?.kind ?? ''}:${createTarget?.code ?? ''}`} target={createTarget} startWithForm onClose={onCreateClose} /></ErrorBoundary>
    : null
}

// ---------- v7-W7：看盘页点五档价位 → 打开设告警并预填这个价（方案 D5） ----------

/**
 * 受控的设告警弹窗：阈值预填为点中的价位，方向按它在现价之上还是之下（之上为“上穿或达到”）。
 * 只预填表单，保存仍走原来的接口与校验；关掉或保存后由调用方收起。
 */
export function PriceAlertDialog({ target, threshold, op, onClose, onSaved }: { target: AlertTarget; threshold: number; op: 'gte' | 'lte'; onClose: () => void; onSaved?: (alert: PriceAlert) => void }) {
  return <ErrorBoundary resetKey="alert-dialog" onClose={onClose}>
    <AlertDialog target={target} startWithForm prefillThreshold={threshold} prefillOp={op} onSaved={onSaved} onClose={onClose} />
  </ErrorBoundary>
}
