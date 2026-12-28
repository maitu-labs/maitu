// v5 W2：美股页（#/us）的地址解析。纯函数，node --test 行为测试见 usPageRoute.test.mjs。
// 旧地址 #/watch?kind=us&code=…、#/watch/us/… 由 navigationModel.resolveHash 改写成 #/us?code=…，这里统一按解析结果取代码。
import { pageHref, resolveHash } from '../../navigationModel.ts'
import { normalizeUSCode } from '../../quoteTargets.ts'

/**
 * 从 hash 取美股代码。没写代码时用 fallback（上次看的美股）；写了但不合法时返回空串（页面显示“代码不对”）。
 * 不是美股页的地址也返回 fallback（页面卸载中的迟到调用不会把代码清空）。
 */
export function usPageCode(hash: string, fallback: () => string): string {
  const route = resolveHash(hash)
  if (route.page !== 'us') return fallback()
  const raw = new URLSearchParams(route.query).get('code') ?? route.rest[0] ?? ''
  if (!raw.trim()) return fallback()
  return normalizeUSCode(raw)
}

/** 美股页链接：usPageHref('QQQ') → #/us?code=QQQ；不带代码时打开上次看的美股。 */
export function usPageHref(code?: string): string {
  return code ? pageHref('us', { code }) : pageHref('us')
}

const LAST_US_KEY = 'mt-us-watch-last'

/** 上次看的美股（A 股看盘页的“美股”入口打开它）；没有时打开 QQQ（纳指 100 ETF，隔夜方向一眼可见）。 */
export function lastUSCode(): string {
  try {
    return normalizeUSCode(localStorage.getItem(LAST_US_KEY) ?? '') || 'QQQ'
  } catch {
    return 'QQQ'
  }
}

export function rememberUSCode(code: string) {
  try { localStorage.setItem(LAST_US_KEY, code) } catch { /* storage is optional */ }
}
