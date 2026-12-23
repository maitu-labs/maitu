import test from 'node:test'
import assert from 'node:assert/strict'
import { initFill, missingSummary, splitByData } from './insufficientCopy.ts'

test('splitByData keeps order and separates rows without data', () => {
  const rows = [{ code: '510300', date: '2026-12-09' }, { code: '515080', date: '' }, { code: '588000', date: '2026-12-09' }]
  const { ready, missing } = splitByData(rows, (r) => Boolean(r.date))
  assert.deepEqual(ready.map((r) => r.code), ['510300', '588000'])
  assert.deepEqual(missing.map((r) => r.code), ['515080'])
})

test('missingSummary collapses dash rows into one plain sentence', () => {
  assert.equal(missingSummary([]), '')
  assert.equal(missingSummary(['中证红利', '半导体']), '另有 2 只暂无本地数据：中证红利、半导体')
  assert.equal(missingSummary(['a', 'b', 'c', 'd', 'e'], '个', 3), '另有 5 个暂无本地数据：a、b、c 等')
})

test('L14 6: while the first-time setup is filling the data, show its progress instead of a button to start it', () => {
  const phases = (state, extra = {}) => [{ key: 'core', state: 'done' }, { key: 'stocks', state, estimate: '数小时', ...extra }, { key: 'valuation', state: 'pending', estimate: '约 1–1.5 小时（后台进行）' }]
  const running = { state: 'running', etaSec: 6540, phases: phases('running', { done: 864, total: 7862 }) }
  const fill = initFill(running, 'stocks')
  assert.equal(fill.label, '正在后台同步，已完成 10%')
  assert.equal(fill.eta, '还要约 1 小时 49 分')
  assert.equal(fill.paused, false)
  assert.match(fill.remedy, /不用点/)
  assert.equal(initFill({ ...running, etaSec: 0 }, 'stocks').eta, '剩余时间还在估算')
  const paused = initFill({ ...running, state: 'paused' }, 'stocks')
  assert.deepEqual([paused.label, paused.paused], ['继续初始化', true])
  assert.equal(initFill(running, 'valuation').label, '正在后台同步', 'valuation waits for the bars, no made-up percentage')
  // 初始化没在进行，或这一阶段已经结束：照旧给“开始回填”。
  assert.equal(initFill({ ...running, state: 'done' }, 'stocks'), null)
  assert.equal(initFill({ ...running, phases: phases('failed') }, 'stocks'), null)
  assert.equal(initFill({ ...running, phases: phases('done') }, 'stocks'), null)
  assert.equal(initFill(undefined, 'stocks'), null)
})
