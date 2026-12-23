// 方案 U2：美股入口的唯一开关。所有美股入口（看盘页分组与搜索、命令面板、首页隔夜美股、设置里的美股配色）都看 installed：
// 没装美股插件时一律不渲染（不显示空页或 0）。插件页装、卸、启停插件后会让它失效（Plugins.tsx 的 load）。
import { api } from '../api'
import { queryCache, useQuery } from './useQuery'

export const US_STATUS_KEY = 'us-status'

/** 插件装卸后调用：美股入口随之出现或消失。 */
export function invalidateUSStatus() {
  queryCache.invalidate(US_STATUS_KEY)
}

/** enabled=false（还没登录）时不发请求，按没装处理。 */
export function useUSMarket(enabled = true) {
  const query = useQuery(enabled ? US_STATUS_KEY : null, () => api.usStatus(), { staleMs: 60_000 })
  const status = query.data ?? null
  return { status, installed: status?.installed === true }
}
