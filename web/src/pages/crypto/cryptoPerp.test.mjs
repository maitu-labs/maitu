import assert from 'node:assert/strict'
import test from 'node:test'
import {
  LIQ_WINDOW_MS, basisIncomplete, chartTimeLabel, cryptoPriceDigits, fmtAnnualPct, fmtLiqPrice, fmtLiqQty,
  fmtRatePct, fmtUsdAbbr, insufficientSignals, liqSideLabel, liqSideTitle, liqSummaryText, liqTimeLabel, liqTotals, panelVenue,
  historyOnly, signalBadgeLabel, signalTimes, triggeredSignals,
} from './cryptoPerp.ts'

test('刷新失败保留曲线，撤掉触发状态和当前结算，提示分项北京时间', () => {
  const prev = { settled: { rate: 0.01 }, funding: [1], signals: [{ status: 'triggered' }] }
  const data = historyOnly(prev)
  assert.equal(data.settled, null)
  assert.equal(data.funding, prev.funding)
  assert.deepEqual(data.signals, [])
  assert.equal(prev.signals.length, 1)
  assert.equal(historyOnly(null), null)
  assert.equal(signalTimes({ funding: Date.UTC(2025, 11, 1, 0), oi: 0, basis: Date.UTC(2025, 11, 1, 5) }),
    '北京时间 · 费率 12-01 08:00，持仓量 暂无，基差 12-01 13:00')
})

test('panelVenue：页面 venue 与 perp.venues 组合的默认选择', () => {
  // 页面选了 okx/binance 且在列表里 → 用页面选择
  assert.equal(panelVenue('okx', ['okx', 'binance']), 'okx')
  assert.equal(panelVenue('binance', ['okx', 'binance']), 'binance')
  // 页面 auto → perp.venues[0]
  assert.equal(panelVenue('auto', ['okx', 'binance']), 'okx')
  assert.equal(panelVenue('auto', ['binance', 'okx']), 'binance')
  // 页面 venue 不在 perp.venues → 退回 perp.venues[0]
  assert.equal(panelVenue('binance', ['okx']), 'okx')
  assert.equal(panelVenue('okx', ['binance']), 'binance')
  // 空列表 / 非法输入
  assert.equal(panelVenue('okx', []), '')
  assert.equal(panelVenue('auto', null), '')
  assert.equal(panelVenue('auto', ['bybit']), '')
})

test('信号按 status 过滤：只有 triggered 算信号，insufficient 仅说明', () => {
  const signals = [
    { kind: 'overheat', status: 'triggered', venue: 'okx', reasons: ['a'], asOf: 1 },
    { kind: 'freeze', status: 'insufficient', venue: 'okx', reasons: ['缺数据'], asOf: 1 },
    { kind: 'overheat', status: 'insufficient', venue: 'binance', reasons: ['缺数据'], asOf: 1 },
    { kind: 'freeze', status: 'triggered', venue: 'binance', reasons: ['b'], asOf: 1 },
  ]
  assert.deepEqual(triggeredSignals(signals).map(s => s.kind + ':' + s.venue), ['overheat:okx', 'freeze:binance'])
  assert.equal(insufficientSignals(signals).length, 2)
  assert.deepEqual(triggeredSignals(null), [])
  assert.deepEqual(triggeredSignals([{ kind: 'overheat', venue: 'okx' }]), []) // 无 status 不当触发
  assert.equal(signalBadgeLabel('overheat'), '杠杆过热')
  assert.equal(signalBadgeLabel('freeze'), '冰点')
  assert.equal(signalBadgeLabel('other'), '')
})

test('强平行方向短标签（RS3：窄列不挤成竖排）与 null 显示', () => {
  assert.equal(liqSideLabel('long'), '多爆')
  assert.equal(liqSideLabel('short'), '空爆')
  assert.equal(liqSideLabel('x'), '—')
  assert.equal(liqSideTitle('long'), '多头爆仓')
  assert.equal(liqSideTitle('short'), '空头爆仓')
  assert.equal(liqSideTitle('x'), '')
  assert.equal(fmtLiqQty(null), '—')
  assert.equal(fmtLiqQty(0.0017), '0.0017')
  assert.equal(fmtLiqQty(1.735), '1.735')
  assert.equal(fmtLiqPrice(null), '—')
  assert.equal(fmtLiqPrice(51913.4), '51913.40')
  assert.equal(fmtLiqPrice(1590.5), '1590.50')
  assert.equal(cryptoPriceDigits(51913.4), 2)
  assert.equal(cryptoPriceDigits(1.5), 4)
  assert.equal(cryptoPriceDigits(0.0001), 6)
})

