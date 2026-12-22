// v8-G6：首页“我的”里“美股 · 加密”那一组的纯逻辑（node --test 见 globalRowsModel.test.mjs）。
// 哪些算有情况、原因文字、价格口径都由服务端给（internal/web/home_global.go），这里只管折叠、链接和格式，不算行情。
import type { HomeGlobal, HomeGlobalRow } from '../../api/types'
import { fmtPairPrice, pairLabel, splitPair } from '../../cryptoListModel.ts'
import type { Market } from '../../marketPalette'
import { pageHref } from '../../navigationModel.ts'
import { cleanSecName } from '../../ui/secNameModel.ts'
import { pctText, toneOf } from './todayModel.ts'

/** 每组最多露出几条，多的折成“还有 n 只”。 */
export const GLOBAL_ROWS_MAX = 5

export function foldRows<T>(rows: T[], open: boolean, max = GLOBAL_ROWS_MAX): { rows: T[]; more: number } {
  const more = Math.max(0, rows.length - max)
  return { rows: open || !more ? rows : rows.slice(0, max), more }
}

/** 要显示的两组；都没有内容时为 null，整块不渲染。加密模块关着时不列加密（点进去是“模块已停用”）。 */
export function globalGroups(data: HomeGlobal | null | undefined, cryptoOn: boolean): { us: HomeGlobalRow[]; crypto: HomeGlobalRow[]; note: string } | null {
  const us = data?.us ?? []
  const crypto = cryptoOn ? data?.crypto ?? [] : []
  const note = data?.usNote ?? ''
  return us.length || crypto.length || note ? { us, crypto, note } : null
}

/** 简称：美股用名称（英文名去掉公司后缀，没有名称时用代码），加密用交易对。 */
export function globalNames(rows: Pick<HomeGlobalRow, 'kind' | 'code' | 'name'>[]): string[] {
  return rows.map((r) => (r.kind === 'us' ? cleanSecName(r.code, r.name, 'us') || r.code : pairLabel(r.code)))
}

/** 点进去的页面：美股页选中这只；加密页选中这个交易对，信号亮着时直接到那个交易所的永续。 */
export function globalRowHref(row: Pick<HomeGlobalRow, 'kind' | 'code' | 'venue'>): string {
  if (row.kind === 'us') return pageHref('us', { code: row.code })
  return pageHref('crypto', row.venue ? { symbol: row.code, venue: row.venue, market: 'perp' } : { symbol: row.code })
}

/** 价格：美股个股、ETF 带 $，指数是点数；不到 1 美元 4 位小数。拿不到时为空串，那一格不渲染。 */
export function globalPriceText(row: Pick<HomeGlobalRow, 'kind' | 'code' | 'type' | 'price'>): string {
  const p = row.price
  if (p == null || !Number.isFinite(p) || p <= 0) return ''
  if (row.kind === 'crypto') return fmtPairPrice(p, splitPair(row.code)?.quote)
  const digits = p < 1 ? 4 : 2
  const text = p.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
  return row.type === 'index' ? text : `$${text}`
}

/** 接口的 pct 是百分数。 */
export function globalPctText(row: Pick<HomeGlobalRow, 'pct'>): string {
  return row.pct == null ? '' : pctText(row.pct / 100)
}

/** 涨跌色类名：跟随各自市场的配色设置（默认红涨绿跌）。 */
export function globalToneClass(pct: number | null | undefined, palette: Market): string {
  const tone = toneOf(pct)
  return tone === 'flat' ? 'flat' : palette === 'us' ? `us-${tone}` : tone
}

/** 原因徽章的类名：涨跌跟随配色，其余与 A 股行一致。 */
export function globalReasonClass(tone: string, palette: Market): string {
  if (tone === 'up' || tone === 'down') return palette === 'us' ? `tag-us-${tone}` : `tag-${tone}`
  return tone === 'warn' ? 'tag-warn' : tone === 'bad' ? 'tag-bad' : tone === 'info' ? 'tag-info' : 'tag-muted'
}

/** 悬停：每条原因的文字和依据，最后是价格的时间。 */
export function globalRowTips(row: HomeGlobalRow): string[] {
  const lines = row.reasons.map((r) => (r.detail ? `${r.text}：${r.detail}` : r.text))
  if (row.priceTip) lines.push(`价格：${row.priceTip}`)
  return lines
}

export { pairLabel }
