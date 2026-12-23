// v4 P1：外壳首屏数据一次取齐（GET /api/bootstrap，后端 internal/web/bootstrap.go）。
//
// index.html 的 boot 脚本在入口分块下载之前就发出 bootstrap 请求（window.__MT_BOOTSTRAP__），这里接管它的结果，
// 按每一项的 path 预置到请求层：顶栏、通知中心、告警中心等组件照常调用 api.xxx()，命中预置数据时直接返回、不发请求；
// bootstrap 还在路上时，被覆盖的 GET 先等它（最多 PRIME_WAIT_MS），没覆盖或失败的项照常单独请求。
// 预置数据只在 PRIME_TTL_MS 内有效，任何写操作（非 GET）、登录或退出都会清空，避免拿到旧数据。
// 本文件不依赖 DOM，便于 node --test（bootstrap.test.mjs）。

export type BootstrapItem = { path?: string; data?: unknown; error?: string; status?: number }
export type BootstrapAuth = { initialized: boolean; authenticated: boolean; setupTokenRequired?: boolean }
export type BootstrapPayload = { at: string; since: number; auth: BootstrapAuth; items: Record<string, BootstrapItem> }

/** 预置数据的有效期：外壳与页面首屏组件都在这段时间内挂载；之后的轮询照常请求。 */
export const PRIME_TTL_MS = 5_000
/** bootstrap 还没回来时，被覆盖的请求最多等多久（超过就照常单独请求）。 */
export const PRIME_WAIT_MS = 5_000
/** 铃铛“上次看过”的时间（newsStore 与 index.html 的 boot 脚本共用；首次使用按最近 2 小时算）。 */
export const BELL_SEEN_KEY = 'mt-news-bell-seen-at'
export const BELL_DEFAULT_WINDOW_MS = 2 * 60 * 60 * 1000

/**
 * bootstrap 覆盖的接口（规范化后的 path，与后端 bootstrapSources 一致）。bootstrap 在途时只有这些请求等它；
 * news/counts 的 since 因浏览器而异，按路径前缀匹配。
 */
export const BOOTSTRAP_COVERED: string[] = [
  '/api/auth/status',
  '/api/modules',
  '/api/market/status',
  '/api/jobs/current',
  '/api/data/health',
  '/api/news?category=mine&collapse=cluster&limit=20&minImportance=1&unread=1',
  '/api/news?category=all&collapse=cluster&limit=50&minImportance=2&unread=1',
  '/api/alerts/watch-status',
  '/api/alerts/logs?limit=1',
  '/api/pm',
  '/api/us/status',
  '/api/notify/failures',
  '/api/notify/status',
]
const COVERED_PREFIXES = ['/api/news/counts']

/** 规范化 GET 地址：查询参数按键名排序，顺序不同的同一请求得到同一个键。 */
export function canonicalPath(path: string): string {
  const at = path.indexOf('?')
  if (at < 0) return path
  const params = [...new URLSearchParams(path.slice(at + 1))].sort(([a, av], [b, bv]) => (a < b ? -1 : a > b ? 1 : av < bv ? -1 : av > bv ? 1 : 0))
  const query = new URLSearchParams(params).toString()
  return query ? `${path.slice(0, at)}?${query}` : path.slice(0, at)
}

function covered(key: string): boolean {
  if (BOOTSTRAP_COVERED.includes(key)) return true
  const pathname = key.split('?')[0]
  return COVERED_PREFIXES.includes(pathname)
}

export type PrimerEnv = {
  now(): number
  setTimeout(fn: () => void, ms: number): unknown
  clearTimeout(id: unknown): void
}

export type Primed = { data: unknown }

export type BootstrapPrimer = {
  /** 接管一次 bootstrap 请求；结果到达后预置。返回同一个 Promise（失败时为 null）。 */
  adopt(promise: Promise<BootstrapPayload | null>): Promise<BootstrapPayload | null>
  /** 取预置数据：命中返回 { data }；bootstrap 在途且覆盖该地址时返回等待它的 Promise；否则 undefined（照常请求）。 */
  take(path: string): Primed | Promise<Primed | undefined> | undefined
  /** 清空预置数据（写操作、登录、退出）。在途的 bootstrap 回来后也不再预置。 */
  clear(): void
  /** 最近一次成功的 bootstrap 结果。 */
  last(): BootstrapPayload | null
  pending(): boolean
}

const clone = (value: unknown): unknown => (value === null || typeof value !== 'object' ? value : structuredClone(value))

