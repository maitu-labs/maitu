// v8-G6：首页“我的”里“美股 · 加密”那一组的纯逻辑（node --test 见 globalRowsModel.test.mjs）。
// 哪些算有情况、原因文字、价格口径都由服务端给（internal/web/home_global.go），这里只管折叠、链接和格式，不算行情。
import type { HomeGlobal, HomeGlobalReason, HomeGlobalRow } from '../../api/types'
import { fmtPairPrice, pairLabel, splitPair } from '../../cryptoListModel.ts'
import type { Market } from '../../marketPalette'
import { pageHref } from '../../navigationModel.ts'
import { cleanSecName } from '../../ui/secNameModel.ts'
import { pctText, toneOf } from './todayModel.ts'

// 本次没能核对合约状态。只保留有日期的行情和已触发的告警，撤掉永续入口。
export function dropPerpSignals(data: HomeGlobal | null): HomeGlobal | null {
  if (!data?.crypto?.length) return data
  const crypto = data.crypto.flatMap(row => {
    const reasons = row.reasons.filter(reason => reason.kind !== 'signal')
    return reasons.length ? [{ ...row, venue: undefined, reasons }] : []
  })
  return { ...data, crypto }
}

/** 每组最多露出几条，多的折成“还有 n 只”。 */
export const GLOBAL_ROWS_MAX = 5

export function foldRows<T>(rows: T[], open: boolean, max = GLOBAL_ROWS_MAX): { rows: T[]; more: number } {
  const more = Math.max(0, rows.length - max)
  return { rows: open || !more ? rows : rows.slice(0, max), more }
}

/** 要显示的两组；都没有内容时为 null，整块不渲染。加密模块关着时不列加密（点进去是“模块已停用”）。 */
export function globalGroups(data: HomeGlobal | null | undefined, cryptoOn: boolean): { us: HomeGlobalRow[]; crypto: HomeGlobalRow[] } | null {
  const us = data?.us ?? []
  const crypto = cryptoOn ? data?.crypto ?? [] : []
  return us.length || crypto.length ? { us, crypto } : null
}

/** 简称：美股用名称（英文名去掉公司后缀，没有名称时用代码），加密用交易对。 */
export function globalNames(rows: Pick<HomeGlobalRow, 'kind' | 'code' | 'name'>[]): string[] {
  return rows.map((r) => (r.kind === 'us' ? cleanSecName(r.code, r.name, 'us') || r.code : pairLabel(r.code)))
}

const REASON_RANK: Record<string, number> = { alert: 0, earnings: 1, signal: 2, move: 3 }

/**
 * 吸底标题上的一句（v8 G7 P2-8）：最要紧的一只和它的第一个原因，后面是其余几只的名字——“苹果：告警 北京 22:52 · 价格 $345.13（阈值 $345）；阿里巴巴、BTC/USDT”。
 * 两组各自已按要紧程度排好（服务端），这里只比两组的第一条：告警 > 财报 > 过热或冰点 > 大涨跌，一样时美股在前。
 */
export function globalHeadText({ us, crypto }: { us: HomeGlobalRow[]; crypto: HomeGlobalRow[] }): string {
  const rank = (r: HomeGlobalRow | undefined) => (r ? REASON_RANK[r.reasons[0]?.kind] ?? 9 : 99)
  const top = rank(crypto[0]) < rank(us[0]) ? crypto[0] : us[0]
  if (!top) return ''
  const rest = globalNames([...us, ...crypto].filter((r) => r !== top))
  const reason = top.reasons[0]?.text
  return `${globalNames([top])[0]}${reason ? `：${reason}` : ''}${rest.length ? `；${rest.join('、')}` : ''}`
}

/** 名称和详情优先打开亮灯的永续。原因各自跳转，不能让默认现货告警跟着永续走。 */
export function globalRowHref(row: Pick<HomeGlobalRow, 'kind' | 'code' | 'venue'>, reason?: HomeGlobalReason): string {
  if (row.kind === 'us') return pageHref('us', { code: row.code })
  if (reason?.kind === 'alert' && reason.market !== 'spot') return ''
  const venue = !reason ? row.venue : reason.kind === 'signal' ? reason.venue ?? row.venue : undefined
  return pageHref('crypto', { symbol: row.code, venue: venue || 'auto', market: venue ? 'perp' : 'spot' })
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
