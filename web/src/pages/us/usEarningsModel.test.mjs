import assert from 'node:assert/strict'
import test from 'node:test'
import { EARNINGS_MAX_POLLS, earningsBadgeTone, earningsShouldPoll } from './usEarningsModel.ts'

const day = (daysUntil) => ({ date: '2027-01-28', timing: 'amc', estimated: true, daysUntil, etLabel: '美东 01-28 盘后' })

test('v8-G3: badge tone — no badge → hidden; failed and within 7 days → warn; 8–14 days → muted', () => {
  assert.equal(earningsBadgeTone(null), null)
  assert.equal(earningsBadgeTone({ code: 'AAPL', status: 'ok', next: day(20) }), null)
  assert.equal(earningsBadgeTone({ code: 'QQQ', status: 'none' }), null)
  assert.equal(earningsBadgeTone({ code: 'AAPL', status: 'ok', next: day(5), badge: '5 天后财报 · 预估' }), 'warn')
  assert.equal(earningsBadgeTone({ code: 'AAPL', status: 'ok', next: day(12), badge: '12 天后财报' }), 'muted')
  assert.equal(earningsBadgeTone({ code: 'AAPL', status: 'failed', failed: true, badge: '财报日暂时取不到' }), 'warn')
  assert.equal(earningsBadgeTone({ code: 'AAPL', status: 'failed', failed: true, next: day(30), badge: '财报日暂时取不到 · 上次取到 01-28（预估）' }), 'warn')
})

test('v8-G3: refetch only while the host is fetching in the background, at most a few times', () => {
  assert.equal(earningsShouldPoll({ code: 'MSFT', status: '', ensuring: true }, 0), true)
  assert.equal(earningsShouldPoll({ code: 'MSFT', status: 'pending' }, 1), true)
  assert.equal(earningsShouldPoll({ code: 'MSFT', status: 'pending', next: day(3) }, 1), false)
  assert.equal(earningsShouldPoll({ code: 'MSFT', status: 'ok' }, 0), false)
  assert.equal(earningsShouldPoll({ code: 'MSFT', status: 'failed', failed: true }, 0), false)
  assert.equal(earningsShouldPoll({ code: 'MSFT', status: '', ensuring: true }, EARNINGS_MAX_POLLS), false)
  assert.equal(earningsShouldPoll(null, 0), false)
})
