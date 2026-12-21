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
