import assert from 'node:assert/strict'
import test from 'node:test'
import { spotAlertQuote, alertMetricsFor, alertTargetHref, batchQuotable, PASSED_TIP, stalledNote, PRICE_PRESETS, presetLabel, presetOp, presetThreshold, priceDigits, quoteText, triggerDistance, usAlertQuote, usWatchLine, US_SESSION_NOTE } from './alertTargetModel.ts'

test('加密弹窗使用同一默认现货的 24 小时涨跌，异源、缺数或陈旧不补零', () => {
  const quote = { price: 1234, source: 'okx', changePct: null }
  const item = { symbol: 'BTCUSDT', last: 1233, pct24h: -2.34 }
  const snap = { venue: 'okx', tickersAt: 1, stale: false, items: [item] }
  assert.deepEqual(spotAlertQuote('BTCUSDT', snap, quote), { price: 1234, changePct: -2.34 })
  assert.equal(spotAlertQuote('BTCUSDT', { ...snap, venue: 'binance' }, quote), quote)
  assert.equal(spotAlertQuote('ETHUSDT', snap), undefined)
  assert.equal(spotAlertQuote('BTCUSDT', { ...snap, stale: true }, quote), quote)
  assert.equal(spotAlertQuote('BTCUSDT', { ...snap, items: [{ ...item, pct24h: 0 }] }).changePct, 0)
  assert.equal(spotAlertQuote('BTCUSDT', { ...snap, tickersAt: 0 }), undefined)
})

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
  assert.equal(alertTargetHref('crypto', 'BTCUSDT'), '#/markets/crypto?symbol=BTCUSDT&venue=auto&market=spot')
  assert.equal(alertTargetHref('stock', 'bad'), '')
  // v8-G4：美股有了告警链路，进美股页（原来这里断言美股没有去处）。
  assert.equal(alertTargetHref('us', 'AAPL'), '#/us?code=AAPL')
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

// ---- v8-G4：美股价格告警 ----

test('US alerts: only price and day change, cents ticks, US page links', () => {
  assert.deepEqual(alertMetricsFor('us'), ['price', 'change_pct'])
  assert.deepEqual(alertMetricsFor('stock'), ['price', 'change_pct', 'pe_pct', 'rsi14'])
  assert.deepEqual(alertMetricsFor('crypto'), ['price', 'change_pct', 'rsi14'])
  assert.equal(priceDigits('us', 231.5), 2)
  assert.equal(priceDigits('us', 0.51), 4)
  assert.equal(presetThreshold('us', 200, -5), 190)
  assert.equal(presetThreshold('us', 0.5, 3), 0.515)
  assert.match(alertTargetHref('us', 'AAPL'), /^#\/us.*code=AAPL/)
  assert.match(alertTargetHref('us', 'BRK.B'), /code=BRK\.B/)
  assert.equal(alertTargetHref('us', '^GSPC'), '')
  assert.equal(alertTargetHref('us', 'aapl'), '')
  assert.match(US_SESSION_NOTE, /仅美股常规时段监控（北京 22:30–05:00，夏令时 21:30–04:00）/)
})

test('US quote for alerts: pct is already a percent; closed session reads 收盘, never 午休', () => {
  const q = usAlertQuote({ price: 231.5, prevClose: 240, pct: -3.54, session: 'regular' })
  assert.deepEqual(q, { price: 231.5, changePct: -3.54, trading: true })
  assert.equal(quoteText('us', q), '现价 231.50（−3.54%）')
  const closed = usAlertQuote({ price: 231.5, prevClose: 240, pct: -3.54, session: 'closed' })
  assert.equal(quoteText('us', closed), '收盘 231.50（−3.54%）')
  assert.equal(usAlertQuote({ price: 231.5, pct: 0, session: 'regular' }).changePct, null)
  assert.equal(usAlertQuote({ price: 0, pct: 0 }), undefined)
  assert.equal(usAlertQuote(null), undefined)
  assert.equal(triggerDistance({ kind: 'us', metric: 'change_pct', op: 'lte', threshold: -5 }, q).distance, '距触发 −1.5 个百分点')
})

test('US rule watch line: paused and stale are warnings, closed is muted, watching says nothing extra', () => {
  assert.deepEqual(usWatchLine({ state: 'paused', message: '已暂停：美股插件未运行' }), { text: '已暂停：美股插件未运行', tone: 'warn' })
  assert.deepEqual(usWatchLine({ state: 'stale', message: '美股报价暂时取不到 · 上次取到 北京 23:20' }), { text: '美股报价暂时取不到 · 上次取到 北京 23:20', tone: 'warn' })
  assert.equal(usWatchLine({ state: 'closed', message: '休市中，开盘后自动监控' }).tone, 'muted')
  assert.deepEqual(usWatchLine({ state: 'waiting', message: '今晚尚未收到实时报价 · 报价停在 美东 12-18 15:59' }), { text: '今晚尚未收到实时报价 · 报价停在 美东 12-18 15:59', tone: 'muted' })
  assert.equal(usWatchLine({ state: 'watching', message: '监控中' }), null)
  assert.equal(usWatchLine(undefined), null)
})
