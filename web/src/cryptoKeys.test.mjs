import assert from 'node:assert/strict'
import test from 'node:test'
import { cryptoBottomTab, cryptoChartIntervals, cryptoHeadStamp, onDemandInterval, resonancePick } from './cryptoKeys.ts'

// 2026-12-21 09:27:13 北京 = 01:27:13 UTC
const now = Date.UTC(2026, 11, 21, 1, 27, 13)
const hour = 3_600_000

test('v7-W2：有实时价时报价头写实时价的时间，不写最后一根已收盘 K 线的开盘时间', () => {
  const got = cryptoHeadStamp({ tickTime: new Date(now).toISOString(), lastT: Date.UTC(2026, 11, 21, 0, 0), intervalMs: hour, now })
  assert.equal(got.text, '最新 12-21 09:27:13 北京')
  assert.match(got.title, /实时推流/)
})

test('v7-W2：没有实时价时写最后一根 K 线的收盘时间，不超过现在', () => {
  // 08:00 那根 1 小时 K 线 09:00 收盘
  assert.equal(cryptoHeadStamp({ tickTime: null, lastT: Date.UTC(2026, 11, 21, 0, 0), intervalMs: hour, now }).text, 'K 线至 12-21 09:00 北京')
  // 最后一根还没收盘（09:00 开盘）：截到现在
  assert.equal(cryptoHeadStamp({ lastT: Date.UTC(2026, 11, 21, 1, 0), intervalMs: hour, now }).text, 'K 线至 12-21 09:27 北京')
  // 实时时间解析不了时按 K 线
  assert.equal(cryptoHeadStamp({ tickTime: 'bad', lastT: Date.UTC(2026, 11, 21, 0, 0), intervalMs: hour, now }).text, 'K 线至 12-21 09:00 北京')
  assert.deepEqual(cryptoHeadStamp({ intervalMs: hour, now }), { text: '', title: '' })
})

test('v7-W2：下方面板页签——永续没开时只有归档状态（不放开启引导），开了按用户选的、默认合约指标', () => {
  assert.equal(cryptoBottomTab(null, true), 'perp')
  assert.equal(cryptoBottomTab('archive', true), 'archive')
  assert.equal(cryptoBottomTab(null, false), 'archive')
  assert.equal(cryptoBottomTab('perp', false), 'archive')
})

test('v7-W2：工具条补上 4 小时，按周期从短到长排', () => {
  assert.deepEqual(cryptoChartIntervals(['1m', '5m', '15m', '1h', '1d']), ['1m', '5m', '15m', '1h', '4h', '1d'])
  assert.deepEqual(cryptoChartIntervals(['1h', '4h', '1d']), ['1h', '4h', '1d'])
  assert.deepEqual(cryptoChartIntervals(['1d']), ['4h', '1d'])
  assert.deepEqual(cryptoChartIntervals([]), [])
})

test('v7-W2：共振只有主图周期里有的才能点', () => {
  assert.deepEqual(resonancePick('1h', ['1m', '1h', '1d']), { ok: true, reason: '' })
  assert.equal(resonancePick('4h', cryptoChartIntervals(['1m', '1h', '1d'])).ok, true)
  const no = resonancePick('15m', ['1h', '4h', '1d'])
  assert.equal(no.ok, false)
  assert.match(no.reason, /工具条/)
})

test('v7-W2：归档表里不在同步周期里的（如 4 小时）标“按需拉取”', () => {
  const sync = ['15m', '1h', '1d']
  assert.equal(onDemandInterval('4h', sync), true)
  assert.equal(onDemandInterval('1h', sync), false)
  // 还没读到同步周期时不标
  assert.equal(onDemandInterval('4h', []), false)
})
