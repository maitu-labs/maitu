import assert from 'node:assert/strict'
import test from 'node:test'
import { JOB_FINISHED_EVENT, jobFinishedDetail, jobFinishQuiet, jobFinishShouldReload, jobFinishToast, jobFinishTransition } from './jobEvents.ts'

const job = (id, state, kind = 'sync-fast') => ({ id, kind, state })

test('first poll never reports a finish, even if the last job is already done', () => {
  assert.equal(jobFinishTransition(undefined, job(3, 'done')), null)
  assert.equal(jobFinishTransition(undefined, job(3, 'running')), null)
  assert.equal(jobFinishTransition(undefined, null), null)
})

test('running → finished for the same job id is reported once', () => {
  const finished = job(4, 'done')
  assert.equal(jobFinishTransition(job(4, 'running'), finished), finished)
  assert.equal(jobFinishTransition(finished, job(4, 'done')), null, 'already finished stays silent')
  assert.equal(jobFinishTransition(job(4, 'running'), job(4, 'running')), null)
  for (const state of ['failed', 'partial', 'canceled']) {
    assert.equal(jobFinishTransition(job(4, 'running'), job(4, state))?.state, state)
  }
})

test('a newer job that started and finished between two polls is reported', () => {
  assert.equal(jobFinishTransition(job(4, 'done'), job(5, 'done'))?.id, 5)
  assert.equal(jobFinishTransition(job(4, 'running'), job(5, 'failed'))?.id, 5)
  assert.equal(jobFinishTransition(null, job(1, 'done'))?.id, 1)
  assert.equal(jobFinishTransition(job(5, 'done'), job(4, 'done')), null, 'older ids are ignored')
  assert.equal(jobFinishTransition(job(4, 'running'), null), null)
})

test('finish toast and event payload describe the outcome', () => {
  assert.deepEqual(jobFinishToast(job(1, 'done'), '同步今日数据'), { kind: 'success', message: '同步今日数据已完成' })
  assert.equal(jobFinishToast(job(1, 'failed'), 'X').kind, 'error')
  assert.equal(jobFinishToast(job(1, 'partial'), 'X').kind, 'warn')
  assert.equal(jobFinishToast(job(1, 'canceled'), 'X').kind, 'info')
  assert.deepEqual(jobFinishedDetail({ ...job(7, 'partial'), log: ['x'] }), { id: 7, kind: 'sync-fast', state: 'partial' })
  assert.equal(jobFinishedDetail(job(7, 'running')), null)
  assert.equal(JOB_FINISHED_EVENT, 'mt-job-finished')
})

test('pages reload after every non-failed finish', () => {
  assert.equal(jobFinishShouldReload({ state: 'done' }), true)
  assert.equal(jobFinishShouldReload({ state: 'partial' }), true)
  assert.equal(jobFinishShouldReload({ state: 'canceled' }), true)
  assert.equal(jobFinishShouldReload({ state: 'failed' }), false)
  assert.equal(jobFinishShouldReload(undefined), false)
})

test('full-market backfill slices finish quietly; other init phases still toast', () => {
  assert.equal(jobFinishQuiet(job(1, 'done', 'init-stocks')), true)
  assert.equal(jobFinishQuiet(job(1, 'done', 'init-history')), true, 'the second pass runs in slices too')
  assert.equal(jobFinishQuiet(job(1, 'partial', 'init-stocks')), false, 'problems are still reported')
  assert.equal(jobFinishQuiet(job(1, 'done', 'init-core')), false)
  assert.equal(jobFinishQuiet(job(1, 'done')), false)
})

test('后台订正结束不触发页面刷新，手动估值保持原样', () => {
  for (const state of ['done', 'failed', 'canceled', 'partial']) {
    const slice = job(3, state, 'valuation-history')
    assert.equal(jobFinishTransition(job(3, 'running', slice.kind), slice), null)
    assert.equal(jobFinishTransition(job(2, 'done'), slice), null)
  }
  const manual = job(4, 'done', 'valuation')
  assert.equal(jobFinishTransition(job(4, 'running', manual.kind), manual), manual)
})
