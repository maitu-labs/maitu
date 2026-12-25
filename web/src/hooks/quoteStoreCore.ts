// V10：行情快照存储（与 React 无关，便于 node --test）。
// 全站共享一份：看盘页自选列表、报价头、五档都从这里按代码读取；一只证券的快照更新只通知订阅了它的组件。
// 推流开了 delta=1：每个连接上第一帧带 full:true 的全量，之后只带变化的字段（另总带 kind/code/seq/recvAt/feed）。
// 没开引擎时服务端仍推完整的 stock_quote；断线兜底的 REST /quote 也是完整快照。三种都在这里合并。

export type QuoteFeed = 'live' | 'backup' | 'slow' | 'closed' | 'suspect'
export type QuoteLevel = { price: number; vol: number }

/** 合并后的快照。字段与服务端 quote.Quote 一致，另记浏览器收到的时间 arrivedAt。 */
export type QuoteSnap = {
  kind: string
  code: string
  name: string
  price: number
  preClose: number
  open: number
  high: number
  low: number
  change: number
  changePct: number
  volume: number // 股
  amount: number // 元
  date: string
  time: string // 北京时间 YYYY-MM-DD HH:MM:SS
  exchangeTime?: boolean // 仅源时间解析成功为真，旧后端未提供时不用于定锚。
  trading: boolean
  /** 报价待核：各源价格都偏离本地收盘过大（疑似单位错误），这笔不带价格。 */
  suspect: boolean
  /** 停牌：价格是昨收、没有成交，页面写“停牌”，不写“交易中”和 0.00%。 */
  halted: boolean
  source: string
  bids: QuoteLevel[]
  asks: QuoteLevel[]
  recvAt: number // 服务端收到快照的 Unix 毫秒；旧链路没有时用 arrivedAt
  feed: QuoteFeed | ''
  seq: number
  arrivedAt: number
}

export const quoteKey = (kind: string, code: string): string => `${kind}:${code}`

const NUM_FIELDS = ['price', 'preClose', 'open', 'high', 'low', 'change', 'changePct', 'volume', 'amount', 'recvAt', 'seq'] as const
const STR_FIELDS = ['kind', 'code', 'name', 'date', 'time', 'source', 'feed'] as const

function levels(raw: unknown): QuoteLevel[] | undefined {
  if (raw === undefined) return undefined
  if (!Array.isArray(raw)) return []
  return raw.flatMap((x) => {
    const level = x as { price?: unknown; vol?: unknown }
    return typeof level?.price === 'number' && typeof level?.vol === 'number' ? [{ price: level.price, vol: level.vol }] : []
  })
}

/** 从一条消息里挑出认识的字段（防御服务端多给或少给字段）。 */
function pick(msg: Record<string, unknown>): Partial<QuoteSnap> {
  const out: Record<string, unknown> = {}
  for (const k of NUM_FIELDS) if (typeof msg[k] === 'number' && Number.isFinite(msg[k])) out[k] = msg[k]
  for (const k of STR_FIELDS) if (typeof msg[k] === 'string') out[k] = msg[k]
  if (typeof msg.exchangeTime === 'boolean') out.exchangeTime = msg.exchangeTime
  if (typeof msg.trading === 'boolean') out.trading = msg.trading
  if (typeof msg.suspect === 'boolean') out.suspect = msg.suspect
  if (typeof msg.halted === 'boolean') out.halted = msg.halted
  const bids = levels(msg.bids)
  const asks = levels(msg.asks)
  if (bids) out.bids = bids
  if (asks) out.asks = asks
  return out as Partial<QuoteSnap>
}

const EMPTY: Omit<QuoteSnap, 'kind' | 'code' | 'arrivedAt'> = {
  name: '', price: 0, preClose: 0, open: 0, high: 0, low: 0, change: 0, changePct: 0, volume: 0, amount: 0,
  date: '', time: '', trading: false, suspect: false, halted: false, source: '', bids: [], asks: [], recvAt: 0, feed: '', seq: 0,
}

/**
 * 消息是不是完整快照：delta 的首帧带 full:true；stock_quote 与 REST 没有 full 字段但带全部行情字段。
 * delta 为 true（增量推送的 quote 事件）时只认 full:true：增量帧里价格与昨收同时变化时字段也“看起来齐全”，
 * 若按全量处理会丢掉 trading / source（v7 H1：指数盘中误显示“已收盘 · 最后快照 09:33:04”）。
 */
