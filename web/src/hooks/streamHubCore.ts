// P9-B1：全局 SSE 单连接多路复用总线的纯逻辑（不依赖 DOM，便于 node --test）。
// 所有订阅者的主题按引用计数合并为 1 条 EventSource(/api/stream?mux=1&topics=...)；
// 服务端 mux 模式把每条事件包装为 { topic, data }，这里按 topic 精确路由给订阅者。

export type StreamStatus = 'idle' | 'connecting' | 'connected' | 'reconnecting' | 'offline'
export type StreamHandler = (data: unknown, topic: string) => void
export type StreamSource = {
  addEventListener(type: string, listener: (message: { data: string; target?: unknown }) => void): void
  close(): void
  onopen: ((event?: unknown) => void) | null
  onerror: ((event?: unknown) => void) | null
}
export type StreamHubEnv = {
  createEventSource: ((url: string) => StreamSource | null) | null
  setTimeout: (fn: () => void, ms: number) => unknown
  clearTimeout: (id: unknown) => void
  isHidden?: () => boolean
  debounceMs?: number
  /**
   * v4 P1：在已建立的连接内改订阅（POST /api/stream/topics）。返回 true 表示服务端已换成新主题集合；
   * false 或异常时退回断开重连。不提供（或服务端没发 hello）时总是重连。
   */
  updateTopics?: (id: string, topics: string[]) => Promise<boolean>
}
export type StreamSubscription = {
  topics: string | string[]
  handlers?: Record<string, StreamHandler>
  onReconnect?: (info: { first: boolean }) => void
  onResume?: (info: { connected: boolean }) => void
  /**
   * v7-W7：推流名额不够时谁先留下（大的先留；同级先订阅的先留）。默认 0：⌘K、告警弹窗这类叠在页面上的全局组件。
   * 看盘页的焦点证券与自选列表给更高的值（STREAM_PRIORITY）。
   */
  priority?: number
}
export type StreamHub = {
  subscribe(subscription: StreamSubscription): () => void
  handleVisibility(): void
  getStatus(): StreamStatus
  subscribeStatus(listener: (status: StreamStatus) => void): () => void
  debug(): { topics: string[]; refs: Record<string, number>; opens: number; failures: number; subscribers: number; connections: number; updates: number; dropped: string[] }
  reset(): void
  /** v7-W7：因为超出单连接名额而没有订阅的主题（排序后）。 */
  getDropped(): string[]
  /** 这些主题里有没有因为超出名额而没订上的。 */
  isDropped(topics: string | string[]): boolean
  /** 名额截断的结果变化时回调。 */
  subscribeBudget(listener: () => void): () => void
  /**
   * v7 N3：连接状态的只读统计（顶栏状态点的悬停用）：当前状态从什么时候开始（毫秒），按主题类别（topic 冒号前那段，
   * 如 news、alerts、quote）记最近一次收到事件的时间，以及连续失败次数。只读，不影响连接。
   */
  stats(): StreamStats
}
/** downSince：从什么时候开始没连着（离开“已连接”的时刻，含重连中与离线）；已连接时为 0。 */
export type StreamStats = { status: StreamStatus; since: number; downSince: number; lastAt: Record<string, number>; failures: number }
type Subscriber = {
  topics: Set<string>
  /** 调用方给的顺序（去重、不排序）：名额不够时按这个顺序留前面的，看盘页列表留的是排在前面的那些行。 */
  order: string[]
  priority: number
  seq: number
  handlers: Record<string, StreamHandler>
  onReconnect?: (info: { first: boolean }) => void
  onResume?: (info: { connected: boolean }) => void
  opened: boolean
}

export const DEFAULT_DEBOUNCE_MS: number = 80
export const OFFLINE_AFTER_FAILURES: number = 3
export const BACKOFF_BASE_MS: number = 1000
export const BACKOFF_MAX_MS: number = 30000
/** v4 P1：连上后等 hello 的最长时间；超过仍没有（旧服务端）就按旧办法重连改订阅。 */
export const HELLO_WAIT_MS: number = 1000

