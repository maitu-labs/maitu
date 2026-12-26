// 云图。

// ---- v4 P4 / P6：云图（GET /api/market/cloud、/api/market/cloud/sector）----
/** 个股数组，列含义见 fields：[代码, 名称, 涨跌(小数，停牌 null), 现价, 成交额(元), 总市值(元|null), 流通市值(元|null), 振幅(小数|null)]。 */
export type CloudStockRow = (string | number | null)[]
export type CloudNode = {
  code: string; name: string; pct: number; est: boolean; amount: number; size: number; count: number
  up: number; flat: number; down: number; halted: number
  children?: CloudNode[]; stocks?: CloudStockRow[]
}
export type CloudScopeKey = 'all' | 'sh' | 'sz' | 'hs300' | 'a500' | 'cyb' | 'kcb' | 'bj' | 'mine'
export type CloudSizeKey = 'mv' | 'float' | 'amount'
export type CloudScopeView = {
  key: CloudScopeKey; name: string; indexCode?: string; available: boolean; reason?: string
  count: number; pct: number; source?: string; updatedAt?: string
}
export type CloudAmountCompare = { basis: string; today: number; comparable: boolean; prevDay?: string; prevTotal?: number; prevSame?: number; delta?: number; prevSource?: 'daily'; final?: boolean; prevFilling?: boolean }
export type CloudSummary = {
  count: number; up: number; flat: number; down: number; halted: number; amount: number; pct: number; noSize: number
  amountCompare?: CloudAmountCompare
}
export type MarketCloud = {
  scope: CloudScopeKey; size: CloudSizeKey; fields: string[]; groups: CloudNode[]; scanning: boolean; fix: string
  available: boolean; reason?: string; asOf?: string; day?: string; /** 行情所属的交易日：休市日、开盘前是上一交易日。 */ quoteDay?: string; phase?: 'trading' | 'closed' | 'offhours'
  boardsLive?: boolean; l1Live?: boolean; capsDay?: string; capsFilling?: boolean; stale?: boolean; staleReason?: string; note?: string
  restored?: boolean; snapshotLabel?: string; scanFailed?: boolean
  scopes?: CloudScopeView[]; summary?: CloudSummary; counts?: { l1: number; l2: number; stocks: number }
  /** v4 P18：简称带交易所临时前缀（XD 等）的股票在加前缀之前的简称（code → 简称），只含记得的。 */
  plainNames?: Record<string, string>
  /** v9 L13-C：缺行业分类（fix=sync.boards）时的同步进度；enabled=false 表示这台实例不同步板块。 */
  boards?: BoardsProgress
}
export type BoardsProgress = { enabled: boolean; running: boolean; ready: boolean; done?: number; total?: number; etaSec?: number; retryAt?: string }
export type MarketCloudSector = {
  code: string; name: string; level: number; fields: string[]; stocks: CloudStockRow[]
  /** 与 stocks 对齐：当天每分钟一点，相对昨收的万分比整数，缺口为 null。 */
  spark: (number | null)[][]
  parent?: { code: string; name: string }
  available: boolean; reason?: string; pct?: number; est?: boolean
  up?: number; down?: number; flat?: number; halted?: number; amount?: number; count?: number
  minutes?: { day: string; slots: number; unit: string; live: boolean }; asOf?: string; day?: string
  plainNames?: Record<string, string>
}
/** v4 P6：云图浮窗的迷你日 K（最近 n 根，本地日线库，不复权）。 */
export type CloudKline = {
  code: string; name: string; needsRefresh: boolean; source: string
  dates: string[]; close: number[]
  /** 没有扩展数据时不返回这几列。 */
  open?: (number | null)[]; high?: (number | null)[]; low?: (number | null)[]; volume?: (number | null)[]
}