export function createBootstrapPrimer(env: PrimerEnv): BootstrapPrimer {
  const primed = new Map<string, { data: unknown; at: number }>()
  let inflight: Promise<BootstrapPayload | null> | null = null
  let generation = 0
  let latest: BootstrapPayload | null = null

  const hit = (key: string): Primed | undefined => {
    const entry = primed.get(key)
    if (!entry) return undefined
    if (env.now() - entry.at > PRIME_TTL_MS) { primed.delete(key); return undefined }
    return { data: clone(entry.data) }
  }

  const prime = (payload: BootstrapPayload) => {
    const at = env.now()
    latest = payload
    primed.clear()
    if (payload.auth && typeof payload.auth === 'object') primed.set('/api/auth/status', { data: payload.auth, at })
    for (const item of Object.values(payload.items ?? {})) {
      if (!item || !item.path || item.error || !('data' in item)) continue
      primed.set(canonicalPath(item.path), { data: item.data, at })
    }
  }

  return {
    adopt(promise) {
      const gen = ++generation
      const settled = promise.then(
        (payload) => (payload && typeof payload === 'object' && payload.auth ? payload : null),
        () => null,
      ).then((payload) => {
        if (gen === generation && payload) prime(payload)
        return payload
      })
      inflight = settled
      void settled.finally(() => { if (inflight === settled) inflight = null })
      return settled
    },
    take(path) {
      const key = canonicalPath(path)
      const now = hit(key)
      if (now || !inflight || !covered(key)) return now
      const waiting = inflight
      return new Promise<Primed | undefined>((resolve) => {
        const timer = env.setTimeout(() => resolve(undefined), PRIME_WAIT_MS)
        void waiting.then(() => { env.clearTimeout(timer); resolve(hit(key)) })
      })
    },
    clear() {
      generation += 1
      primed.clear()
      inflight = null
    },
    last: () => latest,
    pending: () => inflight !== null,
  }
}

export const bootstrapPrimer: BootstrapPrimer = createBootstrapPrimer({
  now: () => Date.now(),
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (id) => globalThis.clearTimeout(id as ReturnType<typeof setTimeout>),
})

/**
 * 铃铛计数用的 since：本地记录的“上次看过”，没有时按最近 2 小时（与 index.html boot 脚本同一规则）。
 * v4 P16：默认值向下取整到分钟，一分钟内重复打开页面时服务端资讯计数缓存能命中。
 */
export function bellSince(stored: string | null, now: number): number {
  const value = Math.floor(Number(stored))
  return Number.isFinite(value) && value > 0 ? value : Math.floor((now - BELL_DEFAULT_WINDOW_MS) / 60_000) * 60_000
}

type EarlyBootstrap = { since?: number; promise?: Promise<BootstrapPayload | null> }
let started: Promise<BootstrapPayload | null> | null = null
let startedSince = 0

function readBellStorage(): string | null {
  try { return globalThis.localStorage?.getItem(BELL_SEEN_KEY) ?? null } catch { return null }
}

/**
 * 发出（或接管 index.html 已发出的）bootstrap 请求。force：登录后重新取一次。
 * 返回结果 Promise；失败时为 null，调用方照常单独请求各接口。
 */
export function startBootstrap(options: { force?: boolean } = {}): Promise<BootstrapPayload | null> {
  if (started && !options.force) return started
  const scope = globalThis as { __MT_BOOTSTRAP__?: EarlyBootstrap }
  const early = options.force ? undefined : scope.__MT_BOOTSTRAP__
  scope.__MT_BOOTSTRAP__ = undefined
  let promise: Promise<BootstrapPayload | null>
  if (early?.promise && typeof early.since === 'number') {
    startedSince = early.since
    promise = early.promise
  } else {
    startedSince = bellSince(readBellStorage(), Date.now())
    promise = typeof fetch === 'function'
      ? fetch(`/api/bootstrap?since=${startedSince}`, { credentials: 'same-origin' }).then((r) => (r.ok ? r.json() : r.text().then(() => null)), () => null)
      : Promise.resolve(null)
  }
  started = bootstrapPrimer.adopt(promise)
  return started
}

/** 本次 bootstrap 请求用的 since（newsStore 在本地没有记录时沿用它，计数请求才能命中预置数据）。 */
export function bootstrapSince(): number {
  return startedSince
}

/** bootstrap 里某一项的数据（只在 bootstrap 中提供、没有对应接口的项，如外壳配置子集）。 */
export async function bootstrapItem<T>(name: string): Promise<T | undefined> {
  const payload = started ? await started : null
  const item = payload?.items?.[name]
  return item && !item.error && 'data' in item ? (item.data as T) : undefined
}

/** 退出登录：清空预置数据与本次 bootstrap，下次登录后重新取。 */
export function resetBootstrap() {
  started = null
  bootstrapPrimer.clear()
}
