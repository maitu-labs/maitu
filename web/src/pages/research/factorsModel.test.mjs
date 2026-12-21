import test from 'node:test'
import assert from 'node:assert/strict'
import { factorAsOfText } from './factorsModel.ts'

test('v7-W5: the as-of line names the data date and whether the latest period is still being computed', () => {
  assert.equal(factorAsOfText({ asOf: '2026-12-18' }), '基于 12-18 的数据')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: true }), '基于 12-17 的数据 · 正在更新最新一期')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: true }, true), '基于 12-17 的数据 · 最新一期还在计算，稍后点刷新')
  assert.equal(factorAsOfText({ asOf: '2026-12-17', stale: true, updating: false, updateError: '最新一期没有算出来，稍后再试' }), '基于 12-17 的数据 · 最新一期没有算出来，稍后再试')
  assert.equal(factorAsOfText({ asOf: '' }), '')
  assert.equal(factorAsOfText({}), '')
})
