import { pageHref, resolveHash } from './navigationModel.ts'

export type RecentSec = { kind: string; code: string; name: string }

const RECENT_KEY = 'mt-recent-securities'

/** A 股看盘目标（6 位代码；指数另含 global:XXX）。美股不在这里：美股走独立的 us 类别（见 isUSTarget），A 股链路不混入美股代码。 */
export function isQuoteTarget(kind: string, code: string) {
  if (kind === 'index') return /^(?:\d{6}|global:[A-Z0-9]+)$/.test(code)
  return (kind === 'stock' || kind === 'fund' || kind === 'ofund') && /^\d{6}$/.test(code)
}

/** 美股统一代码：大写字母打头，最多 10 位字母数字，可带一个点号类股后缀（BRK.B）。与后端 reUSCode 同口径。 */
const US_CODE = /^[A-Z][A-Z0-9]{0,9}(?:\.[A-Z0-9]{1,4})?$/

/** 把用户输入换成美股统一写法：去空白、转大写、类股分隔符 - / 统一为点号；不合法返回空串。 */
export function normalizeUSCode(raw: string): string {
  const code = raw.trim().toUpperCase().replace(/[-/]/g, '.')
  return US_CODE.test(code) ? code : ''
}

/** 证券类别 us（美股）的看盘目标。 */
export function isUSTarget(kind: string, code: string) {
  return kind === 'us' && US_CODE.test(code)
}

export function quoteHash({ kind, code }: Pick<RecentSec, 'kind' | 'code'>) {
  return pageHref('quote', { kind, code })
}

export function simQuoteHash(sec: Pick<RecentSec, 'kind' | 'code'>, id?: number) {
  return quoteHash(sec) + (id === undefined ? '' : `&simAccount=${id}`)
}

/** 没指定才沿用上次选择。非法或重复的参数用 0 表示，必须重新选户。 */
export function simAccountFromHash(hash: string): number | undefined {
  return simAccountFromQuery(new URLSearchParams(resolveHash(hash).query))
}

export function simAccountFromQuery(params: URLSearchParams) {
  const ids = params.getAll('simAccount')
  if (!ids.length) return undefined
  return ids.length === 1 && /^[1-9]\d*$/.test(ids[0]) && Number.isSafeInteger(Number(ids[0])) ? Number(ids[0]) : 0
}

export function readRecentSecurities(): RecentSec[] {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(RECENT_KEY) ?? '[]')
    if (!Array.isArray(parsed)) return []
    return parsed.filter((item): item is RecentSec =>
      item && typeof item.kind === 'string' && typeof item.code === 'string' && typeof item.name === 'string' && isQuoteTarget(item.kind, item.code),
    ).slice(0, 6)
  } catch {
    return []
  }
}

export function rememberSecurity(item: RecentSec): RecentSec[] {
  const next = [item, ...readRecentSecurities().filter((entry) => entry.kind !== item.kind || entry.code !== item.code)].slice(0, 6)
  try { localStorage.setItem(RECENT_KEY, JSON.stringify(next)) } catch { /* storage is optional */ }
  return next
}
