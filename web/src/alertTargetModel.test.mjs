import assert from 'node:assert/strict'
import test from 'node:test'
import { alertTargetHref, batchQuotable, PASSED_TIP, stalledNote, PRICE_PRESETS, presetLabel, presetOp, presetThreshold, priceDigits, quoteText, triggerDistance } from './alertTargetModel.ts'

test('preset thresholds round to the instrument tick', () => {
  assert.equal(presetThreshold('stock', 1519, 3), 1564.57)
  assert.equal(presetThreshold('stock', 1519, -5), 1443.05)
  assert.equal(presetThreshold('fund', 4.076, 5), 4.28)
  assert.equal(presetThreshold('fund', 4.076, -3), 3.954)
  assert.equal(presetThreshold('crypto', 90000, 8), 97200)
  assert.equal(presetThreshold('crypto', 0.123456, 3), 0.12715968)
  assert.equal(presetThreshold('stock', 0, 3), null)
  assert.equal(presetThreshold('stock', Number.NaN, 3), null)
})

test('preset labels and directions', () => {
  assert.deepEqual(PRICE_PRESETS.map(presetLabel), ['+3%', '+5%', '−3%', '−5%', '−8%'])
  assert.equal(presetOp(5), 'gte')
  assert.equal(presetOp(-3), 'lte')
  assert.equal(priceDigits('crypto', 2.5), 4)
})

test('quote text shows price and signed change', () => {
  assert.equal(quoteText('stock', { price: 1519, changePct: 0.17 }), '现价 1,519.00（+0.17%）')
  assert.equal(quoteText('fund', { price: 4.076, changePct: -1.2 }), '现价 4.076（−1.20%）')
  assert.equal(quoteText('crypto', { price: 90000, changePct: null }), '现价 90,000.00')
  assert.equal(quoteText('stock', { price: 1519, changePct: 0.17, trading: false }), '收盘 1,519.00（+0.17%）')
})

test('distance to a price trigger', () => {
  const rule = { kind: 'stock', metric: 'price', op: 'gte', threshold: 1550 }
  assert.deepEqual(triggerDistance(rule, { price: 1519, changePct: 0.2 }), { current: '现价 1,519.00', distance: '距触发 +2.0%', state: 'far' })
  assert.equal(triggerDistance(rule, { price: 1540, changePct: 0 }).state, 'near')
  assert.deepEqual(triggerDistance(rule, { price: 1560, changePct: 0 }), { current: '现价 1,560.00', distance: '已越过阈值', state: 'passed', tip: PASSED_TIP })
  const stop = { kind: 'stock', metric: 'price', op: 'lte', threshold: 1450 }
  assert.equal(triggerDistance(stop, { price: 1519, changePct: 0 }).distance, '距触发 −4.5%')
})

test('distance to a change-percent trigger is in points', () => {
  const rule = { kind: 'stock', metric: 'change_pct', op: 'gte', threshold: 5 }
  assert.deepEqual(triggerDistance(rule, { price: 10, changePct: 1.2 }), { current: '现涨跌 +1.20%', distance: '距触发 +3.8 个百分点', state: 'far' })
  assert.equal(triggerDistance(rule, { price: 10, changePct: null }), null)
  const drop = { kind: 'stock', metric: 'change_pct', op: 'lte', threshold: -3 }
  assert.equal(triggerDistance(drop, { price: 10, changePct: -2.5 }).distance, '距触发 −0.5 个百分点')
})

test('close-only metrics and missing quotes give no distance', () => {
  assert.equal(triggerDistance({ kind: 'stock', metric: 'rsi14', op: 'gte', threshold: 70 }, { price: 10, changePct: 1 }), null)
  assert.equal(triggerDistance({ kind: 'stock', metric: 'price', op: 'gte', threshold: 10 }, undefined), null)
})

test('alert targets link to the watch or crypto page', () => {
  assert.equal(alertTargetHref('stock', '600519'), '#/watch?kind=stock&code=600519')
  assert.equal(alertTargetHref('fund', '510300'), '#/watch?kind=fund&code=510300')
  assert.equal(alertTargetHref('crypto', 'BTCUSDT'), '#/markets/crypto?symbol=BTCUSDT')
  assert.equal(alertTargetHref('stock', 'bad'), '')
  assert.equal(alertTargetHref('us', 'AAPL'), '')
})

test('outside trading hours the price reads as close', () => {
  const rule = { kind: 'stock', metric: 'price', op: 'gte', threshold: 1550 }
  assert.equal(triggerDistance(rule, { price: 1519, changePct: 0.2, trading: false }).current, '收盘 1,519.00')
  const pct = { kind: 'stock', metric: 'change_pct', op: 'gte', threshold: 5 }
  assert.equal(triggerDistance(pct, { price: 10, changePct: 1.2, trading: false }).current, '收盘涨跌 +1.20%')
})

test('batch quotes only for rules whose kind the endpoint can tell apart', () => {
  assert.equal(batchQuotable({ kind: 'stock', code: '600519' }), true)
  assert.equal(batchQuotable({ kind: 'fund', code: '510300' }), true)
  // 000300：接口会按深市股票取价，规则是指数（或别的类别）时不显示现价。
  assert.equal(batchQuotable({ kind: 'index', code: '000300' }), false)
  assert.equal(batchQuotable({ kind: 'fund', code: '000300' }), false)
  assert.equal(batchQuotable({ kind: 'stock', code: '510300' }), false)
  assert.equal(batchQuotable({ kind: 'crypto', code: 'BTCUSDT' }), false)
})

test('tiny gaps keep one more decimal instead of reading 0.0', () => {
  const rule = { kind: 'stock', metric: 'price', op: 'gte', threshold: 54.17 }
  assert.equal(triggerDistance(rule, { price: 54.15, changePct: 0.8 }).distance, '距触发 +0.04%')
  const pct = { kind: 'stock', metric: 'change_pct', op: 'gte', threshold: 0.45 }
  assert.equal(triggerDistance(pct, { price: 18, changePct: 0.42 }).distance, '距触发 +0.03 个百分点')
})

test('stream outage marks the dialog price with the time it stopped', () => {
  assert.equal(stalledNote('connected', '2026-12-21 10:41:07'), '')
  assert.equal(stalledNote('connecting', '2026-12-21 10:41:07'), '', '第一次连接不算中断')
  assert.equal(stalledNote('reconnecting', '2026-12-21 10:41:07'), '推送中断，价格停在 10:41:07')
  assert.equal(stalledNote('offline', undefined), '推送中断，正在重连')
})

test('lunch break reads as 午休, not 收盘', () => {
  assert.equal(quoteText('stock', { price: 12.22, changePct: 0.25, trading: false, time: '2026-12-21 11:30:00' }), '午休 12.22（+0.25%）')
  assert.equal(quoteText('stock', { price: 12.22, changePct: 0.25, trading: false, time: '2026-12-21 15:00:03' }), '收盘 12.22（+0.25%）')
  assert.equal(quoteText('stock', { price: 12.22, changePct: 0.25, trading: false }), '收盘 12.22（+0.25%）')
  const pct = { kind: 'stock', metric: 'change_pct', op: 'gte', threshold: 5 }
  assert.equal(triggerDistance(pct, { price: 10, changePct: 1.2, trading: false, time: '2026-12-21 12:10:00' }).current, '午休涨跌 +1.20%')
})