/**
 * v7-W7：服务端单条推流连接的行情名额（internal/web/stream.go 的 maxEngineQuoteKeys / maxEngineFocusKeys）。
 * 超了服务端拒绝整次订阅，同一连接上的资讯、告警一起断；所以前端合并订阅时先按优先级截断，不发出会被拒的订阅。
 */
export const MAX_QUOTE_KEYS: number = 80
export const MAX_FOCUS_KEYS: number = 4

/** 订阅优先级（大的先留）。默认 0 是叠在页面上的全局组件（⌘K、告警弹窗），名额不够时先丢。 */
export const STREAM_PRIORITY = { global: 0, list: 20, focus: 30 } as const

const ENGINE_TOPIC = /^(quote|bar|minute|tick):(stock|fund|index):([^:,]+)/

/** 行情引擎主题 → 证券（kind:code）与是否焦点（分时、K 线、逐笔）；不是引擎主题（资讯、加密、美股）返回 null。 */
export function engineTopicKey(topic: string): { key: string; focus: boolean } | null {
  const m = ENGINE_TOPIC.exec(topic)
  return m ? { key: `${m[2]}:${m[3]}`, focus: m[1] !== 'quote' } : null
}

/**
 * 按名额截断：groups 已按优先级从高到低排好，每组的主题按调用方顺序。服务端按证券（kind:code）计数，
 * 一只焦点证券的 quote / bar / minute / tick 只算一只；焦点证券另有 MAX_FOCUS_KEYS 的上限。非引擎主题不受限。
 * 只管行情引擎的名额（服务端开了行情引擎时的 maxEngineQuoteKeys / maxEngineFocusKeys）。没开引擎时走旧的逐只轮询链路，
 * 服务端另有“最多 16 个 A 股行情主题”（maxQuoteTopics）和“最多 64 个动态主题”的上限，这里不按它们截断。
 */
export function budgetTopics(groups: readonly (readonly string[])[], maxKeys: number = MAX_QUOTE_KEYS, maxFocus: number = MAX_FOCUS_KEYS): { topics: string[]; dropped: string[] } {
  const keys = new Set<string>(), focus = new Set<string>(), kept = new Set<string>(), dropped = new Set<string>()
  for (const group of groups) {
    for (const topic of group) {
      if (kept.has(topic) || dropped.has(topic)) continue
      const parsed = engineTopicKey(topic)
      if (parsed) {
        if (!keys.has(parsed.key) && keys.size >= maxKeys) { dropped.add(topic); continue }
        if (parsed.focus && !focus.has(parsed.key) && focus.size >= maxFocus) { dropped.add(topic); continue }
        keys.add(parsed.key)
        if (parsed.focus) focus.add(parsed.key)
      }
      kept.add(topic)
    }
  }
  return { topics: [...kept].sort(), dropped: [...dropped].sort() }
}

/** 去重、去空，保持调用方顺序。 */
function orderedTopics(input: string | string[] | null | undefined): string[] {
  const list: unknown[] = Array.isArray(input) ? input : typeof input === 'string' ? input.split(',') : []
  return [...new Set(list.map(topic => String(topic).trim()).filter(Boolean))]
}

/** 把字符串（可逗号分隔）或数组规整为去重、排序、非空的主题列表。 */
export function normalizeTopics(input: string | string[] | null | undefined): string[] {
  const list: unknown[] = Array.isArray(input) ? input : typeof input === 'string' ? input.split(',') : []
  return [...new Set(list.map(topic => String(topic).trim()).filter(Boolean))].sort()
}

/**
 * 合并后的推流地址；mux=1 让服务端为每条事件附带来源主题。
 * V10：delta=1 让行情快照只推变化的字段（事件名 quote，每个连接第一帧带 full:true），由 quoteStore 合并。
 */
export function buildStreamURL(topics: string | string[]): string {
  return `/api/stream?mux=1&delta=1&topics=${encodeURIComponent(normalizeTopics(topics).join(','))}`
}

/** 第 attempt 次失败后的重连等待（指数退避，封顶 BACKOFF_MAX_MS）。 */
export function nextBackoff(attempt: number, base: number = BACKOFF_BASE_MS, max: number = BACKOFF_MAX_MS): number {
  return Math.min(base * 2 ** Math.max(0, attempt), max)
}

