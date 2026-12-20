// v6-W7（Fable 评审建议）：⌘K 搜策略名用的策略列表。GET /api/strategies 会做注册表对账（写库）并给过期的卡片摘要排队回测，
// 所以命令面板不在每次打开时都取：输入了内容才取，并在本次页面会话里缓存；换页（hashchange，保存 / 复制 / 删除策略后都会换页）
// 或超过 TTL 时失效。纯逻辑可在 Node 里测试（loader 由调用方注入）。
import type { PaletteStrategy } from './paletteActions.ts'

export const PALETTE_STRATEGY_TTL_MS = 2 * 60_000

export type StrategyCache = {
  /** 取列表：缓存有效时直接返回；同时只发一个请求。 */
  get: (now?: number) => Promise<PaletteStrategy[]>
  /** 让下一次 get 重新取。 */
  invalidate: () => void
  /** 当前缓存（没取过或已失效为 null）。 */
  peek: (now?: number) => PaletteStrategy[] | null
}

export function createStrategyCache(load: () => Promise<PaletteStrategy[]>, ttlMs = PALETTE_STRATEGY_TTL_MS): StrategyCache {
  let cache: { at: number; items: PaletteStrategy[] } | null = null
  let pending: Promise<PaletteStrategy[]> | null = null
  let generation = 0
  const fresh = (now: number) => cache !== null && now - cache.at < ttlMs
  return {
    get(now = Date.now()) {
      if (fresh(now)) return Promise.resolve(cache!.items)
      if (pending) return pending
      const gen = generation
      pending = load().then((items) => {
        // 请求期间被失效过（换了页）：这份结果照样返回给这次调用，但不进缓存。
        if (gen === generation) cache = { at: Date.now(), items }
        return items
      }).finally(() => { pending = null })
      return pending
    },
    invalidate() {
      generation++
      cache = null
    },
    peek(now = Date.now()) {
      return fresh(now) ? cache!.items : null
    },
  }
}
