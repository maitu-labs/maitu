// v8-G2（方案 4.5）：美股报价头的估值一条（市值、PE(TTM)、PB、股息率）。数字来自 /api/securities/us/{code}/valuation（腾讯口径），
// 这里只格式化；哪一项没有哪一格不出现，四项都没有整条不出现（不写 0、不写“—”）。node --test 见 usValuationModel.test.mjs。
import type { USValuation } from '../../api/types.ts'

const num = (v: number | null | undefined): v is number => v != null && Number.isFinite(v) && v > 0

const trim = (s: string) => s.replace(/\.0+$/, '').replace(/(\.\d*?)0+$/, '$1')

const CURRENCY_UNIT: Record<string, string> = { USD: '美元', CNY: '元', HKD: '港元', EUR: '欧元', JPY: '日元', GBP: '英镑' }

/** 市值写成中文量级，单位按币种（没给按美元）：3.9 万亿美元、1,380 亿美元、56.2 亿美元、8,500 万美元；不认识的币种写代码。 */
export function fmtUSMarketCap(amount: number, currency = 'USD'): string {
  const code = (currency || 'USD').toUpperCase()
  const unit = CURRENCY_UNIT[code] ?? ` ${code}`
  if (amount >= 1e12) return `${trim((amount / 1e12).toFixed(amount >= 1e13 ? 1 : 2))} 万亿${unit}`
  if (amount >= 1e10) return `${Math.round(amount / 1e8).toLocaleString('en-US')} 亿${unit}`
  if (amount >= 1e8) return `${trim((amount / 1e8).toFixed(1))} 亿${unit}`
  return `${Math.round(amount / 1e4).toLocaleString('en-US')} 万${unit}`
}

const ratio = (v: number) => (v >= 1000 ? Math.round(v).toLocaleString('en-US') : v.toFixed(1))

export interface USValuationStat { key: string; label: string; value: string; title: string }

/**
 * 报价头接在现有字段后面的几格。悬停写口径与日期：“腾讯口径，非官方 · 美东 12-17”；插件这次没取到、用的是上次的值时写明取数时间。
 * PE 亏损写“亏损”，不写负数。
 */
export function usValuationStats(v: USValuation | null | undefined, fmtTime: (ms: number) => string = (ms) => new Date(ms).toISOString()): USValuationStat[] {
  if (!v || !v.available) return []
  let title = '腾讯口径，非官方'
  if (v.asOf) title += ` · 美东 ${v.asOf.slice(5)}`
  if (v.stale && v.fetchedAt) title += `（插件这次没取到，显示的是 ${fmtTime(v.fetchedAt)} 取到的）`
  const out: USValuationStat[] = []
  if (num(v.marketCap)) out.push({ key: 'mcap', label: '市值', value: fmtUSMarketCap(v.marketCap, v.currency), title })
  if (num(v.peTtm)) out.push({ key: 'pe', label: 'PE(TTM)', value: ratio(v.peTtm), title })
  else if (v.loss) out.push({ key: 'pe', label: 'PE(TTM)', value: '亏损', title: `${title}；过去 12 个月净利润为负` })
  if (num(v.pb)) out.push({ key: 'pb', label: 'PB', value: ratio(v.pb), title })
  if (num(v.dividendYieldPct)) out.push({ key: 'dy', label: '股息率', value: `${v.dividendYieldPct.toFixed(2)}%`, title })
  return out
}

/**
 * 报价头的估值一行要不要先占好高度（估值接口比报价晚约半秒到，不占的话换股票时图表会往下挪一行）。
 * 指数没有估值；ETF 在腾讯口径下四项都是空的（qt.gtimg.cn 实测 QQQ、SPY），这两类不占。类型还不知道（清单没同步）按个股占。
 */
export function usValuationRowReserved(type: string | null | undefined): boolean {
  return type !== 'index' && type !== 'etf'
}