test('liqTotals：最近 5 分钟多/空金额合计，只累加非空金额', () => {
  const now = 1_000_000_000
  const rows = [
    { kind: 'liq', time: now - 1000, side: 'long', qtyUsd: 100 },
    { kind: 'liq', time: now - 2000, side: 'short', qtyUsd: 50 },
    { kind: 'liq', time: now - 3000, side: 'long', qtyUsd: null },      // 金额未知不计
    { kind: 'liq', time: now - LIQ_WINDOW_MS - 1000, side: 'long', qtyUsd: 999 }, // 超 5 分钟不计
    { kind: 'summary', count: 30, qtyUsd: 5000, qtyUsdMissing: 0, from: now - 1000, to: now }, // 汇总无方向不计
  ]
  assert.deepEqual(liqTotals(rows, now), { long: 100, short: 50 })
  assert.deepEqual(liqTotals([], now), { long: 0, short: 0 })
  assert.deepEqual(liqTotals(null, now), { long: 0, short: 0 })
})

test('liqSummaryText：汇总行文案含 qtyUsdMissing', () => {
  assert.equal(liqSummaryText({ count: 35, qtyUsd: 12000, qtyUsdMissing: 0, from: 1000, to: 2000 }), '1 秒内 35 笔，合计 $1.2 万')
  assert.equal(liqSummaryText({ count: 35, qtyUsd: 12000, qtyUsdMissing: 2, from: 1000, to: 2000 }), '1 秒内 35 笔，合计 $1.2 万，其中 2 笔金额未知')
  // 全部金额未知：不显示合计金额，仅注明未知条数
  assert.equal(liqSummaryText({ count: 5, qtyUsd: 0, qtyUsdMissing: 5, from: 0, to: 900 }), '1 秒内 5 笔，其中 5 笔金额未知')
  assert.equal(liqSummaryText(null), '')
})

test('basisIncomplete：阈值按天数计算（RS2：1 天 23 点不提示，7 天 37 点提示）', () => {
  assert.equal(basisIncomplete(new Array(23), 1), false)
  assert.equal(basisIncomplete(new Array(20), 1), false)
  assert.equal(basisIncomplete(new Array(19), 1), true)
  assert.equal(basisIncomplete(new Array(37), 7), true)
  assert.equal(basisIncomplete(new Array(135), 7), false)
  assert.equal(basisIncomplete([], 1), true)
  assert.equal(basisIncomplete(null, 7), true)
  assert.equal(basisIncomplete(new Array(23), undefined), true) // 缺省按 7 天
})

test('时间标签按 Asia/Shanghai 显示（RS1：UTC 05:14:43 → 北京 13:14:43）', () => {
  const ms = Date.UTC(2026, 11, 4, 5, 14, 43)
  assert.equal(liqTimeLabel(ms), '13:14:43')
  assert.equal(chartTimeLabel(ms), '12-04 13:14')
  // 跨日边界：UTC 16:00 已是北京次日
  const ms2 = Date.UTC(2026, 11, 4, 16, 0, 0)
  assert.equal(liqTimeLabel(ms2), '00:00:00')
  assert.equal(chartTimeLabel(ms2), '12-05 00:00')
})

