// v6-W7：命令面板策略列表的页面级缓存实例（见 paletteStrategies.ts）。换页时失效。
import { strategyApi } from './api/endpoints'
import { createStrategyCache } from './paletteStrategies'

export const paletteStrategyCache = createStrategyCache(() => strategyApi.list(false).then((r) => (r.items ?? []).map((it) => ({
  key: it.key, name: it.name, kindLabel: it.kindLabel, source: it.source, summary: it.summary, hidden: it.hidden,
}))))

if (typeof window !== 'undefined') window.addEventListener('hashchange', () => paletteStrategyCache.invalidate())
