// v7 W4（方案 5.5）：选股页盘中化的纯函数——默认列、交易时段判定、当前页订阅哪些证券。node --test 见 liveModel.test.mjs。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法，不引 React 与浏览器对象；storage 读写可注入）。

/**
 * 默认列（1440 宽不横滚）：自选、名称 / 代码、现价、今日涨跌（非交易时段换成收盘价）、总市值、PE(TTM)、5 年 PE 分位、行业、
 * 近 20 日、相对 MA200、操作。下面这些列默认隐藏，在“列显示”里勾选加回，选择记在本地。
 */
export const SCREENER_DEFAULT_HIDDEN: readonly string[] = [
  'pb', 'pbPct', 'industryPePct', 'roe', 'divYieldTtm', 'profitYoY', 'debtRatio', 'ret60', 'amount',
]

/** v7 起选股表的列偏好换一个键：旧键（screener）下多数人存的是“全部显示”，沿用就收不窄。 */
export const SCREENER_TABLE_KEY = 'screener-v7'
const LEGACY_TABLE_KEY = 'screener'

type GetItem = (key: string) => string | null
type SetItem = (key: string, value: string) => void

function readList(getItem: GetItem, key: string): string[] | null {
  try {
    const v = JSON.parse(getItem(key) || 'null')
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : null
  } catch {
    return null
  }
}

/**
 * 第一次用 v7 的表格时写入默认隐藏列（DataTable 读 `${key}:hidden`）；旧版里自己隐藏过的列一并带上。
 * 已经有 v7 偏好（用户勾选过）时不动。返回写入的隐藏列，没写时返回 null。
 */
export function seedScreenerHidden(getItem: GetItem, setItem: SetItem): string[] | null {
  try {
    if (getItem(`${SCREENER_TABLE_KEY}:hidden`) !== null) return null
    const legacy = readList(getItem, `${LEGACY_TABLE_KEY}:hidden`) ?? []
    const hidden = [...new Set([...SCREENER_DEFAULT_HIDDEN, ...legacy])]
    setItem(`${SCREENER_TABLE_KEY}:hidden`, JSON.stringify(hidden))
    return hidden
  } catch {
    return null
  }
}

/** 与 api 的 MarketStatus.phase 一致。 */
export type MarketPhase = 'holiday' | 'pre' | 'auction' | 'preopen' | 'open' | 'lunch' | 'closing' | 'closed'

/** 交易时段：集合竞价起到收盘竞价止（午间休市仍是当天的盘中价）。盘前、收盘后、休市日都不算。 */
const LIVE_PHASES: ReadonlySet<MarketPhase> = new Set<MarketPhase>(['auction', 'preopen', 'open', 'lunch', 'closing'])

/** 选股表要不要显示“现价、今日涨跌”：交易日的交易时段，且看的是最新截面（回看历史某一天时不显示）。 */
export function showLiveColumns(status: { tradingDay: boolean; phase: MarketPhase } | null | undefined, historical: boolean): boolean {
  return !historical && !!status && status.tradingDay && LIVE_PHASES.has(status.phase)
}

/**
 * 价格列的口径（v9 L13-A）：live 交易时段“现价、今日涨跌”；close 交易日收盘后到零点，“收盘价（今天）、今日涨跌”——
 * 当天日线入库前后都有今日涨跌；其余（盘前、休市日、历史截面）为空，只有截面日的收盘价一列。
 */
export type PriceMode = 'live' | 'close' | ''
export function priceMode(status: { tradingDay: boolean; phase: MarketPhase } | null | undefined, historical: boolean): PriceMode {
  if (showLiveColumns(status, historical)) return 'live'
  return !historical && !!status && status.tradingDay && status.phase === 'closed' ? 'close' : ''
}

/**
 * 截面实际是哪一天：按多数行自己的日线日期。接口的 asOf 是全库最新一天，收盘后极速同步先写进自选、持仓那几只时它就变成今天，
 * 其余几千只还是上一个交易日的收盘；停牌股的日期更早，是少数。没有行时用 asOf。
 */
