import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'

const { compactSummary } = await import('./storageCompactText.ts')
const done = (report) => compactSummary({ state: 'done', report: { beforeBytes: 0, afterBytes: 0, savedBytes: 0, elapsedMs: 0, ...report } })

test('整理空间：没整理过不显示，正在整理写已用时间', () => {
  assert.equal(compactSummary(null), null)
  assert.equal(compactSummary({ state: '' }), null)
  const now = Date.parse('2026-12-24T02:03:30Z')
  assert.match(compactSummary({ state: 'running', startedAt: '2026-12-24T02:00:00Z' }, now).text, /正在后台整理，已用 3 分 30 秒/)
})

test('整理空间：写明这次对行情库做了什么', () => {
  assert.match(done({ market: 'clustered', savedBytes: 757330152, elapsedMs: 641846 }).text, /换成更省空间的存法，释放 722\.2 MB，用时 10 分 42 秒/)
  assert.match(done({ market: 'vacuumed', savedBytes: 5e8, elapsedMs: 3000 }).text, /空闲空间已收回/)
  const skipped = done({ market: 'skipped', elapsedMs: 200 })
  assert.match(skipped.text, /没有重写.*没有多出可用空间，用时 1 秒/)
  assert.equal(skipped.failed, false)
  assert.doesNotMatch(done({ market: 'checkpoint' }).text, /行情库/)
})

test('整理空间：没做成时显示原因', () => {
  assert.deepEqual(compactSummary({ state: 'failed', error: '磁盘空间不够，还差 1.9 GB' }), { failed: true, text: '磁盘空间不够，还差 1.9 GB' })
  assert.match(compactSummary({ state: 'failed' }).text, /没有做完/)
})
