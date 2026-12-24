import test from 'node:test'
import assert from 'node:assert/strict'
import { factorAsOfText, factorWaitText, nextFactorPoll, PENDING_POLL_MAX, POLL_MAX } from './factorsModel.ts'

test('v7-W5: the as-of line names the data date and whether the latest period is still being computed', () => {
  assert.equal(factorAsOfText({ asOf: '2026-12-18' }), '基于 12-18 的数据')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: true }), '基于 12-17 的数据 · 正在更新最新一期')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: true }, true), '基于 12-17 的数据 · 最新一期还在计算，稍后点刷新')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: false, updateError: '最新一期没有算出来，稍后再试' }), '基于 12-17 的数据 · 最新一期没有算出来，稍后再试')
  assert.equal(factorAsOfText({ asOf: '' }), '')
  assert.equal(factorAsOfText({}), '')
})

test('v9: 排队时写明在等什么，等久了写已经等了多久', () => {
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: true, queuedBehind: '多因子回测' }), '基于 12-17 的数据 · 最新一期在排队，等前面的多因子回测算完')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: true, queuedBehind: '多因子回测' }, true), '基于 12-17 的数据 · 最新一期还在计算，稍后点刷新')
  assert.equal(factorWaitText(null), '')
  assert.equal(factorWaitText({ stale: true, updating: true, queuedBehind: '因子研究' }), '')
  assert.equal(factorWaitText({ pending: true, updating: true, waitedSec: 2 }), '')
  assert.equal(factorWaitText({ pending: true, updating: true, waitedSec: 42 }), '已等 42 秒')
  assert.equal(factorWaitText({ pending: true, updating: true, waitedSec: 2, queuedBehind: '多因子回测' }), '前面还有一份多因子回测在算，这一份在排队')
  assert.equal(factorWaitText({ pending: true, updating: true, waitedSec: 75, queuedBehind: '因子研究' }), '前面还有一份因子研究在算，这一份在排队，已等 1 分 15 秒')
})

test('v9: 等第一份结果和等最新一期分开计数，等久了拿到旧结果照样接着问', () => {
  const pending = { pending: true, updating: true }
  const stale = { stale: true, updating: true }
  let polls = { pending: 0, stale: 0 }
  for (let i = 0; i < POLL_MAX + 5; i++) {
    const next = nextFactorPoll(pending, polls)
    assert.equal(next.again, true)
    polls = next.polls
  }
  assert.deepEqual(nextFactorPoll(stale, polls), { again: true, polls: { pending: POLL_MAX + 5, stale: 1 } })
  assert.equal(nextFactorPoll(stale, { pending: 0, stale: POLL_MAX }).again, false)
  assert.equal(nextFactorPoll(pending, { pending: PENDING_POLL_MAX, stale: 0 }).again, false)
  assert.equal(nextFactorPoll({ stale: true, updating: false, updateError: 'x' }, { pending: 0, stale: 0 }).again, false)
  assert.equal(nextFactorPoll({ stale: false }, { pending: 3, stale: 0 }).again, false)
})
