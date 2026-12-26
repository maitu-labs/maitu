// V8 首页“今日”的纯逻辑（可被 node --test 直接导入）：状态判定、数字格式、每个面板第一行的一句结论。
// 原则（方案第 4 节）：结论先行；不用 0 和“—”冒充数据；真实的 0 要配时间戳。
import { initVisible } from '../../initModel.ts'
import type { InitStatus } from '../../api/types'
import { bjDateTime } from '../../fmt.ts'
import { isPreOpenQuote } from '../../preOpenQuote.ts'
import { quoteChange, type QuoteChange } from '../../quoteChange.ts'
import type { DataBlocked, DayScore, HeatGroup, HomeAmountV4, HomeBreadth, HomeBundleItem, HomeMarket, MarketStatus, MyDay, MyDayProposal, MyDayQuote, MyDayReason, MyDayRow, MyDayRowV4, StrategyItem, Watchworthy } from '../../api/types'

export function showInitProgress(initializing: boolean, init?: InitStatus) {
  return initializing || initVisible(init) || (init?.state === 'idle' && init.needed)
}

export type TodayPhase = 'init' | 'pre' | 'live' | 'lunch' | 'post' | 'holiday'

/** 首页状态：初始化中优先；其余按顶栏市场状态（盘前 / 盘中 / 午休 / 盘后 / 休市）。 */
export function todayPhase(status: MarketStatus | null | undefined, initializing: boolean): TodayPhase {
  if (initializing) return 'init'
  switch (status?.phase) {
    case 'pre': case 'auction': case 'preopen': return 'pre'
    case 'open': case 'closing': return 'live'
    case 'lunch': return 'lunch'
    case 'closed': return 'post'
    case 'holiday': return 'holiday'
    default: return 'post'
  }
}

export const PHASE_TITLE: Record<TodayPhase, string> = {
  init: '首次初始化中', pre: '盘前', live: '盘中', lunch: '午间休市', post: '已收盘', holiday: '休市',
}

/**
 * 今日速览时段标签（v7 W1）：盘前到开盘这一段（盘前 / 集合竞价 / 即将开盘）直接用顶栏状态胶囊的说法，
 * 9:25–9:30 两处都写“即将开盘”，不一处“盘前”一处“即将开盘”；其余时段照旧。
 */
export function briefPhaseTitle(status: Pick<MarketStatus, 'label'> | null | undefined, phase: TodayPhase): string {
  if (!status) return '今日'
  if (phase === 'pre' && status.label) return status.label
  return PHASE_TITLE[phase]
}

export type Tone = 'up' | 'down' | 'flat'
export function toneOf(x: number | null | undefined): Tone {
  if (x == null || !Number.isFinite(x) || Math.abs(x) < 1e-9) return 'flat'
  return x > 0 ? 'up' : 'down'
}

