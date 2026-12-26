import assert from 'node:assert/strict'
import test from 'node:test'
import { alertFocus } from './alertFocusModel.ts'
import { watchTabHref, watchTarget } from './watchTarget.ts'

test('重选当前证券原样保留账户、提醒、资讯和交易区间，换股只带账户', () => {
  const href = '#/watch?kind=stock&code=600000&simAccount=2&alertLog=77&date=2026-12-01&end=2026-12-25&open=1&news=456'
  const target = watchTarget(href)
  assert.equal(watchTabHref(target, href), href)
  assert.equal(watchTabHref({ kind: 'stock', code: '600519' }, href), '#/watch?kind=stock&code=600519&simAccount=2')
  assert.equal(watchTabHref({ kind: 'index', code: '600000' }, href), '#/watch?kind=index&code=600000&simAccount=2')
  const plain = '#/watch/stock/510300'
  assert.equal(watchTabHref({ kind: 'fund', code: '510300' }, plain), plain)
})
import { alertTargetHref } from '../../alertTargetModel.ts'

test('只有 A 股和场内基金的合法日志带记录号，普通书签和其他市场不变', () => {
  for (const [kind, code] of [['stock', '000333'], ['fund', '510300']]) {
    const plain = alertTargetHref(kind, code)
    assert.equal(watchTarget(plain).alertLog, undefined)
    assert.equal(watchTarget(alertTargetHref(kind, code, 37)).alertLog, 37)
    for (const invalid of ['0', '-1', '1.5', '1e3', '9007199254740992']) assert.equal(watchTarget(plain + '&alertLog=' + invalid).alertLog, undefined)
  }
  for (const [kind, code] of [['us', 'AAPL'], ['crypto', 'BTCUSDT']]) assert.equal(alertTargetHref(kind, code, 2), alertTargetHref(kind, code))
})

const triggeredAt = Date.parse('2026-12-25T10:06:00.456+08:00')
const log = { id: 1, kind: 'stock', code: '000333', alertId: 3, metric: 'price', triggeredAt, value: 64.92, message: '原始记录 ≤65' }
const rule = { ...log, id: 3, enabled: true, op: 'lte', threshold: 65, lastTriggeredAt: triggeredAt }
const snap = { ...log, date: '2026-12-25', time: '2026-12-25 10:07:00', price: 65.4, feed: 'live' }
const check = (r = rule, s = snap, l = log, connected = true, now = triggeredAt + 60_000) => alertFocus(l, r && [r], s, connected, now)

test('同一天同一笔触发才比较，反穿和正好等于阈值分开写', () => {
  assert.deepEqual(check(), { time: '10:06', text: '触发 64.92 · 提醒价 ≤65.00', state: '已回到上方' })
  assert.equal(check(rule, { ...snap, price: 64 }).state, '仍在下方')
  assert.equal(check(rule, { ...snap, price: 65 }).state, '现价等于提醒价')
  const up = { ...rule, op: 'gte', threshold: 64 }
  assert.equal(check(up).state, '仍在上方')
  assert.equal(check(up, { ...snap, price: 63 }).state, '已回到下方')
  assert.equal(check(up, { ...snap, price: 64 }).state, '现价等于提醒价')
})

test('规则删除、停用、改价、再次触发、证券或指标不匹配都只给原文，不从原文猜方向', () => {
  const facts = { time: '10:06', text: log.message, state: '' }
  assert.deepEqual(check(null), facts)
  for (const over of [{ enabled: false }, { lastTriggeredAt: 0 }, { lastTriggeredAt: triggeredAt + 1 },
    { id: 9 }, { metric: 'rsi14' }, { kind: 'fund' }, { code: '000651' }, { op: 'gte' }]) {
    assert.deepEqual(check({ ...rule, ...over }), facts)
  }
  assert.deepEqual(check({ ...rule, metric: 'rsi14' }, snap, { ...log, metric: 'rsi14' }), facts)
  assert.deepEqual(check(rule, snap, log, false), facts)
  assert.deepEqual(check(rule, null), facts)
  for (const over of [{ halted: true }, { open: 0, volume: 0 }, { suspect: true }, { price: 0 }, { feed: 'slow' }, { code: '000651' },
    { time: '2026-12-25 10:05:59' }, { date: '2026-12-24' }]) assert.deepEqual(check(rule, { ...snap, ...over }), facts)
  assert.deepEqual(check(rule, snap, log, true, Date.parse('2026-12-25T16:00Z')), { ...facts, time: '12-25 10:06' })
})
