import assert from 'node:assert/strict'
import test from 'node:test'
import { formatDuration, initHasProgress, initHeadline, initHistoryNote, initHistoryPending, initNow, initPhaseNote, initPhasePercent, initSettledSignature, initVisible } from './initModel.ts'

const phase = (key, state, extra = {}) => ({ key, label: key, unlocks: '', estimate: '约 1 分钟', state, ...extra })
const status = (state, phases, extra = {}) => ({ state, phases, needed: false, ...extra })

test('progress is visible only while running or paused', () => {
  assert.equal(initVisible(status('running', [])), true)
  assert.equal(initVisible(status('paused', [])), true)
  assert.equal(initVisible(status('done', [])), false)
  assert.equal(initVisible(status('idle', [])), false)
  assert.equal(initVisible(null), false)
})

test('settled signature changes when a phase finishes or a partial phase succeeds on retry', () => {
  const before = status('running', [phase('core', 'running'), phase('names', 'pending')])
  const partial = status('running', [phase('core', 'partial'), phase('names', 'running')])
  const retried = status('running', [phase('core', 'done'), phase('names', 'running')])
  assert.equal(initSettledSignature(before), '')
  assert.notEqual(initSettledSignature(partial), initSettledSignature(before))
  assert.notEqual(initSettledSignature(retried), initSettledSignature(partial), 'partial → done must reload the page')
  assert.equal(initSettledSignature(status('running', [phase('core', 'done'), phase('stocks', 'running', { done: 10 })])), initSettledSignature(status('running', [phase('core', 'done'), phase('stocks', 'running', { done: 20 })])), 'backfill progress alone does not reload')
})

test('headline says what is happening in plain words', () => {
  const running = status('running', [phase('core', 'done'), phase('names', 'running', { label: '证券清单与名称' }), phase('stocks', 'pending')], { current: 'names' })
  assert.equal(initHeadline(running), '正在初始化：证券清单与名称（已完成 1/3 个阶段）')
  assert.match(initHeadline(status('paused', [phase('core', 'done')])), /已暂停/)
  assert.equal(initHeadline(status('done', [phase('core', 'done'), phase('stocks', 'failed')])), '初始化结束，个别阶段未成功')
  assert.equal(initHeadline({ ...status('idle', []), needed: true }), '还没有核心历史数据，需要先初始化')
})

test('full-market phase shows coverage and ETA instead of a bare number', () => {
  const stocks = phase('stocks', 'running', { done: 1200, total: 5400 })
  assert.equal(initPhasePercent(stocks), 22)
  assert.equal(initPhaseNote(stocks, status('running', [stocks], { etaSec: 3 * 3600 + 25 * 60 })), '已有日线 1200 / 5400 只（含场内基金） · 预计还需约 3 小时 25 分')
  assert.equal(initPhasePercent(phase('core', 'running')), null)
  assert.equal(initPhaseNote(phase('core', 'pending'), status('running', [])), '预计约 1 分钟')
  assert.equal(initPhaseNote(phase('names', 'partial', { detail: '只取到 0 条名称' }), status('running', [])), '只取到 0 条名称')
})

test('v9 L13-C: industry classification shows its own progress and note', () => {
  const boards = phase('boards', 'running', { done: 12, total: 160, detail: '已取 12 / 160 个行业，大约还要 3 分钟' })
  assert.equal(initPhasePercent(boards), 7)
  assert.equal(initHasProgress(boards), true)
  assert.equal(initPhaseNote(boards, status('running', [boards])), '已取 12 / 160 个行业，大约还要 3 分钟')
  assert.equal(initHasProgress(phase('boards', 'running')), false, 'no bar before the list is in')
  assert.equal(initHasProgress(phase('boards', 'done', { done: 160, total: 160 })), false)
  assert.equal(initHasProgress(phase('core', 'running', { done: 1, total: 2 })), false)
})

test('估值阶段写明正在下载第几个财报文件，做完或暂停就不写', () => {
  const valuation = phase('valuation', 'running', { detail: '正在下载财报文件 12 / 55' })
  assert.equal(initNow(status('running', [phase('stocks', 'done'), valuation])), '正在下载财报文件 12 / 55')
  assert.equal(initPhaseNote(valuation, status('running', [valuation])), '正在下载财报文件 12 / 55')
  assert.equal(initNow(status('running', [phase('valuation', 'running', { detail: '本片结束，稍后继续' })])), '')
  assert.equal(initNow(status('running', [phase('valuation', 'done', { detail: '个股估值已完成' })])), '')
  assert.equal(initNow(status('paused', [phase('valuation', 'pending', { detail: '已暂停' })])), '')
  assert.equal(initNow(status('running', [])), '')
})

test('durations', () => {
  assert.equal(formatDuration(0), '')
  assert.equal(formatDuration(45), '约 45 秒')
  assert.equal(formatDuration(61), '约 2 分钟')
  assert.equal(formatDuration(7260), '约 2 小时 1 分')
})

test('after the first pass the page says what already works and what still waits for older history', () => {
  const history = phase('history', 'running', { done: 1200, total: 7800 })
  const filling = status('running', [phase('stocks', 'done'), history, phase('valuation', 'pending')], { etaSec: 3000, longHistoryPending: true })
  assert.equal(initHistoryPending(filling), history)
  assert.equal(initHistoryNote(filling), '选股、看盘可以用了；更早的历史日线还在补（已补全 1200 / 7800 只），回测、因子、市场广度和多年估值分位约还要 50 分钟')
  assert.equal(initNow(filling), initHistoryNote(filling), 'the progress band carries the same sentence')
  assert.equal(initPhaseNote(history, filling), '历史已补全 1200 / 7800 只（含场内基金） · 预计还需约 50 分钟')
  assert.equal(initHasProgress(history), true)
  assert.match(initHistoryNote(status('paused', [phase('stocks', 'done'), phase('history', 'pending')], { longHistoryPending: true })), /要等它补完$/, 'no speed to estimate from yet')

  // 第一遍还在做：还没到“选股可以用了”，etaSec 也是第一遍的
  const first = status('running', [phase('stocks', 'running', { done: 10, total: 7800 }), phase('history', 'pending', { done: 0, total: 10 })], { etaSec: 600, longHistoryPending: true })
  assert.equal(initHistoryPending(first), null)
  assert.equal(initHistoryNote(first), '')
  assert.equal(initPhaseNote(first.phases[1], first), '历史已补全 0 / 10 只（含场内基金）')

  // 以后端的 longHistoryPending 为准，不从阶段状态去猜：
  // 第二遍重试用尽（阶段记成失败）但历史其实还没补完，仍然要写；阶段都完成而后端说没就绪也要写；后端说就绪就不写。
  const exhausted = status('done', [phase('stocks', 'done'), phase('history', 'failed', { done: 5000, total: 7800 })], { longHistoryPending: true, etaSec: 999 })
  assert.match(initHistoryNote(exhausted), /^选股、看盘可以用了；更早的历史日线还在补，.*要等它补完$/)
  for (const ready of [status('running', [phase('stocks', 'done'), phase('history', 'running')]), status('done', [phase('stocks', 'done'), phase('history', 'pending')]),
    status('running', [phase('stocks', 'done')], { longHistoryPending: true })]) {
    assert.equal(initHistoryNote(ready), '')
  }
})
