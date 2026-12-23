// 自定义策略的加密回测标的（纯函数，node --test 见 c3Batch.test.mjs）。
import type { CustomSpec, CustomTarget } from '../../../api'

// 统一交易对写法：去掉 - / _ 并大写（BTC-USDT → BTCUSDT）；不合法返回 ''。
export function normalizeCryptoSymbol(value: string): string {
  const code = String(value ?? '').toUpperCase().replace(/[-/_\s]/g, '')
  return /^[A-Z0-9]{5,20}$/.test(code) ? code : ''
}

export function cryptoTarget(symbol: string, venue = '', market = 'spot'): CustomTarget | null {
  const code = normalizeCryptoSymbol(symbol)
  if (!code) return null
  const m = market === 'perp' ? 'perp' : 'spot'
  const v = venue === 'okx' || venue === 'binance' ? venue : ''
  const venueText = v === 'okx' ? 'OKX ' : v === 'binance' ? '币安 ' : ''
  return { kind: 'crypto', code, name: `${code} ${venueText}${m === 'perp' ? '永续' : '现货'}`, venue: v || undefined, market: m }
}

// 加密标的不可用的 A 股专属规则类型（与后端 backtest.cryptoOnlyAShareRules 一致）。
const UNSUPPORTED_LABELS: Record<string, string> = { thermo: '大盘温度', valuation: '大盘估值分位', pe: 'PE', pb: 'PB', roe: '净资产收益率', div_yield: '滚动股息率', profit_yoy: '净利润同比', debt_ratio: '资产负债率' }
export const CRYPTO_UNSUPPORTED_RULES: string[] = Object.keys(UNSUPPORTED_LABELS)

// 返回不适用于加密标的的条件名称（去重，中文）。
export function cryptoRuleIssues(spec: Pick<CustomSpec, 'target' | 'buyRules' | 'sellRules'> | null | undefined): string[] {
  if (spec?.target?.kind !== 'crypto') return []
  const types = [...(spec.buyRules ?? []), ...(spec.sellRules ?? [])].map((r) => r.type).filter((t) => t in UNSUPPORTED_LABELS)
  return [...new Set(types)].map((t) => UNSUPPORTED_LABELS[t])
}

export const CRYPTO_BACKTEST_NOTE: string = '加密回测：本地 1d K 线（UTC 日界，剔除未收盘当日），按 365 天年化、小数份额成交；不支持大盘温度、估值、PE/PB 与财报条件；永续不含资金费率收支。只做历史回测与指标告警，不能生成模拟盘委托。'
