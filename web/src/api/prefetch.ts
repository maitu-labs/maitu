// v4 P16：路由预取的接口结果（方案 10.3 第 8 项）。顶栏悬停或键盘聚焦到某一页的链接时，预取它的首个接口；
// 点进去后页面照常调用 api.xxx()，请求层（endpoints.ts 的 request）先来这里取，命中就不再发请求。
//
// - 只预取 GET；结果只用一次（取走即删），并且只在 PREFETCH_TTL_MS 内有效，之后的刷新与轮询照常请求；
// - 预取失败（含 401、超时）只是没有结果，不报错、不触发登出，页面照常自己请求；
// - 任何写操作（非 GET）、登录或退出都清空，避免拿到写之前的数据。
// - 首屏早取：index.html 的 boot 脚本在页面代码到达之前就发出的请求（../earlyRequests.ts）也从这里取走。
// 本文件不依赖 DOM，便于 node --test（prefetch.test.mjs）。

import { canonicalPath } from './bootstrap.ts'

/** 预取结果的有效期：悬停到点击通常在 1 秒内；超过这段时间页面自己请求，数据更新鲜。 */
export const PREFETCH_TTL_MS = 15_000
/** 页面最多等预取多久：预取本身慢或卡住时，页面不能比自己请求更晚拿到数据（之后照常自己请求）。 */
export const PREFETCH_WAIT_MS = 8_000

export type PrefetchEnv = { now(): number; fetch(path: string): Promise<unknown | undefined>; setTimeout?(fn: () => void, ms: number): unknown }
export type Prefetched = { data: unknown }

/** boot 脚本发出的请求：地址 → 结果（失败为 undefined）。资讯列表要等启动包回来才加进来，所以按引用读。 */
export type EarlyRequests = Record<string, Promise<Prefetched | undefined>>

export type PrefetchStore = {
  /** 接管 boot 脚本发出的请求。有效期从接管时算起：慢网下页面代码可能十几秒才到，按发出时刻算就白发了。 */
  adopt(early: EarlyRequests | undefined): void
  /** 预取一个 GET 地址；同一地址在有效期内只发一次。返回是否真的发了请求。 */
  prefetch(path: string): boolean
  /** 取预取结果：在途时返回等待它的 Promise；没有或已过期返回 undefined（照常请求）。取走即删。 */
  take(path: string): Promise<Prefetched | undefined> | undefined
  clear(): void
  /** 在途或已完成、仍有效的条目数（测试用）。 */
  size(): number
}

type Entry = { at: number; promise: Promise<Prefetched | undefined> }

export function createPrefetchStore(env: PrefetchEnv): PrefetchStore {
  const entries = new Map<string, Entry>()
  let generation = 0
  let early: EarlyRequests | undefined
  let earlyAt = 0
  const earlyPath = (key: string) => {
    if (!early) return undefined
    if (env.now() - earlyAt > PREFETCH_TTL_MS) { early = undefined; return undefined }
    return Object.keys(early).find((p) => canonicalPath(p) === key)
  }
  const fresh = (e: Entry | undefined) => !!e && env.now() - e.at <= PREFETCH_TTL_MS
  return {
    adopt(requests) {
      early = requests
      earlyAt = env.now()
    },
    prefetch(path) {
      const key = canonicalPath(path)
      if (fresh(entries.get(key)) || earlyPath(key) !== undefined) return false
      const gen = generation
      let promise: Promise<Prefetched | undefined>
      try {
        promise = Promise.resolve(env.fetch(path)).then(
          (data) => (data === undefined || gen !== generation ? undefined : { data }),
          () => undefined,
        )
      } catch {
        promise = Promise.resolve(undefined)
      }
      if (env.setTimeout) {
        const raw = promise
        const timer = env.setTimeout
        promise = new Promise((resolve) => {
          timer(() => resolve(undefined), PREFETCH_WAIT_MS)
          void raw.then(resolve)
        })
      }
      entries.set(key, { at: env.now(), promise })
      return true
    },
    take(path) {
      const key = canonicalPath(path)
      const e = entries.get(key)
      entries.delete(key)
      // 早取的请求本身就是页面要发的那个（自带 30 秒超时），一直等它，不另发一次。
      // 资讯首屏请求可能晚于悬停预取加入。同键只用一次，不能下次再读到另一份。
      const first = earlyPath(key)
      const boot = early && first !== undefined ? early[first] : undefined
      if (early && first !== undefined) delete early[first]
      const promise = fresh(e) ? e!.promise : boot
      if (!promise) return undefined
      const gen = generation
      // 取走即删、只给一个调用方，不必复制。
      return promise.then((hit) => (hit && gen === generation ? hit : undefined))
    },
    clear() {
      generation += 1
      entries.clear()
      early = undefined
    },
    size: () => entries.size,
  }
}

/** 浏览器里的预取：同源 GET，只接受 2xx 的 JSON；其余（401、5xx、网络错误）一律当作没有结果。 */
export const prefetchStore: PrefetchStore = createPrefetchStore({
  now: () => Date.now(),
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  fetch: (path) => typeof fetch !== 'function'
    ? Promise.resolve(undefined)
    : fetch(path, { credentials: 'same-origin', signal: typeof AbortSignal !== 'undefined' && 'timeout' in AbortSignal ? AbortSignal.timeout(PREFETCH_WAIT_MS) : undefined })
      .then((r) => (r.ok ? r.json() : undefined), () => undefined),
})
