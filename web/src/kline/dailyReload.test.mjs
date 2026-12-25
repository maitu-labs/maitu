import assert from 'node:assert/strict'
import test from 'node:test'
import { canReplaceDaily, dailyRequests, refreshDaily, keepVisibleRange, rollDay } from './dailyReload.ts'

test('报价换到新的一天才重取：换证券、第一次有日期、日期变早都不算', () => {
  let seen = { key: '', day: '' }
  const step = (key, day) => { const r = rollDay(seen, key, day); seen = r.seen; return r.rolled }
  assert.equal(step('stock:600519', ''), false, '报价还没到')
  assert.equal(step('stock:600519', '2026-12-24'), false, '第一次拿到日期')
  assert.equal(step('stock:600519', '2026-12-24'), false)
  assert.equal(step('stock:600519', ''), false, '断线时没有日期')
  assert.equal(step('stock:600519', '2026-12-25'), true, '开着过夜')
  assert.equal(step('stock:600519', '2026-12-25'), false, '同一天只重取一次')
  assert.equal(step('stock:600519', '2026-12-24'), false, '备用源给了旧快照')
  assert.equal(step('stock:600519', '2026-12-25'), false, '又回到今天，不重复')
  assert.equal(step('fund:510300', '2026-12-28'), false, '换证券')
  assert.equal(step('fund:510300', '2026-12-29'), true)
})

test('重取的日线：只多不少才换', () => {
  const on = (...dates) => ({ dates })
  const cur = on('2021-12-10', '2026-12-22', '2026-12-23')
  assert.equal(canReplaceDaily(cur, on('2021-12-10', '2026-12-23', '2026-12-24'), '2021-12-10'), true, '补上前一天')
  assert.equal(canReplaceDaily(cur, on('2005-01-04', '2026-12-24'), '2021-12-10'), true, '更早的也有')
  assert.equal(canReplaceDaily(cur, cur, '2021-12-10'), false, '本地还没同步到新的一天')
  assert.equal(canReplaceDaily(cur, on('2024-01-02', '2026-12-24'), '2021-12-10'), false, '本地历史比图上短')
  assert.equal(canReplaceDaily(on('2015-01-05', '2026-12-23'), on('2021-12-10', '2026-12-24'), '2021-12-10'), false, '等待期间向左翻出了更早的历史')
  assert.equal(canReplaceDaily(on('2015-01-05', '2026-12-23'), on('2005-01-04', '2026-12-24'), '2021-12-10'), false, '翻过历史就放弃这一次，哪怕新结果更长')
  assert.equal(canReplaceDaily(cur, on(), '2021-12-10'), false, '北交所等本地没有日线')
  assert.equal(canReplaceDaily(null, cur, ''), false, '图上还没有数据，由第一次加载负责')
})

test('换数据后画面不跳', () => {
  const right = { from: 900, to: 1004 }, back = { from: 300, to: 420 }
  // 图上 1000 根（最后一根是今天的实时 K 线），补上前一天后 1001 根，插在倒数第二的位置
  assert.deepEqual(keepVisibleRange(back, { sameFirst: true, oldFirstAt: 0, prevLen: 1000, len: 1001 }), back, '在回看历史：不动')
  assert.deepEqual(keepVisibleRange(right, { sameFirst: true, oldFirstAt: 0, prevLen: 1000, len: 1001 }), { from: 901, to: 1005 }, '看着最右侧：跟着走')
  assert.deepEqual(keepVisibleRange(back, { sameFirst: true, oldFirstAt: 0, prevLen: 1000, len: 1000 }), back, '根数没变')
  assert.deepEqual(keepVisibleRange(back, { sameFirst: false, oldFirstAt: 500, prevLen: 1000, len: 1500 }), { from: 800, to: 920 }, '左边多了 500 根')
  assert.deepEqual(keepVisibleRange(back, { sameFirst: false, oldFirstAt: 500, prevLen: 1000, len: 1501 }), { from: 800, to: 920 }, '两头都多，在回看历史')
  assert.deepEqual(keepVisibleRange(right, { sameFirst: false, oldFirstAt: 500, prevLen: 1000, len: 1501 }), { from: 1401, to: 1505 }, '两头都多，看着最右侧')
  assert.deepEqual(keepVisibleRange(back, { sameFirst: false, oldFirstAt: undefined, prevLen: 1000, len: 1300 }), { from: 600, to: 720 }, '找不到原来的第一根：按根数差移')
})

test('跨日补线未返回时，报价回跳或短暂为空不取消请求，切股才取消', async () => {
  const daily = dailyRequests('stock:600519')
  const calls = []
  let current = { dates: ['2026-12-22', '2026-12-23'] }
  const step = (day) => {
    const signal = daily.rollover(day)
    if (!signal) return
    const first = current.dates[0]
    const pending = Promise.withResolvers()
    calls.push({ signal, ...pending })
    pending.promise.then((next) => {
      if (!signal.aborted) current = refreshDaily(current, next, first)
    })
  }
  for (const day of ['2026-12-24', '2026-12-25', '2026-12-24', '', '2026-12-25']) step(day)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].signal.aborted, false)
  const updated = { dates: [...current.dates, '2026-12-24'], nextSession: '2026-12-25' }
  calls[0].resolve(updated)
  await Promise.resolve()
  assert.deepEqual(current, updated)
  step('2026-12-28')
  daily.cancel()
  assert.equal(calls[1].signal.aborted, true)
  calls[1].resolve({ dates: [...updated.dates, '2026-12-25'] })
  await Promise.resolve()
  assert.deepEqual(current, updated)
})
