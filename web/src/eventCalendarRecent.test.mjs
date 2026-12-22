import assert from 'node:assert/strict'
import test from 'node:test'
import { eventQuoteHref, recentPastEvents } from './eventCalendarRecent.ts'

const ev = (id, date, extra = {}) => ({ id, code: '600519', kind: 'stock', type: 'earnings', title: `#${id}`, date, ...extra })

test('recent past events cover the last 14 days, newest first', () => {
  const items = [
    ev(1, '2026-12-06'), // 15 天前，不算
    ev(2, '2026-12-07'),
    ev(3, '2026-12-18'),
    ev(4, '2026-12-21'), // 今天，不算（今天的在“今天以后”里）
    ev(5, '2026-12-25'),
    ev(6, ''),
    { id: 7, title: 'pm', series: 'fed', start: '2026-12-15T00:00:00Z' }, // 预测市场
  ]
  assert.deepEqual(recentPastEvents(items, '2026-12-21').map((x) => x.id), [3, 2])
  assert.deepEqual(recentPastEvents([], '2026-12-21'), [])
  assert.deepEqual(recentPastEvents(items, 'bad'), [])
})

test('calendar securities link to the watch page', () => {
  assert.equal(eventQuoteHref({ kind: 'stock', code: '600519' }), '#/watch?kind=stock&code=600519')
  assert.equal(eventQuoteHref({ kind: 'fund', code: '510300' }), '#/watch?kind=fund&code=510300')
  assert.equal(eventQuoteHref({ code: '000001' }), '#/watch?kind=stock&code=000001')
  assert.equal(eventQuoteHref({ kind: 'us', code: 'AAPL' }), '#/us?code=AAPL') // v8-G3：美股财报进美股页
  assert.equal(eventQuoteHref({ kind: 'us', code: '600519' }), '')
  assert.equal(eventQuoteHref({ kind: 'stock' }), '')
})