export function isFullQuote(msg: Record<string, unknown>, delta = false): boolean {
  if (msg.full === true) return true
  if (delta || 'full' in msg) return false
  return typeof msg.price === 'number' && typeof msg.preClose === 'number' && typeof msg.time === 'string' && typeof msg.kind === 'string'
}

/**
 * 把一条消息合并进已有快照。返回新快照；消息无效或需要基底但没有基底时返回 prev（引用不变 = 没变化）。
 * - 增量帧（非全量）在没有基底时丢弃，等下一帧全量（连接重建时服务端会补首帧）；
 * - 增量帧 seq 落后于已有快照时丢弃（同一连接内有序，正常不会发生）；
 * - 全量帧（重连首帧、REST 兜底）若比已有快照旧（seq 更小且收到时间不更新）也丢弃，避免兜底请求回来晚了把新价覆盖回去。
 */
export function mergeQuote(prev: QuoteSnap | undefined, msg: Record<string, unknown>, arrivedAt: number, delta = false): QuoteSnap | undefined {
  const fields = pick(msg)
  if (!fields.kind || !fields.code) return prev
  const full = isFullQuote(msg, delta)
  // 同一笔（同 seq、同收到时间）重复到达：列表与焦点两个订阅共用一个主题时会各收到一次，只合并一次
  if (prev && prev.seq > 0 && fields.seq === prev.seq && (fields.recvAt ?? prev.recvAt) === prev.recvAt) return prev
  if (!full) {
    if (!prev) return prev
    if (fields.seq !== undefined && prev.seq > 0 && fields.seq < prev.seq) return prev
    return { ...prev, ...fields, arrivedAt }
  }
  if (prev && prev.seq > 0 && fields.seq !== undefined && fields.seq > 0 && fields.seq < prev.seq && (fields.recvAt ?? 0) <= prev.recvAt) return prev
  if (prev && prev.recvAt > 0 && fields.recvAt !== undefined && fields.recvAt < prev.recvAt && (fields.seq ?? 0) <= prev.seq) return prev
  const base: QuoteSnap = { ...EMPTY, kind: fields.kind, code: fields.code, arrivedAt, ...fields }
  if (!base.recvAt) base.recvAt = arrivedAt
  return base
}

export type QuoteStore = {
  get(key: string): QuoteSnap | undefined
  /** 订阅某只证券的变化；返回退订函数。 */
  subscribe(key: string, listener: () => void): () => void
  /** 合并一条推流或 REST 消息；有变化时通知该证券的订阅者并返回 true。delta 表示增量推送的 quote 事件。 */
  apply(msg: unknown, arrivedAt: number, delta?: boolean): boolean
  /** 订阅任意证券的变化（自选列表闪烁等批量场景）。 */
  subscribeAll(listener: (key: string) => void): () => void
}

export function createQuoteStore(): QuoteStore {
  const snaps = new Map<string, QuoteSnap>()
  const listeners = new Map<string, Set<() => void>>()
  const all = new Set<(key: string) => void>()
  return {
    get: (key) => snaps.get(key),
    subscribe(key, listener) {
      let set = listeners.get(key)
      if (!set) listeners.set(key, (set = new Set()))
      set.add(listener)
      return () => {
        set.delete(listener)
        if (set.size === 0) listeners.delete(key)
      }
    },
    subscribeAll(listener) {
      all.add(listener)
      return () => { all.delete(listener) }
    },
    apply(raw, arrivedAt, delta = false) {
      if (!raw || typeof raw !== 'object') return false
      const msg = raw as Record<string, unknown>
      if (typeof msg.kind !== 'string' || typeof msg.code !== 'string') return false
      const key = quoteKey(msg.kind, msg.code)
      const prev = snaps.get(key)
      const next = mergeQuote(prev, msg, arrivedAt, delta)
      if (!next || next === prev) return false
      snaps.set(key, next)
      for (const fn of [...(listeners.get(key) ?? [])]) fn()
      for (const fn of [...all]) fn(key)
      return true
    },
  }
}