export function sectionDay(rows: readonly { date?: string }[], asOf: string | undefined): string | undefined {
  const n = new Map<string, number>()
  for (const r of rows) if (r.date) n.set(r.date, (n.get(r.date) ?? 0) + 1)
  let best = asOf
  let most = 0
  for (const [date, count] of n) if (count > most || (count === most && date > (best ?? ''))) { best = date; most = count }
  return best
}

/** 收盘后这一行还没有当天日线（没同步到，或停牌）：价格取收盘报价，不把更早的收盘价写成今天的。 */
export function rowNeedsQuote(mode: PriceMode, rowDate: string | undefined, today: string): boolean {
  return mode === 'close' && !!rowDate && !!today && rowDate < today
}

/** 收盘后、当天日线还没同步时，表头写明两个日期：“筛选条件按 12-21 收盘，价格为 12-22 收盘 15:00”；同步后同一天，不用写。 */
export function closeBasisText(asOf: string | undefined, today: string): string {
  if (!asOf || asOf >= today) return ''
  return `筛选条件按 ${asOf.slice(5)} 收盘，价格为 ${today.slice(5)} 收盘 15:00`
}

/** 收盘后快照的日期不是今天：停牌（与持仓页同一规则），不把更早的价和涨跌写成今天的。 */
export function haltedToday(snapDate: string | undefined, today: string): boolean {
  return !!snapDate && !!today && snapDate !== today
}

/**
 * 当前页订阅推流的上限：行情引擎单连接 80 只（看盘页自选另占 70，不同时挂载）；没开引擎时服务端旧链路只收 16 个行情主题，
 * 超了整条推流连接（含资讯、告警）都会被拒，所以没开引擎或读不到状态时只订 12 只。
 */
export function liveFeedCap(engineEnabled: boolean): number {
  return engineEnabled ? 25 : 12
}

