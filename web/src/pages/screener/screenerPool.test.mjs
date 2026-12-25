import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { currentResult, priceDigits, SCREENER_MIN_POOL, screenerEmptyKind, screenerPoolTooThin } from './screenerPool.ts'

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

test('日期、条件或排序变化立即隐藏旧结果，只有匹配当前条件的响应可供导出', () => {
  const filters = { asOf: '', sort: 'mv', mvMin: '50' }
  const result = { filters, items: [{ code: '510300' }] }
  assert.equal(currentResult(result, filters), result)
  for (const change of [{ asOf: '2025-01-03' }, { mvMin: '100' }, { sort: 'ret20' }]) {
    const next = { ...filters, ...change }
    assert.equal(currentResult(result, next), null)
    assert.equal(currentResult(null, next), null)
    assert.equal(currentResult({ ...result, filters: next }, next).items.length, 1)
  }
})

test('混合导出逐行使用表格价格精度', () => {
  assert.equal((1.234).toFixed(priceDigits('fund')), '1.234')
  assert.equal((12.3).toFixed(priceDigits('stock')), '12.30')
})

test('改条件时取消上一个请求，离开页面时取消还没回来的', () => {
  const src = readFileSync(new URL('./Screener.tsx', import.meta.url), 'utf8')
  assert.match(src, /const run = useCallback\([\s\S]{0,200}?inFlight\.current\?\.abort\(\)[\s\S]*?\.screener\(params, signal\)/)
  assert.match(src, /useEffect\(\(\) => \(\) => \{ requestNumber\.current\+\+; inFlight\.current\?\.abort\(\) \}, \[\]\)/)
})
