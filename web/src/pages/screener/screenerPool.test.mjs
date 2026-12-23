import test from 'node:test'
import assert from 'node:assert/strict'
import { SCREENER_MIN_POOL, screenerEmptyKind, screenerPoolTooThin } from './screenerPool.ts'

test('a pool of a few watched stocks is too thin; empty and full pools are handled elsewhere', () => {
  assert.equal(screenerPoolTooThin(4, false), true)
  assert.equal(screenerPoolTooThin(SCREENER_MIN_POOL - 1, false), true)
  assert.equal(screenerPoolTooThin(SCREENER_MIN_POOL, false), false)
  assert.equal(screenerPoolTooThin(5200, false), false)
  // 0 是“还没有行情”，单独处理。
  assert.equal(screenerPoolTooThin(0, false), false)
  // 只看场内基金时样本本来就少。
  assert.equal(screenerPoolTooThin(300, true), false)
})

test('an empty result table says loading while the query is in flight, not "no match"', () => {
  assert.equal(screenerEmptyKind(true, false, ''), 'loading')
  // 换方案时旧结果还在，查询中同样是加载状态
  assert.equal(screenerEmptyKind(true, true, ''), 'loading')
  // 首次渲染、查询还没发出
  assert.equal(screenerEmptyKind(false, false, ''), 'loading')
  assert.equal(screenerEmptyKind(false, false, '请求超时'), 'failed')
  assert.equal(screenerEmptyKind(false, true, ''), 'empty')
})