test('数值格式化：费率 4 位百分比、年化 1 位百分比、金额万/亿', () => {
  assert.equal(fmtRatePct(0.000063), '0.0063%')
  assert.equal(fmtRatePct(-0.0003), '-0.0300%')
  assert.equal(fmtRatePct(null), '—')
  assert.equal(fmtAnnualPct(0.069), '6.9%')
  assert.equal(fmtAnnualPct(null), '—')
  assert.equal(fmtUsdAbbr(12000), '1.2 万')
  assert.equal(fmtUsdAbbr(250000000), '2.5 亿')
  assert.equal(fmtUsdAbbr(88.25), '88.25')
  assert.equal(fmtUsdAbbr(null), '—')
})
test('v4 P15: one-click perp enable fills default venue and symbols only when missing', async () => {
  const { PERP_ENABLE_SYMBOLS, perpEnableValue } = await import('./cryptoPerp.ts')
  assert.deepEqual(perpEnableValue(null), { enabled: true, venues: ['okx'], symbols: PERP_ENABLE_SYMBOLS })
  assert.deepEqual(perpEnableValue({ venues: [], symbols: [] }), { enabled: true, venues: ['okx'], symbols: PERP_ENABLE_SYMBOLS })
  assert.deepEqual(perpEnableValue({ venues: ['binance'], symbols: [] }), { enabled: true, venues: ['binance'], symbols: PERP_ENABLE_SYMBOLS })
  assert.deepEqual(perpEnableValue({ venues: ['okx', 'binance'], symbols: ['BTCUSDT'] }), { enabled: true }, 'existing choices are kept')
  const { DEFAULT_PERP_SYMBOLS } = await import('../../settings/settingsConfig.ts')
  assert.deepEqual(PERP_ENABLE_SYMBOLS, DEFAULT_PERP_SYMBOLS, 'same defaults as the settings page')
})

test('v4 P15: perp view state and insight subject', async () => {
  const { perpInsightSubject, perpViewState } = await import('./cryptoPerp.ts')
  assert.equal(perpViewState('BTCUSDT', false, ['BTCUSDT']), 'off')
  assert.equal(perpViewState('XRPUSDT', true, ['BTCUSDT']), 'symbol')
  assert.equal(perpViewState('', true, ['BTCUSDT']), 'symbol')
  assert.equal(perpViewState('BTCUSDT', true, ['BTCUSDT', 'ETHUSDT']), 'ready')
  assert.equal(perpViewState('BTCUSDT', true, null), 'symbol')
  assert.equal(perpInsightSubject('BTCUSDT', 'okx'), 'BTCUSDT:okx')
  assert.equal(perpInsightSubject('ETHUSDT', 'binance'), 'ETHUSDT:binance')
  assert.equal(perpInsightSubject('BTCUSDT', ''), 'BTCUSDT')
  assert.equal(perpInsightSubject('BTCUSDT', 'auto'), 'BTCUSDT')
})

// v8-G5
test('takerSideText / fmtFlowRatio / flowCardNote：两位小数口径，等于 1 不写占优，没数据返回空串', async () => {
  const { takerSideText, fmtFlowRatio, flowCardNote } = await import('./cryptoPerp.ts')
  assert.equal(takerSideText(1.2), '主动买入占优')
  assert.equal(takerSideText(0.8), '主动卖出占优')
  assert.equal(takerSideText(1.004), '')
  assert.equal(takerSideText(0.996), '')
  assert.equal(takerSideText(null), '')
  assert.equal(fmtFlowRatio(0.9952), '1.00')
  assert.equal(fmtFlowRatio(Number.NaN), '')
  const t = Date.UTC(2026, 11, 21, 6, 0) // 北京时间 12-21 14:00
  assert.equal(flowCardNote('taker', [{ t, ratio: 0.95 }]), '主动买入量 / 主动卖出量 · 最新 0.95 主动卖出占优 · 截至 12-21 14:00')
  assert.equal(flowCardNote('topPosition', [{ t, ratio: 1.9911 }]), '大户多头持仓 / 空头持仓 · 最新 1.99 · 截至 12-21 14:00')
  assert.equal(flowCardNote('taker', []), '')
  assert.equal(flowCardNote('taker', null), '')
})

test('fmtCoinQty：币数缩写不带货币符号，非有限值返回空串', async () => {
  const { fmtCoinQty } = await import('./cryptoPerp.ts')
  assert.equal(fmtCoinQty(3967.752), '3,967.75')
  assert.equal(fmtCoinQty(129849.976), '13.0 万')
  assert.equal(fmtCoinQty(2.5e8), '2.5 亿')
  assert.equal(fmtCoinQty(null), '')
  assert.equal(fmtCoinQty(Number.NaN), '')
  assert.ok(!/[$¥]/.test(fmtCoinQty(12345)))
})