/** 带符号的百分比（入参为小数）：+0.62%、−1.38%（用真正的减号）。 */
export function pctText(x: number | null | undefined, digits = 2): string {
  if (x == null || !Number.isFinite(x)) return ''
  const v = x * 100
  if (Math.abs(v) < 0.5 * 10 ** -digits) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${Math.abs(v).toFixed(digits)}%`
}

export function arrow(x: number | null | undefined): string {
  const t = toneOf(x)
  return t === 'up' ? '▲' : t === 'down' ? '▼' : '■'
}

/** 价格：≥1000 不保留千分位之外的冗余；ETF 等 <10 的保留 3 位。 */
export function priceText(x: number | null | undefined): string {
  if (x == null || !Number.isFinite(x) || x <= 0) return ''
  return x.toLocaleString('zh-CN', { minimumFractionDigits: x < 10 ? 3 : 2, maximumFractionDigits: x < 10 ? 3 : 2 })
}

/** 金额（元）→ “6,284 亿” / “1.21 万亿” / “3,412 元”。 */
export function moneyText(yuan: number | null | undefined): string {
  if (yuan == null || !Number.isFinite(yuan)) return ''
  const abs = Math.abs(yuan)
  const sign = yuan < 0 ? '−' : ''
  if (abs >= 1e12) return `${sign}${(abs / 1e12).toFixed(2)} 万亿`
  if (abs >= 1e8) return `${sign}${Math.round(abs / 1e8).toLocaleString('zh-CN')} 亿`
  if (abs >= 1e4) return `${sign}${(abs / 1e4).toFixed(abs >= 1e6 ? 0 : 1)} 万`
  return `${sign}${Math.round(abs).toLocaleString('zh-CN')} 元`
}

/** 带符号金额：+3,412 元 / −1.2 万。 */
export function signedMoney(yuan: number | null | undefined): string {
  if (yuan == null || !Number.isFinite(yuan)) return ''
  const s = moneyText(Math.abs(yuan))
  if (Math.abs(yuan) < 0.5) return '0 元'
  return `${yuan > 0 ? '+' : '−'}${s}`
}

export function countText(n: number): string {
  return n.toLocaleString('zh-CN')
}

/**
 * 成交额与上一交易日的对比：同一时刻优先；没有可比曲线时，收盘后（final）比上一交易日全天，盘中只给上一交易日全天
 * （不拿半天的成交和全天比放量缩量，也不编造“同时”）。上一交易日全天可能来自本地日线（部署后第一天还没有分钟曲线）。
 */
/**
 * v7 W1：扫描时刻落在开盘头 5 分钟（9:30–9:35，北京时间）。上一交易日的分钟成交曲线一分钟一点，这几分钟里“同一时刻”
 * 对不齐，比例是假的（12-21 09:30 指数带写“缩量 58.52%”）。asOf 是接口给的北京时间 RFC3339（带 +08:00）。
 * 后端今日速览用同一个窗口（insight_today.go 的 amountWarmup）。
 */
export function openingWarmup(asOf: string | null | undefined): boolean {
  const m = asOf ? /T(\d{2}):(\d{2})/.exec(asOf) : null
  if (!m) return false
  const minute = Number(m[1]) * 60 + Number(m[2])
  return minute >= 9 * 60 + 30 && minute < 9 * 60 + 35
}

export const OPENING_WARMUP_TEXT = '开盘统计中'
export const OPENING_WARMUP_TITLE = '开盘头 5 分钟（9:30–9:35）和上一交易日同一时刻对不齐，9:35 起再比放量缩量'

export function amountCompare(amount: HomeAmountV4 | null | undefined, asOf?: string): { text: string; tone: Tone } {
  if (!amount) return { text: '', tone: 'flat' }
  if (amount.comparable && openingWarmup(asOf)) return { text: OPENING_WARMUP_TEXT, tone: 'flat' }
  if (amount.comparable && amount.prevSame && amount.prevSame > 0) {
    const r = amount.today / amount.prevSame - 1
    return { text: `比上一交易日同时 ${r >= 0 ? '多' : '少'} ${Math.abs(r * 100).toFixed(2)}%`, tone: toneOf(r) }
  }
  if (amount.prevTotal && amount.prevTotal > 0) {
    if (amount.final && amount.today > 0) {
      const r = amount.today / amount.prevTotal - 1
      return { text: `比上一交易日全天 ${r >= 0 ? '多' : '少'} ${Math.abs(r * 100).toFixed(2)}%`, tone: toneOf(r) }
    }
    return { text: `上一交易日全天 ${moneyText(amount.prevTotal)}`, tone: 'flat' }
  }
  return { text: '', tone: 'flat' }
}

/** v9 L13-C：新装后上一交易日的全市场日线还没补齐时，成交额下面写这一句，不写放量缩量。 */
export const AMOUNT_FILLING_TEXT = '上一交易日补齐中'
export const AMOUNT_FILLING_TITLE = '本地还没有上一交易日的全市场日线，补齐后才和它比放量、缩量'

/** 炸板率 = 炸板 ÷（涨停 + 炸板）；没有触板的股票时为 null。 */
export function brokenRate(b: HomeBreadth): number | null {
  const touched = b.limitUp + b.broken
  return touched > 0 ? b.broken / touched : null
}

/** 市场一行带的一句结论：涨多跌少 / 跌多涨少 + 家数 + 成交额。 */
export function marketConclusion(m: HomeMarket | null | undefined): string {
  if (!m?.sufficient || !m.breadth) return ''
  const b = m.breadth
  const traded = b.up + b.down + b.flat
  if (traded === 0) return ''
  const upShare = b.up / traded
  const mood = upShare >= 0.7 ? '普涨' : upShare >= 0.55 ? '涨多跌少' : upShare <= 0.3 ? '普跌' : upShare <= 0.45 ? '跌多涨少' : '涨跌互现'
  const amt = m.amount ? `，沪深成交 ${moneyText(m.amount.today)}` : ''
  return `${mood}：涨 ${countText(b.up)} 家、跌 ${countText(b.down)} 家${amt}`
}

/** 涨跌榜面板的一句结论。 */
export function limitConclusion(b: HomeBreadth | null | undefined): string {
  if (!b) return ''
  const rate = brokenRate(b)
  return `涨停 ${countText(b.limitUp)} 家、跌停 ${countText(b.limitDown)} 家${rate == null ? '' : `，炸板率 ${Math.round(rate * 100)}%`}`
}

/** 行业热力的一句结论：领涨与走弱的行业（各最多 3 个）。 */
export function heatConclusion(groups: HeatGroup[] | null | undefined): { lead: string; lag: string } {
  const gs = (groups ?? []).filter((g) => Number.isFinite(g.pct))
  const ups = [...gs].filter((g) => g.pct > 0).sort((a, b) => b.pct - a.pct).slice(0, 3)
  const downs = [...gs].filter((g) => g.pct < 0).sort((a, b) => a.pct - b.pct).slice(0, 3)
  const fmt = (g: HeatGroup) => `${g.name} ${pctText(g.pct, 1)}`
  return { lead: ups.map(fmt).join('、'), lag: downs.map(fmt).join('、') }
}

export const REASON_TONE_CLASS: Record<string, string> = {
  up: 'tag-up', down: 'tag-down', warn: 'tag-warn', bad: 'tag-bad', info: 'tag-info', '': 'tag-muted',
}

/** 我的今天的一句结论。 */
export function myDayConclusion(d: MyDay | null | undefined, filter: 'all' | 'hold' | 'watch' = 'all'): string {
  if (!d) return ''
  const rows = filterRows(d.rows, filter)
  const mine = rows.length
  if ((d.counts.mine ?? 0) === 0) return '还没有自选和持仓。先从选股方案挑几只加进自选，或看看下面的“值得关注”。'
  const flagged = rows.filter(isFlagged)
  if (flagged.length === 0) {
    const hold = rows.filter((r) => r.group === 'hold').length
    const watch = mine - hold
    const parts = [watch ? `自选 ${watch} 只` : '', hold ? `持仓 ${hold} 只` : ''].filter(Boolean).join('、')
    return `${parts}今天都没有需要注意的情况。`
  }
  // 先说要紧的：严重度 3 的“需要马上看”，其次严重度 2 的“需要看”；其余算小变化，只报只数。
  const urgent = flagged.filter((r) => r.sev >= 3)
  const important = urgent.length ? urgent : flagged.filter((r) => r.sev >= 2)
  // 结论里每只只写最要紧的一条原因，并截短（资讯标题等细节在列表与悬停里）。
  const short = (t: string) => (t.length > 12 ? `${t.slice(0, 12)}…` : t)
  const detail = (rows: MyDayRow[]) => rows.slice(0, 2).map((r) => `${r.name || r.code} ${short(r.reasons[0]?.text ?? '')}`).join('；')
  if (!important.length) return `${flagged.length} 只有小变化（${detail(flagged)}），没有需要马上看的。`
  const head = `${important.length} 只${urgent.length ? '需要马上看' : '需要看'}（${detail(important)}）`
  const rest = flagged.length - important.length
  return rest > 0 ? `${head}；另有 ${rest} 只有小变化。` : `${head}。`
}

/** 今天“有情况”：后端的 flagged（零星大单异动不算），没有时按有无原因。 */
export function isFlagged(r: MyDayRow): boolean {
  return r.flagged ?? r.reasons.length > 0
}

export function filterRows(rows: MyDayRow[], filter: 'all' | 'hold' | 'watch'): MyDayRow[] {
  return filter === 'all' ? rows : rows.filter((r) => r.group === filter)
}

/**
 * “仓位 / 建议”一格（v7 W1，与持仓页 v6 同口径）：并排写实仓和沪深300 的建议仓位，不相减、不标颜色。
 * 建议仓位是沪深300 一个指数的规则结果，账户里还有个股和别的基金，两者相减得出的“低 n 个百分点”会被读成全账户的加仓指令。
 */
export function positionPair(stockWeight: number | null | undefined, suggested: number | null | undefined): { actual: string; advice: string; title: string } {
  const pct = (v: number) => `${Math.round(v * 100)}%`
  const has = (v: number | null | undefined): v is number => v != null && Number.isFinite(v)
  const actual = has(stockWeight) ? pct(stockWeight) : ''
  const advice = has(suggested) ? `沪深300 建议 ${pct(suggested)}` : ''
  const title = [
    actual && `实仓 ${actual}：模拟盘股票市值 ÷ 账户总资产`,
    advice && `${advice}：首页仓位规则对沪深300 一个指数给的仓位，不是整个账户的目标`,
  ].filter(Boolean).join('\n')
  return { actual, advice, title }
}

/** 把 SSE 推来的报价并入“我的今天”的行（只改价格与涨跌，原因等下一次重取）。 */
export function applyQuotes(d: MyDay, quotes: MyDayQuote[]): MyDay {
  if (!quotes.length) return d
  const by = new Map(quotes.map((q) => [`${q.kind}:${q.code}`, q]))
  let changed = false
  const rows = d.rows.map((r) => {
    const q = by.get(`${r.kind}:${r.code}`)
    if (!q) return r
    // 收盘报价可能晚几秒才到。同一交易日先认正式日线，再比较时间；换日后可重新使用实时价。
    const sameDay = !!q.time && q.time.slice(0, 10) === r.quoteTime?.slice(0, 10)
    if (sameDay && !!q.daily !== !!r.daily && !q.waiting) {
      if (r.daily) return r
    } else if (!q.quoteNote && q.time && r.quoteTime && q.time < r.quoteTime) return r
    // 只有服务端按模拟回放核对过的持仓推送才带 quoteNote（空串表示恢复正常）。
    if (r.group === 'hold' && q.quoteNote) {
      const value = q.close && r.qty ? r.qty * q.close : null
      if (q.quoteNote === r.quoteNote && value === r.value && q.time === r.quoteTime && !!q.daily === !!r.daily && !!q.waiting === !!r.waiting) return r
      changed = true
      return { ...r, price: null, preClose: null, pct: null, quoteNote: q.quoteNote, quoteTime: q.time, daily: q.daily, waiting: q.waiting, noTrade: false, value, dayPnL: null }
    }
    if (!(q.price > 0) || (r.quoteNote && r.quoteNote !== '待报价' && q.quoteNote === undefined) || (r.group === 'hold' && !(q.preClose > 0))) return r
    if (q.price === r.price && q.preClose === r.preClose && !!q.noTrade === !!r.noTrade && !!q.daily === !!r.daily &&
        (!q.time || (sameDay && isPreOpenQuote(q.time) === isPreOpenQuote(r.quoteTime ?? '')))) return r
    changed = true
    const pct = q.preClose > 0 ? q.price / q.preClose - 1 : r.pct
    const dayPnL = r.group === 'hold' && r.qty && q.preClose > 0 ? r.qty * (q.price - q.preClose) : r.dayPnL
    const value = r.group === 'hold' && r.qty ? r.qty * q.price : r.value
    return { ...r, quoteNote: undefined, daily: q.daily, waiting: false, price: q.price, preClose: q.preClose || r.preClose, pct, quoteTime: q.time || r.quoteTime, noTrade: q.noTrade, dayPnL, value }
  })
  if (!changed) return d
  const h = d.holdings
  if (!h?.count || h.pending) return { ...d, rows }
  // 跨日推送可能分批到。旧报价不进新一天的合计，等对应证券的推送补齐后再恢复。
  const latest = rows.reduce((day, r) => r.group === 'hold' && !r.quoteNote && r.quoteTime && r.quoteTime > day ? r.quoteTime.slice(0, 10) : day, '')
  for (const [i, r] of rows.entries()) {
    if (r.group !== 'hold' || r.quoteNote || !latest || (r.quoteTime && r.quoteTime >= latest)) continue
    rows[i] = { ...r, price: null, pct: null, preClose: null, dayPnL: null, value: null, waiting: true, daily: false, quoteNote: '待报价' }
  }
  const held = rows.filter(r => r.group === 'hold')
  const waiting = held.filter(r => r.waiting || r.value == null).length
  const cash = h.cash ?? (h.equity != null && h.value != null ? h.equity - h.value : null)
  const available = held.length === h.count && held.every(r => r.value != null)
  const value = available ? held.reduce((sum, r) => sum + (r.value ?? 0), 0) : null
  const eligible = held.filter(r => !r.quoteNote && r.dayPnL != null)
  const dayPnL = !waiting && available && eligible.length ? eligible.reduce((sum, r) => sum + (r.dayPnL ?? 0), 0) : null
  const prev = eligible.reduce((sum, r) => sum + (r.value ?? 0) - (r.dayPnL ?? 0), 0)
  const equity = cash != null && value != null ? cash + value : null
  return { ...d, rows, holdings: { ...h, available, value, dayPnL, waiting, cash, equity,
    note: waiting ? h.note : undefined, dayPnLPct: dayPnL != null && prev > 0 ? dayPnL / prev : null,
    stockWeight: equity && equity > 0 && value != null ? value / equity : null } }
}

/**
 * “我的”里的报价是哪一天的（YYYY-MM-DD）：持仓行（没有持仓时看全部行）里最新的报价日期。今天的，或行上没有报价时间时返回空。
 * 开盘前和休市日拿到的还是上一交易日的报价，持仓盈亏和涨跌都是那一天的，不能写成今天的。
 */
export function pastQuoteDay(rows: readonly Pick<MyDayRow, 'group' | 'quoteTime'>[], today: string): string {
  const held = rows.filter((r) => r.group === 'hold' && r.quoteTime)
  let day = ''
  for (const r of held.length ? held : rows) {
    const d = /^\d{4}-\d{2}-\d{2}/.exec(r.quoteTime ?? '')?.[0] ?? ''
    if (d > day) day = d
  }
  return day && today && day < today ? day : ''
}

/**
 * 持仓盈亏写“等待开盘”，不写 0 元、也不把昨天的写成今天的：看持仓里最新的一条报价，是集合竞价之前的空报价就算
 * （与后端今日速览的 holdQuotesWaiting 同一口径）。开盘前每只证券只取一次报价，9:10 前取过的那几只还是昨天的，所以不能要求全部是空报价。
 */
export function holdingsWaiting(rows: readonly Pick<MyDayRow, 'group' | 'quoteTime'>[]): boolean {
  let latest = ''
  for (const r of rows) if (r.group === 'hold' && r.quoteTime && r.quoteTime > latest) latest = r.quoteTime
  return isPreOpenQuote(latest)
}

/** 一行的涨跌（全站同一判断）。day：日期早于它的行留空，由 quoteChange 的 blankBefore 给（只有 9:10–9:15 新旧报价混在一起时才有）。 */
export function rowChange(row: Pick<MyDayRow, 'pct' | 'quoteTime' | 'noTrade'>, day: string): QuoteChange {
  return quoteChange({ changePct: row.pct, time: row.quoteTime, noTrade: row.noTrade }, day)
}

/** 这一行的报价还停在 day（同 rowChange）之前时，返回那一天（MM-DD）；否则为空。 */
export function staleDay(quoteTime: string | undefined, day: string): string {
  const d = (quoteTime ?? '').slice(0, 10)
  return day && d && d < day ? d.slice(5) : ''
}

/**
 * 原因标签的文字。涨跌停、大涨大跌、站上或跌破均线是按这一行的报价算的：报价还停在更早的日期时（stale，9:10–9:15 新旧报价混在一起），
 * 前面写上那一天，“跌停”才不会被当成今天的。公告、资讯等不按报价算，照原样。
 */
export function reasonText(r: Pick<MyDayReason, 'kind' | 'text'>, stale: string): string {
  return stale && (r.kind === 'move' || r.kind === 'ma') ? `${stale} ${r.text}` : r.text
}

/** 悬停里一条原因的完整写法：时间、文字、细节。异动的标签本来就写了时间和内容，这里只写带价格的原句，不说两遍。 */
export function reasonLine(r: Pick<MyDayReason, 'kind' | 'text' | 'detail' | 'time'>, stale: string): string {
  return [r.time, r.kind === 'unusual' && r.detail ? '' : reasonText(r, stale), r.detail].filter(Boolean).join(' ')
}

/** 一份提案怎么称呼：“估值档持仓 · 账户名”；有别的账户同名（或没有名字）时带上账户号。 */
export function proposalLabel(p: MyDayProposal, all: readonly MyDayProposal[]): string {
  const same = all.some((x) => x.accountId !== p.accountId && x.accountName === p.accountName)
  return `${p.strategy || '调仓'} · ${p.accountName || '模拟账户'}${same || !p.accountName ? ` #${p.accountId}` : ''}`
}

/** 待处理提案那一行，每份写明策略和账户；没有提案时为空，页面不留位置。 */
export function proposalTodoText(items: readonly MyDayProposal[] | null | undefined): { head: string; names: string; title: string } | null {
  if (!items?.length) return null
  return {
    head: `${items.length} 条提案待处理`,
    names: items.map((p) => proposalLabel(p, items)).join('、'),
    title: items.map((p) => `${proposalLabel(p, items)} · ${p.signalDate.slice(5)} 收盘后生成 · ${p.orders} 笔委托`).join('\n'),
  }
}

/** 首页在用的那条策略取到哪一步：missing 是接口答复没有对应的策略（404）；failed 时 item 还是上一次取到的。 */
export type HomeStrategyState = { status: 'loading' | 'ok' | 'missing' | 'failed'; item?: StrategyItem }

/**
 * 仓位建议下面写什么依据：只有策略版本和仓位用的参数版本相同才放在一起，免得别处换了首页策略后拿旧依据配新仓位（或反过来）。
 * 不同版或读不到时写明，retry 表示要接着取；没有对应的策略时留空。
 */
export function adviceBasis(paramsVersion: string | undefined, s: HomeStrategyState): { item?: StrategyItem; note: string; retry: boolean } {
  if (!paramsVersion || s.status === 'loading' || s.status === 'missing') return { note: '', retry: false }
  const retry = s.status === 'failed'
  if (s.item?.specVersion === paramsVersion) return { item: s.item, note: '', retry }
  if (retry) return { note: '这条规则的回测暂时读不到，稍后自动再取', retry }
  return { note: '首页策略刚换过，仓位和依据还没对上，正在重新取', retry: true }
}

/** 值得关注的战绩一句话：“方案回测年化超额 +4.1%（2014–2026，148 次调仓）”。 */
export function watchTrackText(item: Watchworthy['items'][number]): string {
  const t = item.track
  const span = t.from && t.to ? `${t.from.slice(0, 4)}–${t.to.slice(0, 4)}` : ''
  const live = t.liveExcess != null ? `；上线以来入选股 20 日平均超额 ${pctText(t.liveExcess, 1)}（${t.liveN} 次）` : ''
  return `方案回测年化超额 ${pctText(t.excessCAGR, 1)}${span ? `（${span}，${t.rebalances} 次调仓）` : ''}${live}`
}

/** 时间戳（RFC3339 或 “YYYY-MM-DD HH:MM:SS”）→ “10:42:15”；跨日时带日期。带时区的 RFC3339（…Z / …+08:00）先换算成北京时间，不带时区的视为北京时间原样取。 */
export function clockText(at: string | null | undefined, today?: string): string {
  if (!at) return ''
  const zoned = /(?:Z|[+-]\d{2}:?\d{2})$/i.test(at) ? bjDateTime(at) : '—'
  const m = /(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2}(?::\d{2})?)/.exec(zoned !== '—' ? zoned : at)
  if (!m) return ''
  return today && m[1] !== today ? `${m[1].slice(5)} ${m[2].slice(0, 5)}` : m[2]
}

/** “暂不给出”卡片的“怎么补”：写明最近一次为什么失败、点“补齐”立即重试、否则什么时候自动重试（不用含糊的“时好时坏”）。 */
export function blockedRemedy(blocked: DataBlocked | undefined, now: Date = new Date()): string {
  const parts: string[] = []
  // 白话错误常以“稍后会自动重试”结尾，后面已写明何时重试，去掉免得说两遍
  const cause = blocked?.cause?.replace(/[，,。]?\s*稍后会?自动重试[。.]?$/, '')
  if (cause) parts.push(`最近一次失败：${cause}`)
  const at = blocked?.retryAt ? new Date(blocked.retryAt) : null
  const when = at && Number.isFinite(at.getTime()) && at.getTime() > now.getTime()
    ? `${at.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: 'Asia/Shanghai' })} 自动重试`
    : '每个交易日 17:30 收盘同步时自动重试'
  parts.push(`点“${blocked?.fix.label ?? '补齐'}”立即重试，否则${when}`)
  return parts.join('；')
}

/**
 * 今日温度还算不出来（常见于收盘后、中证或东财当天数据还没发布）时，显示上一交易日的温度并注明日期和原因，
 * 不只写“暂时算不出”。上一交易日也没有温度时返回 null，由调用方显示原因。
 */
// ---- v4 P8 ----

/** 首页“今日一句话”的解读类型（后端 internal/web/insight_today.go）。 */
export const TODAY_BRIEF_KIND = 'today_brief'

/** 重启后的首轮扫描可能失败，此时没有新快照时间，仍要刷新摘要。 */
export function briefScanKey(market?: HomeMarket | null): string {
  if (!market) return ''
  if (market.sufficient && !market.restored) return market.asOf ?? ''
  return market.scanning ? 'scanning' : market.scanFailed ? 'failed' : 'waiting'
}

/** bundle 里一项的数据：失败或缺失时 undefined（调用方对这一项回落单独请求）。 */
export function bundleData<T>(item: HomeBundleItem<T> | undefined): T | undefined {
  return item && !item.error && item.data !== undefined && item.data !== null ? item.data : undefined
}

/** 温度四个维度（与估值页“温度计四维”同序）。 */
export const TEMPERATURE_DIMS = ['交投热度', '两融杠杆', '市场广度', '指数趋势'] as const

/**
 * 温度算出来了但有启用的维度缺数（常见于空库初期还没有全市场日线、算不出广度）时，返回缺的维度名，
 * 首页注明“按三维计算（缺市场广度）”，不让人以为四维都在。温度没算出来或四维齐全时返回空数组。
 */
export function temperatureMissingDims(d: DayScore | undefined, weights: readonly number[] | undefined): string[] {
  if (!d || d.tS == null || !Number.isFinite(d.tS)) return []
  return (d.t ?? []).flatMap((v, i) => ((weights?.[i] ?? 0) > 0 && (v == null || !Number.isFinite(v)) ? [TEMPERATURE_DIMS[i]] : []))
}

/** “按三维计算（缺市场广度）”；不缺时为空串。 */
export function temperatureDimsNote(missing: string[]): string {
  if (!missing.length) return ''
  const used = TEMPERATURE_DIMS.length - missing.length
  const n = ['零', '一', '二', '三', '四'][used] ?? String(used)
  return `按${n}维计算（缺${missing.join('、')}）`
}

/** “我的今天”一行的原因句（后端规则合成）；没有时为空，只显示原因标签。 */
export function rowSummary(row: MyDayRowV4): string {
  return row.summary?.trim() ?? ''
}

// ---- v5 W6：今日页三栏（方案 6.1）----

/** “我的”栏的标签：异动（今天有情况的）｜持仓｜全部。 */
export type MyDayTab = 'flagged' | 'hold' | 'all'

/** 与行上显示的涨跌同口径。没有成交、报价待核等占位金额不参与排序。 */
export function holdingImpact(row: MyDayRow, blankDay: string): number | null {
  if (row.group !== 'hold' || row.quoteNote || row.dayPnL == null || !Number.isFinite(row.dayPnL)) return null
  return rowChange(row, blankDay).state === 'value' ? row.dayPnL : null
}

const holdingKey = (r: MyDayRow) => r.kind + ':' + r.code

/** 仅在点按时记名次，不保留旧行情。 */
export function impactOrder(rows: MyDayRow[], blankDay: string): Map<string, number> {
  const ranked = rows.filter((r) => r.group === 'hold').map((r) => ({ key: holdingKey(r), amount: holdingImpact(r, blankDay) }))
  const weight = (n: number | null) => n == null ? -1 : Math.abs(n)
  ranked.sort((a, b) => weight(b.amount) - weight(a.amount))
  return new Map(ranked.map(({ key }, i) => [key, i]))
}

/** 有情况的排前面（接口已按严重度排好，这里只做稳定分组）。 */
function flaggedFirst(rows: MyDayRow[]): MyDayRow[] {
  return [...rows.filter(isFlagged), ...rows.filter((r) => !isFlagged(r))]
}

/**
 * 某个标签下显示哪些行：
 * - 异动：只显示触发重点提醒的；其余的只计数，展开后接在后面；
 * - 持仓：全部持仓，有情况的在前；
 * - 全部：自选和持仓全部，有情况的在前。
 */
export function myDayTabRows(rows: MyDayRow[], tab: MyDayTab, showQuiet = false, order?: ReadonlyMap<string, number>): { rows: MyDayRow[]; quiet: number } {
  if (tab === 'hold') {
    const held = rows.filter((r) => r.group === 'hold')
    if (!order) return { rows: flaggedFirst(held), quiet: 0 }
    const rank = (r: MyDayRow) => order.get(holdingKey(r)) ?? order.size
    return { rows: held.sort((a, b) => rank(a) - rank(b)), quiet: 0 }
  }
  if (tab === 'all') return { rows: flaggedFirst(rows), quiet: 0 }
  const flagged = rows.filter(isFlagged)
  const quiet = rows.filter((r) => !isFlagged(r))
  return { rows: showQuiet ? [...flagged, ...quiet] : flagged, quiet: quiet.length }
}

/** 三个标签上的数字（异动 N、持仓 N、全部 N）。 */
export function myDayTabCounts(rows: MyDayRow[]): Record<MyDayTab, number> {
  return { flagged: rows.filter(isFlagged).length, hold: rows.filter((r) => r.group === 'hold').length, all: rows.length }
}

/** 默认标签：今天有情况就看“异动”，一只都没有时看“全部”。 */
export function defaultMyDayTab(rows: MyDayRow[]): MyDayTab {
  return rows.some(isFlagged) ? 'flagged' : 'all'
}

export type WeekEvent = { key: string; code: string; kind: MyDayRow['kind']; name: string; text: string; detail: string; date: string; sev: number; tone: string }

const addDays = (day: string, n: number): string => {
  const t = Date.parse(`${day}T00:00:00Z`)
  return Number.isFinite(t) ? new Date(t + n * 86400_000).toISOString().slice(0, 10) : ''
}

/**
 * 事件原因的日期（接口写成“今天 / 明天 / 12-20 + 事件名”）→ YYYY-MM-DD，只用来排序；跨年时 MM-DD 小于今天的算明年。
 * 认不出时返回空串（排在最后）。
 */
export function eventDate(text: string, today: string): string {
  const when = text.trim().split(/\s+/)[0] ?? ''
  if (!/^\d{4}-\d{2}-\d{2}$/.test(today)) return ''
  if (when === '今天') return today
  if (when === '明天') return addDays(today, 1)
  if (!/^\d{2}-\d{2}$/.test(when)) return ''
  const year = Number(today.slice(0, 4))
  return `${when < today.slice(5) ? year + 1 : year}-${when}`
}

/**
 * 本周与我相关的事件：直接取“我的今天”接口里的事件原因（后端已按今天起 7 天、解禁 / 回购 / 业绩预告等筛好），
 * 不另发请求；按日期排序，同一只股票同一句只留一条。
 */
export function weekEvents(rows: MyDayRow[], today: string): WeekEvent[] {
  const seen = new Set<string>()
  const out: WeekEvent[] = []
  for (const r of rows) {
    for (const reason of r.reasons) {
      if (reason.kind !== 'event') continue
      const key = `${r.kind}:${r.code}|${reason.text}`
      if (seen.has(key)) continue
      seen.add(key)
      out.push({ key, code: r.code, kind: r.kind, name: r.name, text: reason.text, detail: reason.detail ?? '', date: eventDate(reason.text, today), sev: reason.sev, tone: reason.tone })
    }
  }
  return out.sort((a, b) => (a.date || '9999').localeCompare(b.date || '9999') || b.sev - a.sev)
}

export type WatchGroup = { preset: string; label: string; items: Watchworthy['items'] }

/** 值得关注按方案分组（每个方案只放一个战绩徽章，行里只留名称、代码、涨跌）；保持接口给的先后顺序。 */
export function watchGroups(items: Watchworthy['items'] | null | undefined): WatchGroup[] {
  const groups = new Map<string, WatchGroup>()
  for (const it of items ?? []) {
    let g = groups.get(it.preset)
    if (!g) { g = { preset: it.preset, label: it.presetLabel, items: [] }; groups.set(it.preset, g) }
    g.items.push(it)
  }
  return [...groups.values()]
}

/** 值得关注一个方案的紧凑战绩：“超额 +4.1% · 上线 +1.2%（12 次）”；悬停看完整的 watchTrackText。 */
export function watchTrackShort(item: Watchworthy['items'][number]): string {
  const t = item.track
  const live = t.liveExcess != null ? ` · 上线 ${pctText(t.liveExcess, 1)}（${t.liveN} 次）` : ''
  return `超额 ${pctText(t.excessCAGR, 1)}${live}`
}

export type TodoTabKey = 'news' | 'watch' | 'limit' | 'brief'
export type TodoTab = { key: TodoTabKey; label: string }

/**
 * 右栏“该做什么”的标签：重要资讯 ｜ 值得关注 ｜ 涨停连板（装了专题数据插件且同步好时；否则是盘中异动）；
 * 收盘后（已收盘、休市）再加“今日复盘”。异动模块在设置里关掉时不出第三个标签。
 */
export function todoTabs({ situations, unusual, phase }: { situations: boolean; unusual: boolean; phase: TodayPhase }): TodoTab[] {
  const tabs: TodoTab[] = [{ key: 'news', label: '重要资讯' }, { key: 'watch', label: '值得关注' }]
  if (unusual) tabs.push({ key: 'limit', label: situations ? '涨停连板' : '盘中异动' })
  if (phase === 'post' || phase === 'holiday') tabs.push({ key: 'brief', label: '今日复盘' })
  return tabs
}

/** 隔夜美股一行的悬停：每个分组的代码与涨跌（整行只有一个链接，逐个看在美股页）。 */
export function overnightTitle(groups: { label: string; items: { code: string; name: string; pct: number }[] }[]): string {
  return groups.map((g) => `${g.label}：${g.items.map((it) => `${it.name || it.code} ${pctText(it.pct / 100)}`).join('、')}`).join('\n')
}

/**
 * v5 W6：指数带“沪深成交额”下面的一行（短形式，键 值）：“放量 +8.61%”“缩量 −3.12%”（两位小数，与今日速览一致）；完整的比较口径放在悬停里（amountCompare 的原句）。
 * 只有上一交易日全天、还不能比时写“12-21 全天 1.10 万亿”（写日期，不写“昨”：周一的上一交易日是周五）；什么都没有时为空。
 * v7 W1：asOf（扫描时刻）落在 9:30–9:35 时写“开盘统计中”，不写百分比。
 */
export function amountCompareShort(amount: HomeAmountV4 | null | undefined, asOf?: string): { text: string; title: string; tone: Tone } {
  const full = amountCompare(amount, asOf)
  if (!full.text && amount?.prevFilling) return { text: AMOUNT_FILLING_TEXT, title: AMOUNT_FILLING_TITLE, tone: 'flat' }
  if (!full.text || !amount) return { text: '', title: '', tone: 'flat' }
  if (full.text === OPENING_WARMUP_TEXT) return { text: OPENING_WARMUP_TEXT, title: OPENING_WARMUP_TITLE, tone: 'flat' }
  const base = amount.comparable && amount.prevSame && amount.prevSame > 0 ? amount.prevSame : amount.final && amount.prevTotal ? amount.prevTotal : 0
  if (base > 0) {
    const r = amount.today / base - 1
    // 两位小数：与今日速览（事实包百分比统一两位）同一写法，同一屏不会出现“−0.4%”和“0.35%”。
    return { text: `${r >= 0 ? '放量' : '缩量'} ${pctText(r, 2)}`, title: full.text, tone: full.tone }
  }
  return { text: `${amount.prevDay ? amount.prevDay.slice(5) : '上一交易日'} 全天 ${moneyText(amount.prevTotal)}`, title: full.text, tone: 'flat' }
}

/**
 * v9 L13-A（v7 终审 P2-2）：成交额格右上角写的时刻。数据不是今天的（盘前、休市日看到的是上一交易日全天）时写“12-21 全天”，
 * 不写扫描时刻——凌晨扫的那一轮写“01:05”会像今天已经成交了 1.36 万亿。
 */
export function amountWhen(amount: HomeAmountV4 | null | undefined, asOf: string | undefined, today: string): string {
  if (amount?.dataDay && today && amount.dataDay !== today) return `${amount.dataDay.slice(5)} 全天`
  return clockText(asOf, today)
}

/**
 * v9 L13-A（v7 终审 P2-3）：今日速览和旁边的格子是否说反了——放量 / 缩量相反，或涨多跌少 / 跌多涨少相反。
 * 速览里的方向取它引用的事实（标签见 insight_today.go 的 tbSameChg、tbFullChg、tbUp、tbDown），格子按 market。
 */
export function briefConflicts(facts: readonly { label: string; value: number }[] | null | undefined, market: Pick<HomeMarket, 'amount' | 'breadth' | 'asOf'> | null | undefined): boolean {
  if (!facts?.length || !market) return false
  const value = (label: string) => facts.find((f) => f.label === label)?.value
  const said = value('成交额较上一交易日同一时刻') ?? value('成交额较上一交易日全天')
  const cell = amountCompareShort(market.amount, market.asOf).tone
  if (said != null && Math.abs(said) >= 0.005 && cell !== 'flat' && toneOf(said) !== cell) return true
  const up = value('上涨家数')
  const down = value('下跌家数')
  const b = market.breadth
  return up != null && down != null && !!b && (up - down) * (b.up - b.down) < 0
}

/** 速览的数据时刻：“2026-12-22 10:08” → “10:08”，不是今天的写“12-21 15:05”。 */
export function briefClock(asOf: string | null | undefined, today: string): string {
  const m = /^(\d{4}-\d{2}-\d{2}) (\d{2}:\d{2})/.exec(String(asOf ?? ''))
  if (!m) return ''
  return today && m[1] !== today ? `${m[1].slice(5)} ${m[2]}` : m[2]
}

/** 涨跌榜折叠行的标题（键 值）：“涨停 68 · 跌停 7 · 炸板率 18%”。 */
export function limitBrief(b: HomeBreadth | null | undefined): string {
  if (!b) return ''
  const rate = brokenRate(b)
  return `涨停 ${countText(b.limitUp)} · 跌停 ${countText(b.limitDown)}${rate == null ? '' : ` · 炸板率 ${Math.round(rate * 100)}%`}`
}