/** 当前页里要订阅的证券（只有个股和场内基金有快照；去重，按页内顺序取前 cap 只）。 */
export function liveFeedItems(rows: readonly { kind: string; code: string }[], cap: number): { kind: string; code: string }[] {
  const seen = new Set<string>()
  const out: { kind: string; code: string }[] = []
  for (const r of rows) {
    if (out.length >= cap) break
    if ((r.kind !== 'stock' && r.kind !== 'fund') || !/^\d{6}$/.test(r.code)) continue
    const k = `${r.kind}:${r.code}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push({ kind: r.kind, code: r.code })
  }
  return out
}

/** 非交易时段的价格列名：“收盘价（12-18）”，日期取截面日；没有截面日时只写“收盘价”。 */
export function closeColumnLabel(asOf: string | undefined): string {
  const m = /^\d{4}-(\d{2})-(\d{2})/.exec(asOf ?? '')
  return m ? `收盘价（${m[1]}-${m[2]}）` : '收盘价'
}

/** 交易时段结果表头旁常驻的口径：“筛选条件按 12-18 收盘，现价为实时”。 */
export function liveBasisText(asOf: string | undefined): string {
  const m = /^\d{4}-(\d{2})-(\d{2})/.exec(asOf ?? '')
  return `筛选条件按${m ? ` ${m[1]}-${m[2]} ` : '上一交易日'}收盘，现价为实时`
}

/** 用了价格或当日涨跌条件时的口径：“价格、涨跌按 14:32 的价筛，其余按 12-22 收盘”。priceAt 为 YYYY-MM-DD HH:MM:SS。 */
export function pricedBasisText(asOf: string | undefined, priceAt: string): string {
  const m = /^\d{4}-(\d{2})-(\d{2})/.exec(asOf ?? '')
  return `价格、涨跌按 ${priceAt.slice(11, 16)} 的价筛，其余按${m ? ` ${m[1]}-${m[2]} ` : '上一交易日'}收盘`
}

// ---- v7 W4 评审修改（Fable #144）----

/**
 * 推流断开时现价停在哪一刻（原则 23：盘中数字写明是哪一刻的）。status 取 useStreamStatus：
 * reconnecting（重连中）与 offline（连续失败、降级）算中断；connecting 是进页第一次连接（还没有价，格子写“取价中”），不算中断，
 * 免得每次进页都闪一下“推送中断”。at 是这一页快照里最新的行情时间（hh:mm:ss），没有快照时为空。
 */
export function liveFeedState(status: string, times: readonly (string | undefined)[]): { stalled: boolean; at: string } {
  const stalled = status === 'reconnecting' || status === 'offline'
  let latest = ''
  for (const t of times) if (t && t > latest) latest = t
  const m = /(\d{2}:\d{2}:\d{2})/.exec(latest)
  return { stalled, at: stalled && m ? m[1] : '' }
}

/** 表头口径后面接的中断提示：“推送中断，价格停在 10:41:07”；没有快照时只写“推送中断”。 */
export function stalledText(state: { stalled: boolean; at: string }): string {
  if (!state.stalled) return ''
  return state.at ? `推送中断，价格停在 ${state.at}` : '推送中断，正在重连'
}

/** 订阅后多久还没有快照就写“无报价”（停牌、长期无成交）。 */
export const NO_QUOTE_AFTER_MS = 8000

/** 条件字段 → 默认隐藏的指标列。 */
const CONDITION_COLUMNS: readonly [string, string][] = [
  ['pbMin', 'pb'], ['pbMax', 'pb'], ['pbPctMax', 'pbPct'], ['industryPePctMax', 'industryPePct'],
  ['divYieldMin', 'divYieldTtm'], ['roeMin', 'roe'], ['profitYoYMin', 'profitYoY'], ['debtRatioMax', 'debtRatio'], ['amtMin', 'amount'], ['amtMax', 'amount'],
]

/** 带出的指标列上限：默认 11 列加 2 列在 1440 宽仍不横滚（评审实测）。 */
export const NEEDED_COLUMNS_MAX = 2

/**
 * 当前方案或条件用到、但默认隐藏的指标列（排序列优先，其次按条件顺序），最多 max 列。
 * 例如“高股息、走势稳”带出股息率，“股价低于净资产”带出 PB，“赚钱多、增长快”带出净利润同比与 ROE。
 */
export function neededColumns(f: Partial<Record<string, unknown>> & { sort?: string }, max = NEEDED_COLUMNS_MAX): string[] {
  const out: string[] = []
  const add = (key: string) => { if (SCREENER_DEFAULT_HIDDEN.includes(key) && !out.includes(key)) out.push(key) }
  if (f.sort) add(f.sort)
  for (const [field, key] of CONDITION_COLUMNS) {
    const v = f[field]
    if (typeof v === 'string' ? v.trim() !== '' : v != null && v !== false) add(key)
  }
  return out.slice(0, Math.max(0, max))
}

/** 带出的列在表格里用的键：和普通列分开记显示偏好（默认隐藏的列被条件带出来时照样显示；用户在“列显示”里关掉它也记得住）。 */
export const NEEDED_PREFIX = 'need:'
export const neededKey = (key: string) => `${NEEDED_PREFIX}${key}`
export const plainKey = (key: string) => (key.startsWith(NEEDED_PREFIX) ? key.slice(NEEDED_PREFIX.length) : key)

// 手机先看名称和排序值。列显示偏好仍留给宽表，临时带出的指标沿用其实际列键。
export function narrowScreenerColumns<C extends { key: string }>(columns: C[], sort: string) {
  const priority = ['code', sort, 'watch']
  const rank = (key: string) => {
    const i = priority.indexOf(plainKey(key))
    return i < 0 ? priority.length : i
  }
  return columns.map((col) => rank(col.key) < 2 ? { ...col, alwaysVisible: true } : col)
    .sort((a, b) => rank(a.key) - rank(b.key))
}
