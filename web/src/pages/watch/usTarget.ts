// 方案 M1：看盘页的美股（us 类别）路由识别。纯函数，node --test 行为测试见 usTarget.test.mjs。
// 美股自成一路：A 股的 fromHash / isQuoteTarget（6 位代码）不变，us 类别在进入 A 股看盘逻辑之前被分流出去。
import { resolveHash } from '../../navigationModel.ts'
import { normalizeUSCode } from '../../quoteTargets.ts'

/**
 * 从看盘页 hash 里取美股代码：#/watch?kind=us&code=AAPL、#/watch/us/AAPL（旧 #/quote… 同样由 resolveHash 解析）。
 * 不是美股返回 null；是美股但代码不合法返回空串（页面显示“代码不对”，不落到 A 股看盘）。
 */
export function usCodeFromHash(hash: string): string | null {
  const route = resolveHash(hash)
  // v5 W2：美股成为一级入口 #/us，旧地址 #/watch?kind=us&code=…、#/watch/us/… 由 resolveHash 改写到 us 页；这里同样认出来，代码规范化不变。
  if (route.page === 'us') return normalizeUSCode(new URLSearchParams(route.query).get('code') ?? '')
  if (route.page !== 'quote') return null
  const [first = '', second = ''] = route.rest
  if (first === 'us') return route.rest.length === 2 ? normalizeUSCode(second) : ''
  if (route.rest.length) return null
  const params = new URLSearchParams(route.query)
  if (params.get('kind') !== 'us') return null
  return normalizeUSCode(params.get('code') ?? '')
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
