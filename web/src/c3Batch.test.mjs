import test from 'node:test'
import assert from 'node:assert/strict'
import { metricOptions, normalizeCondition, opsFor, isPerpMetric, perpAlertPreset, describeCondition } from './compositeConditions.ts'
import { normalizeCryptoSymbol, cryptoTarget, cryptoRuleIssues } from './pages/strategy/backtest/cryptoTarget.ts'

test('永续指标只对加密交易对可选，共振信号阈值决定比较符', () => {
  const crypto = { kind: 'crypto', code: 'BTCUSDT', metric: 'price', op: 'gte', threshold: 0 }
  const options = metricOptions(crypto).map(([v]) => v)
  for (const m of ['funding_annual', 'oi_growth_24h', 'basis_pct', 'perp_signal']) {
    assert.ok(options.includes(m), m)
    assert.ok(isPerpMetric(m))
    assert.ok(!metricOptions({ ...crypto, kind: 'stock' }).some(([v]) => v === m), `${m} not for stock`)
  }
  assert.ok(!opsFor('funding_annual').includes('cross_up'))
  const freeze = normalizeCondition({ ...crypto, metric: 'perp_signal', threshold: -1, op: 'gte' })
  assert.equal(freeze.op, 'lte')
  const hot = normalizeCondition({ ...crypto, metric: 'perp_signal', threshold: 5 })
  assert.equal(hot.threshold, 1)
  assert.equal(hot.op, 'gte')
  assert.equal(normalizeCondition({ ...crypto, metric: 'price', venue: 'okx' }).venue, undefined)
  assert.match(describeCondition({ ...crypto, metric: 'basis_pct', op: 'gte', threshold: 0.2, venue: 'binance' }), /币安 永续期现基差/)
})

test('永续面板预填规则：过热 / 冰点各两条永续条件', () => {
  const hot = perpAlertPreset('BTCUSDT', 'okx')
  assert.equal(hot.conditions.length, 2)
  assert.ok(hot.conditions.every((c) => c.kind === 'crypto' && c.venue === 'okx' && isPerpMetric(c.metric)))
  assert.deepEqual(hot.conditions.map((c) => [c.metric, c.op, c.threshold]), [['perp_signal', 'gte', 1], ['funding_annual', 'gte', 30]])
  const cold = perpAlertPreset('ETHUSDT', 'binance', 'freeze')
  assert.deepEqual(cold.conditions.map((c) => [c.metric, c.op, c.threshold]), [['perp_signal', 'lte', -1], ['funding_annual', 'lte', -30]])
})

test('加密回测标的：交易对规整、市场默认现货、A 股专属规则提示', () => {
  assert.equal(normalizeCryptoSymbol('btc-usdt'), 'BTCUSDT')
  assert.equal(normalizeCryptoSymbol('比特币'), '')
  assert.deepEqual(cryptoTarget('eth/usdt', 'okx', 'perp'), { kind: 'crypto', code: 'ETHUSDT', name: 'ETHUSDT OKX 永续', venue: 'okx', market: 'perp' })
  assert.equal(cryptoTarget('BTCUSDT', 'ftx', 'x').market, 'spot')
  assert.equal(cryptoTarget('BTCUSDT', 'ftx').venue, undefined)
  assert.deepEqual(cryptoRuleIssues({ target: { kind: 'crypto', code: 'BTCUSDT', name: '' }, buyRules: [{ type: 'rsi' }, { type: 'pe' }, { type: 'thermo' }], sellRules: [{ type: 'thermo' }] }), ['PE', '大盘温度'])
  assert.deepEqual(cryptoRuleIssues({ target: { kind: 'stock', code: '600000', name: '' }, buyRules: [{ type: 'pe' }], sellRules: [] }), [])
})
