import test from 'node:test'
import assert from 'node:assert/strict'
import { eventDateText, eventSourceLabel, eventTypeLabel, eventTypeOptions, filterEvents, sortEvents, syncSummary } from './eventCalendarView.ts'
import { requestTimeoutMs, LONG_TIMEOUT_MS } from './api/timeouts.ts'

const items = [
  { id: 1, code: '600519', type: 'lockup', title: '限售解禁', date: '2027-01-05' },
  { id: 2, code: '600519', type: 'earnings_forecast', title: '业绩预告', date: '2026-12-02' },
  { id: 3, series: 'fed', title: '议息', start: '2026-12-10T00:00:00Z' },
  { id: 4, code: '000001', type: 'custom_csv', title: '自定义', date: '2026-12-03' },
]

test('事件类型标签与筛选', () => {
  assert.equal(eventTypeLabel(items[0]), '限售解禁')
  assert.equal(eventTypeLabel(items[2]), '预测市场')
  assert.equal(eventTypeLabel(items[3]), 'custom_csv')
  const options = eventTypeOptions(items)
  assert.deepEqual(options.map((o) => o.value), ['all', 'earnings_forecast', 'lockup', 'polymarket', 'custom_csv'])
  assert.equal(options[0].label, '全部（4）')
  assert.equal(filterEvents(items, 'lockup').length, 1)
  assert.equal(filterEvents(items, 'polymarket')[0].id, 3)
  assert.equal(filterEvents(items, 'all').length, 4)
  assert.deepEqual(sortEvents(items).map((i) => i.id), [2, 4, 3, 1])
  // 排序返回新数组，不原地修改 React 状态（原 settingsConfig 源码匹配用例）。
  assert.deepEqual(items.map((i) => i.id), [1, 2, 3, 4])
  assert.notEqual(sortEvents(items), items)
  assert.deepEqual(sortEvents(null), [])
  assert.deepEqual(eventTypeOptions([]), [{ value: 'all', label: '全部（0）' }])
})

test('同步摘要如实列出失败子源', () => {
  assert.equal(syncSummary({ scope: 'watchlist', codes: 3, inserted: 5, kinds: [{ kind: 'lockup', label: '限售解禁', inserted: 5 }, { kind: 'institution_survey', label: '机构调研', error: 'http 403' }] }),
    '同步完成：新增 5 条事件（1 类成功，机构调研失败），覆盖自选与持仓 3 只')
  assert.equal(syncSummary({ scope: 'market', inserted: 0, kinds: [{ kind: 'lockup', label: '限售解禁' }] }), '同步完成：新增 0 条事件（1 类成功）')
  assert.equal(syncSummary({ message: '自选与持仓为空，未发起联网请求', kinds: [] }), '自选与持仓为空，未发起联网请求')
  assert.equal(syncSummary(null), '')
})

test('事件同步走长超时', () => {
  assert.equal(requestTimeoutMs('/api/events/sync'), LONG_TIMEOUT_MS)
})

test('eventSourceLabel：内部来源标识换成中文（v4 P16）', () => {
  assert.equal(eventSourceLabel({ source: 'eastmoney_events' }), '东财事件')
  assert.equal(eventSourceLabel({ source: 'local' }), '本地（分红记录）')
  assert.equal(eventSourceLabel({ source: 'csv' }), 'CSV 导入')
  assert.equal(eventSourceLabel({ series: 'btc-up-or-down' }), 'Polymarket')
  assert.equal(eventSourceLabel({ source: '巨潮资讯' }), '巨潮资讯')
  assert.equal(eventSourceLabel({}), '')
  assert.equal(eventSourceLabel(null), '')
})

test('v8-G3: US earnings rows show the US Eastern date, link to the US page and get their own type label', async () => {
  const { eventDateText, eventTypeLabel: label } = await import('./eventCalendarView.ts')
  const { eventQuoteHref: eventSecurityHref } = await import('./eventCalendarRecent.ts')
  const us = { id: 'us:AAPL:2027-01-28', kind: 'us', code: 'AAPL', name: '苹果', type: 'us_earnings', title: '财报 · 美东 01-28 盘后（北京 01-29 清晨）· 预估', date: '2027-01-29', dateLabel: '美东 01-28', source: 'Yahoo' }
  assert.equal(eventDateText(us, '2027-01-29'), '美东 01-28')
  assert.equal(eventDateText({ ...us, dateLabel: undefined }, '2027-01-29'), '2027-01-29')
  assert.equal(eventDateText({ id: 1, kind: 'stock', code: '600519', title: 'x', date: '2027-01-29' }, '2027-01-29'), '2027-01-29')
  assert.equal(label(us), '美股财报')
  assert.match(eventSecurityHref(us), /^#\/us\?code=AAPL$/)
  assert.equal(eventSecurityHref({ kind: 'us', code: '600519' }), '')
  assert.match(eventSecurityHref({ kind: 'stock', code: '600519' }), /600519/)
  assert.match(eventSecurityHref({ code: '600519' }), /600519/)
  assert.equal(eventSecurityHref({ kind: 'polymarket', code: 'x' }), '')
})

test('解禁有交易日历才显示倒计时', () => {
  const dateLabel = '2026-12-28 · 1 个交易日后'
  assert.equal(eventDateText({ type: 'lockup', dateLabel }, '2026-12-28'), dateLabel)
  assert.equal(eventDateText({ type: 'lockup' }, '2026-12-28'), '2026-12-28')
})

test('财报预约与业绩预告分开，周六披露提示前一交易日', () => {
  const dateLabel = '2026-10-31 · 前一交易日 10-30'
  assert.equal(eventTypeLabel({ type: 'appointment' }), '财报预约')
  assert.equal(eventTypeLabel({ type: 'report_published' }), '财报披露')
  assert.equal(eventDateText({ type: 'appointment', dateLabel }, '2026-10-31'), dateLabel)
  assert.equal(eventDateText({ type: 'report_published', dateLabel }, '2026-10-31'), '2026-10-31')
})
