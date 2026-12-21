import assert from 'node:assert/strict'
import { test } from 'node:test'
import { filterSituations, situationDetail, situationHover, situationsConclusion, situationsMoreLabel, situationsReady, situationTitle } from './situationsModel.ts'

const base = { available: true, day: '2026-12-16', today: true, items: [{ code: '600001', name: '甲', kind: 'up', tags: [] }] }

test('situationsReady only when available with rows', () => {
  assert.equal(situationsReady(null), false)
  assert.equal(situationsReady({ available: false, items: [] }), false)
  assert.equal(situationsReady({ ...base, items: [] }), false)
  assert.equal(situationsReady(base), true)
})

test('conclusion skips missing counts instead of writing 0', () => {
  assert.equal(situationsConclusion({ ...base, summary: { limitUp: 56, limitBreak: 12, limitDown: 3, maxBoard: 5 } }), '涨停 56 · 炸板 12 · 跌停 3 · 最高 5 板')
  // 跌停池未授权：不写“跌停 0”。
  assert.equal(situationsConclusion({ ...base, summary: { limitUp: 8 } }), '涨停 8')
  assert.equal(situationsConclusion({ ...base, today: false, summary: { limitUp: 8, maxBoard: 1 } }), '12-16 收盘：涨停 8')
})

test('detail and title are plain text with only given parts', () => {
  const it = { code: '600001', name: '甲', kind: 'up', tags: [], boardText: '3天2板', sealAmount: 1.2e8, reason: '<b>机器人</b>' }
  assert.equal(situationDetail(it), '3天2板 · 封单 1 亿 · <b>机器人</b>')
  assert.equal(situationDetail({ code: '600002', name: '乙', kind: 'break', tags: [] }), '')
  assert.equal(situationTitle({ ...it, anomaly: '订单', unusual: '快速拉升' }), '原因：<b>机器人</b>\n异动原因：订单\n盘中异动：快速拉升')
})

test('mine filter', () => {
  const items = [{ code: '1', mine: true }, { code: '2' }]
  assert.deepEqual(filterSituations(items, true).map((i) => i.code), ['1'])
  assert.equal(filterSituations(items, false).length, 2)
})

test('stock situation lines and markers', async () => {
  const { stockSituationLines, stockSituationMarkers } = await import('./situationsModel.ts')
  assert.deepEqual(stockSituationLines({ available: false, pools: [], anomalies: [] }), [])
  const d = {
    available: true,
    pools: [{ date: '2026-12-15', kind: 'up', text: '涨停', boardText: '首板', reason: '<img>机器人' }],
    anomalies: [{ date: '2026-12-16', code: '600001', time: '10:05:00', reason: '订单' }, { date: '2026-12-15', code: '600001', reason: '同日异动' }],
  }
  const lines = stockSituationLines(d)
  assert.equal(lines[0].date, '2026-12-16')
  assert.equal(lines[0].label, '异动 10:05')
  const marks = stockSituationMarkers(d)
  const m15 = marks.find((m) => m.date === '2026-12-15')
  assert.equal(m15.text, '涨停') // 同一天涨停优先于异动
  assert.match(m15.detail, /涨停 首板：<img>机器人/)
  assert.equal(marks.find((m) => m.date === '2026-12-16').text, '异动')
})

test('collapsed view mixes kinds so breaks and limit-downs show on busy days', async () => {
  const { collapsedSituations } = await import('./situationsModel.ts')
  const items = [
    { code: 'm', kind: 'down', mine: true },
    ...Array.from({ length: 20 }, (_, i) => ({ code: `u${i}`, kind: 'up' })),
    { code: 'd1', kind: 'down' }, { code: 'd2', kind: 'down' }, { code: 'd3', kind: 'down' },
    { code: 'b1', kind: 'break' }, { code: 'x1', kind: 'unusual' },
  ]
  const got = collapsedSituations(items, 8).map((it) => it.code)
  assert.deepEqual(got, ['m', 'u0', 'u1', 'u2', 'u3', 'd1', 'd2', 'b1'])
  assert.equal(collapsedSituations(items.slice(0, 3), 8).length, 3)
})

test('rates line and seal peak only show what the source gave', async () => {
  const { situationsRates, sealText, situationDetail } = await import('./situationsModel.ts')
  const base = { available: true, items: [] }
  assert.equal(situationsRates({ ...base, summary: { limitUp: 3 } }), '')
  assert.equal(situationsRates({ ...base, summary: { sealRate: 0.75, promotion2: 0.35, promotion4: 0.2 } }), '封板率 75%；晋级率 二板 35% · 四板 20%')
  assert.equal(situationsRates({ ...base, summary: { promotion5Plus: 0 } }), '晋级率 五板+ 0%') // 真 0 照写
  assert.equal(sealText({ sealAmount: 1e8, maxSealAmount: 4e8 }), '封单 1 亿（峰值 4 亿）')
  assert.equal(sealText({ sealAmount: 1e8, maxSealAmount: 1.02e8 }), '封单 1 亿')
  assert.equal(sealText({ maxSealAmount: 4e8 }), '封单峰值 4 亿')
  assert.equal(sealText({}), '')
  assert.equal(situationDetail({ code: '1', name: 'a', kind: 'up', tags: [], boardText: '首板', sealAmount: 1e8, maxSealAmount: 4e8 }), '首板 · 封单 1 亿（峰值 4 亿）')
})

// v7 W1（S25 盘中复评）：接口只给前 55 只、当天共 182 只时，按钮说清是前 55 只、共 182 只；“我的”写全部。
test('expand button tells how many are listed out of the total', () => {
  assert.equal(situationsMoreLabel(55, 55, 182, false), '展开前 55 只（共 182 只）')
  assert.equal(situationsMoreLabel(40, 40, 40, false), '展开全部 40 只')
  assert.equal(situationsMoreLabel(40, 40, undefined, false), '展开全部 40 只')
  assert.equal(situationsMoreLabel(11, 55, 182, true), '展开全部 11 只')
})

test('hover writes each reason once (v7-W7: 002724 without limit-up reason)', () => {
  // 没有涨停原因：异动原因只写一次（以前明细行末尾又写一遍全文）。
  const noReason = { code: '002724', name: '海洋王', kind: 'up', tags: [], boardText: '首板', sealAmount: 5e7, anomaly: '照明 + 军工订单' }
  assert.equal(situationHover(noReason), '首板 · 封单 5000 万\n异动原因：照明 + 军工订单')
  assert.equal(situationHover(noReason).split('照明 + 军工订单').length, 2)
  // 有涨停原因：原因也只写一次。
  const withReason = { code: '600001', name: '甲', kind: 'up', tags: [], boardText: '3天2板', reason: '机器人', anomaly: '机器人', unusual: '快速拉升' }
  assert.equal(situationHover(withReason), '3天2板\n原因：机器人\n盘中异动：快速拉升')
  assert.equal(situationHover({ code: '600002', name: '乙', kind: 'break', tags: [] }), '')
})