/** v7 N3：事件的主题类别（统计用）：topic 冒号前那段（quote:stock:600519 → quote）；旧格式没有 topic 时用事件名。 */
export function topicFamily(topic: string, type: string): string {
  return (topic || type).split(':')[0] || type
}

/** 连续失败次数到达阈值视为离线（降级轮询），之前为重连中。 */
export function statusAfterFailure(failures: number): StreamStatus {
  return failures >= OFFLINE_AFTER_FAILURES ? 'offline' : 'reconnecting'
}

/** 解析 mux 事件；兼容无包装的旧格式（topic 为空字符串）。 */
export function parseEnvelope(raw: string): { topic: string; data: unknown } {
  const value = JSON.parse(raw)
  if (value && typeof value === 'object' && typeof value.topic === 'string' && 'data' in value) return { topic: value.topic, data: value.data }
  return { topic: '', data: value }
}

/**
 * createStreamHub 创建总线实例。env：
 * - createEventSource(url) => { addEventListener, close, onopen, onerror } | null（null 表示环境不支持，直接离线）
 * - setTimeout / clearTimeout
 * - isHidden() 当前标签页是否在后台
 * - debounceMs 订阅集合变化后重建连接的防抖
 */
export function createStreamHub(env: StreamHubEnv): StreamHub {
  const debounceMs = env.debounceMs ?? DEFAULT_DEBOUNCE_MS
  const subscribers = new Set<Subscriber>()
  const refs = new Map<string, number>() // topic -> 引用计数
  const statusListeners = new Set<(status: StreamStatus) => void>()
  let status: StreamStatus = 'idle'
  let statusSince = Date.now()
  let downSince = 0
  const lastAt: Record<string, number> = {}
  let source: StreamSource | null = null
  let sourceKey = ''
  let listened = new Set<string>()
  let rebuildTimer: unknown = null
  let retryTimer: unknown = null
  let failures = 0
  let opens = 0
  let connId = '' // 当前连接的 id（服务端 hello 帧给出）；为空表示只能重连改订阅
  let updating = false
  let updates = 0
  let sourceOpen = false // 当前连接已收到响应头（onopen）
  let awaitingHello = false // 已连上、还在等 hello：期间的订阅变化先不重连
  let subSeq = 0
  let dropped: string[] = []
  let droppedSet = new Set<string>()
  const budgetListeners = new Set<() => void>()

  // v7-W7：要订阅的主题 = 按优先级（同级先订阅的先）截断到名额以内。连接建立和连接内改订阅都用它，
  // 所以发给服务端的永远是不超名额的集合；截断结果只随订阅变化，key 稳定。
  const plan = () => {
    const ordered = [...subscribers].sort((a, b) => b.priority - a.priority || a.seq - b.seq)
    return budgetTopics(ordered.map(sub => sub.order))
  }
  const desiredKey = () => plan().topics.join(',')
  const refreshBudget = () => {
    const next = plan().dropped
    if (next.join(',') === dropped.join(',')) return
    dropped = next
    droppedSet = new Set(next)
    for (const listener of [...budgetListeners]) { try { listener() } catch { /* ignore */ } }
  }

  const setStatus = (next: StreamStatus) => {
    if (status === next) return
    if (next === 'connected') downSince = 0
    else if (status === 'connected' || downSince === 0) downSince = Date.now()
    status = next
    statusSince = Date.now()
    for (const listener of [...statusListeners]) listener(next)
  }

  const dispatch = (type: string, raw: string) => {
    let envelope: { topic: string; data: unknown }
    try { envelope = parseEnvelope(raw) } catch { return }
    lastAt[topicFamily(envelope.topic, type)] = Date.now()
    for (const sub of [...subscribers]) {
      if (!subscribers.has(sub)) continue
      if (envelope.topic && !sub.topics.has(envelope.topic)) continue
      const handler = sub.handlers[type]
      if (typeof handler !== 'function') continue
      try { handler(envelope.data, envelope.topic) } catch { /* 单个订阅者异常不影响其他订阅者 */ }
    }
  }

  const listen = (type: string) => {
    if (!source || listened.has(type)) return
    listened.add(type)
    source.addEventListener(type, message => {
      if (message?.target !== undefined && message.target !== source) return
      dispatch(type, message.data)
    })
  }

  const closeSource = () => {
    if (source) {
      source.onopen = null
      source.onerror = null
      source.close()
    }
    source = null
    listened = new Set()
    connId = ''
    sourceOpen = false
    awaitingHello = false
  }

  // v4 P1：连接内改订阅。成功后只给新加入的订阅者回调 onReconnect({ first: true })，已在线的订阅者不受影响（不必补拉）；
  // 失败（旧服务端、连接已断、主题无效）退回断开重连。进行中再有变化，完成后按最新的主题集合再改一次。
  const updateInPlace = async (key: string) => {
    const es = source
    const id = connId
    updating = true
    let ok = false
    try { ok = await env.updateTopics!(id, key.split(',')) } catch { ok = false }
    updating = false
    if (source !== es) return // 期间连接已重建
    if (!ok) { open(); return }
    updates += 1
    sourceKey = key
    for (const sub of [...subscribers]) {
      if (!subscribers.has(sub) || sub.opened) continue
      sub.opened = true
      try { sub.onReconnect?.({ first: true }) } catch { /* ignore */ }
    }
    if (desiredKey() !== sourceKey) scheduleRebuild()
  }

  const clearRetry = () => {
    if (retryTimer !== null) env.clearTimeout(retryTimer)
    retryTimer = null
  }

  const open = () => {
    clearRetry()
    closeSource()
    const key = desiredKey()
    sourceKey = key
    if (!key) { failures = 0; setStatus('idle'); return }
    const es = env.createEventSource ? env.createEventSource(buildStreamURL(key)) : null
    if (!es) { setStatus('offline'); return }
    source = es
    setStatus(failures > 0 ? statusAfterFailure(failures) : 'connecting')
    for (const sub of subscribers) for (const type of Object.keys(sub.handlers)) listen(type)
    // 服务端在 mux 连接建立后推一次 hello（连接 id），之后可以用 updateTopics 在连接内改订阅。
    es.addEventListener('hello', message => {
      if (source !== es || (message?.target !== undefined && message.target !== es)) return
      try {
        const id = (parseEnvelope(message.data).data as { id?: unknown } | null)?.id
        if (typeof id === 'string' && id) connId = id
      } catch { /* 无效的 hello 当作不支持，照旧重连 */ }
      awaitingHello = false
      if (desiredKey() !== sourceKey) scheduleRebuild() // 建连到 hello 之间订阅变了
    })
    es.onopen = () => {
      if (source !== es) return
      failures = 0
      opens += 1
      sourceOpen = true
      setStatus('connected')
      // 连上后最多等 HELLO_WAIT_MS 的 hello；等不到（旧服务端）且订阅已变，就按旧办法重连。
      if (env.updateTopics && !connId) {
        awaitingHello = true
        env.setTimeout(() => {
          if (source !== es || !awaitingHello) return
          awaitingHello = false
          if (desiredKey() !== sourceKey) scheduleRebuild()
        }, HELLO_WAIT_MS)
      }
      for (const sub of [...subscribers]) {
        if (!subscribers.has(sub)) continue
        const first = !sub.opened
        sub.opened = true
        try { sub.onReconnect?.({ first }) } catch { /* ignore */ }
      }
    }
    es.onerror = () => {
      if (source !== es) return
      // 手动关闭并按指数退避重连，不依赖 EventSource 原生重连（429/401 时原生会直接放弃或形成风暴）。
      closeSource()
      const delay = nextBackoff(failures)
      failures += 1
      setStatus(statusAfterFailure(failures))
      retryTimer = env.setTimeout(() => { retryTimer = null; open() }, delay)
    }
  }

  const scheduleRebuild = () => {
    if (rebuildTimer !== null) env.clearTimeout(rebuildTimer)
    rebuildTimer = env.setTimeout(() => {
      rebuildTimer = null
      if (updating) return // 改订阅完成后会按最新集合再检查
      const key = desiredKey()
      if (key === sourceKey && (source || retryTimer !== null)) return // 主题集合没变（如切页瞬间退订又订阅）
      if (key && source && env.updateTopics) {
        // 连接还在建立（例如 HTTP/1.1 下排队）或刚连上还没收到 hello：先不重连，连上并收到 hello 后再在连接内改。
        if (!sourceOpen || awaitingHello) return
        if (status === 'connected' && connId) { void updateInPlace(key); return }
      }
      open()
    }, debounceMs)
  }

  return {
    /**
     * 订阅一组主题。handlers 以事件名为键：(data, topic) => void。
     * onReconnect({ first }) 在每次连接（含因订阅集合变化而重建）成功后回调，供增量补拉；
     * onResume({ connected }) 在标签页切回前台时回调。返回退订函数。
     */
    subscribe({ topics, handlers = {}, onReconnect, onResume, priority = 0 }: StreamSubscription) {
      const order = orderedTopics(topics)
      const list = [...order].sort()
      const sub: Subscriber = { topics: new Set(list), order, priority, seq: ++subSeq, handlers, onReconnect, onResume, opened: false }
      subscribers.add(sub)
      refreshBudget()
      let changed = false
      for (const topic of list) {
        const count = refs.get(topic) ?? 0
        refs.set(topic, count + 1)
        if (count === 0) changed = true
      }
      for (const type of Object.keys(handlers)) listen(type)
      if (changed || (!source && retryTimer === null)) scheduleRebuild()
      else {
        if (status === 'connected') {
          // 加入一条已在线的连接：立即视为首次连接成功。
          sub.opened = true
          try { onReconnect?.({ first: true }) } catch { /* ignore */ }
        }
        // 名额已满时，新来的高优先级订阅可能挤掉别人的主题（主题集合没变、截断结果变了）。
        if (dropped.length && desiredKey() !== sourceKey) scheduleRebuild()
      }
      let active = true
      return () => {
        if (!active) return
        active = false
        subscribers.delete(sub)
        refreshBudget()
        let removed = false
        for (const topic of list) {
          const count = (refs.get(topic) ?? 0) - 1
          if (count <= 0) { refs.delete(topic); removed = true } else refs.set(topic, count)
        }
        // 退订可能让之前被截掉的主题补上名额：截断结果变了也要改订阅。
        if (removed || desiredKey() !== sourceKey) scheduleRebuild()
      }
    },
    /** 标签页可见性变化：切回前台且未连接时立即重连（重置退避），并通知订阅者补拉校验。 */
    handleVisibility() {
      if (env.isHidden?.()) return
      if (status !== 'connected' && desiredKey() && retryTimer !== null) {
        failures = Math.min(failures, OFFLINE_AFTER_FAILURES - 1)
        open()
      }
      const connected = status === 'connected'
      for (const sub of [...subscribers]) {
        try { sub.onResume?.({ connected }) } catch { /* ignore */ }
      }
    },
    getStatus: () => status,
    stats: () => ({ status, since: statusSince, downSince, lastAt: { ...lastAt }, failures }),
    subscribeStatus(listener: (status: StreamStatus) => void) {
      statusListeners.add(listener)
      return () => { statusListeners.delete(listener) }
    },
    /** 调试/测试用：当前连接合并的主题、引用计数与累计打开次数。 */
    debug: () => ({ topics: source && sourceKey ? sourceKey.split(',') : [], refs: Object.fromEntries(refs), opens, failures, subscribers: subscribers.size, connections: source ? 1 : 0, updates, dropped: [...dropped] }),
    getDropped: () => dropped,
    isDropped(topics: string | string[]) {
      if (!droppedSet.size) return false
      return orderedTopics(topics).some(topic => droppedSet.has(topic))
    },
    subscribeBudget(listener: () => void) {
      budgetListeners.add(listener)
      return () => { budgetListeners.delete(listener) }
    },
    /** 关闭连接并清空全部订阅（测试与卸载用）。 */
    reset() {
      if (rebuildTimer !== null) env.clearTimeout(rebuildTimer)
      rebuildTimer = null
      clearRetry()
      closeSource()
      sourceKey = ''
      subscribers.clear()
      refs.clear()
      refreshBudget()
      failures = 0
      updates = 0
      setStatus('idle')
    },
  }
}
