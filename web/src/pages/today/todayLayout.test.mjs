// v5 W6：今日页三栏（方案 6.1）的纯逻辑：“我的”标签、本周事件、值得关注分组、右栏标签。
import assert from 'node:assert/strict'
import test from 'node:test'
import {
  defaultMyDayTab, eventDate, myDayTabCounts, myDayTabRows, overnightTitle, todoTabs, watchGroups, watchTrackShort, weekEvents,
} from './todayModel.ts'

const row = (code, group, over = {}) => ({
  kind: 'stock', code, name: `名${code}`, group, price: 10, preClose: 10, pct: 0, sev: 0, reasons: [], flagged: false, ...over,
})
const rows = [
  row('600001', 'watch', { flagged: true, sev: 3, reasons: [{ kind: 'volume', tone: 'warn', text: '放量 2.4 倍', sev: 2 }] }),
  row('600002', 'hold', { flagged: true, sev: 2, reasons: [{ kind: 'event', tone: 'warn', text: '12-22 解禁', detail: '限售股上市流通', sev: 1 }] }),
  row('600003', 'hold'),
  row('600004', 'watch', { reasons: [{ kind: 'event', tone: 'info', text: '今天 回购', detail: '回购进展', sev: 2 }] }),
]

test('我的：异动标签只列有情况的，其余只计数，展开后接在后面', () => {
  const v = myDayTabRows(rows, 'flagged')
  assert.deepEqual(v.rows.map((r) => r.code), ['600001', '600002'])
  assert.equal(v.quiet, 2)
  assert.deepEqual(myDayTabRows(rows, 'flagged', true).rows.map((r) => r.code), ['600001', '600002', '600003', '600004'])
})

test('异动折叠组可能仍有涨跌和零星大单，按钮只说明没有触发重点提醒', async () => {
  const other = row('000333', 'hold', { pct: 0.0146, reasons: [{ kind: 'unusual', text: '大单卖出' }] })
  const list = [rows[0], other]
  assert.equal(myDayTabRows(list, 'flagged').quiet, 1)
  assert.equal(myDayTabRows(list, 'flagged', true).rows[1], other)
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./MyDayPanel.tsx', import.meta.url), 'utf8')
  assert.ok(src.includes('其余 ${view.quiet} 只未触发重点提醒'))
  assert.doesNotMatch(src, /只无变化|收起没有变化的/)
})

test('我的：持仓与全部标签显示全部行，有情况的排前面；标签上的数字来自同一份行', () => {
  assert.deepEqual(myDayTabRows(rows, 'hold').rows.map((r) => r.code), ['600002', '600003'])
  assert.deepEqual(myDayTabRows(rows, 'all').rows.map((r) => r.code), ['600001', '600002', '600003', '600004'])
  assert.equal(myDayTabRows(rows, 'all').quiet, 0)
  assert.deepEqual(myDayTabCounts(rows), { flagged: 2, hold: 2, all: 4 })
  assert.equal(defaultMyDayTab(rows), 'flagged')
  assert.equal(defaultMyDayTab([row('600003', 'hold')]), 'all')
  // 旧接口没有 flagged 字段时按“有没有原因”判断
  assert.deepEqual(myDayTabRows([row('1', 'watch', { flagged: undefined, reasons: [{ kind: 'news', tone: '', text: '资讯', sev: 1 }] }), row('2', 'watch', { flagged: undefined })], 'flagged').rows.map((r) => r.code), ['1'])
})

test('本周事件：日期按接口文字解析，跨年时 MM-DD 算明年', () => {
  assert.equal(eventDate('今天 回购', '2026-12-18'), '2026-12-18')
  assert.equal(eventDate('明天 解禁', '2026-12-31'), '2027-01-01')
  assert.equal(eventDate('12-22 解禁', '2026-12-18'), '2026-12-22')
  assert.equal(eventDate('01-03 业绩预告', '2026-12-30'), '2027-01-03')
  assert.equal(eventDate('下周 解禁', '2026-12-18'), '')
  assert.equal(eventDate('今天 回购', ''), '')
})

test('本周事件：只取接口给的 event 原因，按日期排序、同一句去重，不另发请求', () => {
  const dup = [...rows, row('600002', 'watch', { reasons: [{ kind: 'event', tone: 'warn', text: '12-22 解禁', sev: 1 }] })]
  const evs = weekEvents(dup, '2026-12-18')
  assert.deepEqual(evs.map((e) => `${e.code} ${e.text}`), ['600004 今天 回购', '600002 12-22 解禁'])
  assert.equal(evs[1].detail, '限售股上市流通')
  assert.equal(evs[1].name, '名600002')
  assert.deepEqual(weekEvents([row('600003', 'hold')], '2026-12-18'), [])
})

const watchItem = (code, preset, over = {}) => ({
  code, name: `名${code}`, price: 10, pct: 0.01, preset, presetLabel: `方案${preset}`, newEntry: false, rank: 1, tradeDate: '2026-12-17',
  track: { excessCAGR: 0.041, cagr: 0.12, maxDD: -0.2, from: '2014-01-02', to: '2026-12-17', rebalances: 148, liveN: 12, liveExcess: 0.012 }, ...over,
})

test('值得关注：按方案分组，每个方案一个战绩徽章', () => {
  const groups = watchGroups([watchItem('1', 'a'), watchItem('2', 'b'), watchItem('3', 'a')])
  assert.deepEqual(groups.map((g) => [g.preset, g.label, g.items.map((i) => i.code)]), [['a', '方案a', ['1', '3']], ['b', '方案b', ['2']]])
  assert.deepEqual(watchGroups(undefined), [])
  assert.equal(watchTrackShort(watchItem('1', 'a')), '超额 +4.1% · 上线 +1.2%（12 次）')
  assert.equal(watchTrackShort(watchItem('1', 'a', { track: { ...watchItem('1', 'a').track, liveExcess: null } })), '超额 +4.1%')
})

test('右栏标签：重要资讯、值得关注、涨停连板或盘中异动；收盘后加今日复盘', () => {
  const keys = (o) => todoTabs(o).map((t) => t.label)
  assert.deepEqual(keys({ situations: true, unusual: true, phase: 'live' }), ['重要资讯', '值得关注', '涨停连板'])
  assert.deepEqual(keys({ situations: false, unusual: true, phase: 'pre' }), ['重要资讯', '值得关注', '盘中异动'])
  assert.deepEqual(keys({ situations: true, unusual: false, phase: 'post' }), ['重要资讯', '值得关注', '今日复盘'])
  assert.deepEqual(keys({ situations: false, unusual: true, phase: 'holiday' }), ['重要资讯', '值得关注', '盘中异动', '今日复盘'])
  assert.equal(todoTabs({ situations: false, unusual: true, phase: 'live' })[0].key, 'news')
})

test('隔夜美股一行的悬停：分组 + 名称 + 涨跌（接口的 pct 是百分数）', () => {
  assert.equal(overnightTitle([{ label: '主要指数', items: [{ code: 'NDX', name: '纳指100', pct: 1.53 }, { code: 'SOX', name: '', pct: -0.14 }] }]), '主要指数：纳指100 +1.53%、SOX −0.14%')
})

test('指数带成交额的短形式：放量 / 缩量 + 百分比，原句放悬停', async () => {
  const { amountCompareShort, limitBrief } = await import('./todayModel.ts')
  assert.deepEqual(amountCompareShort({ today: 6.284e11, comparable: true, prevSame: 5.786e11 }), { text: '放量 +8.61%', title: '比上一交易日同时 多 8.61%', tone: 'up' })
  assert.deepEqual(amountCompareShort({ today: 1e12, comparable: false, prevTotal: 1.1e12, final: true }), { text: '缩量 −9.09%', title: '比上一交易日全天 少 9.09%', tone: 'down' })
  assert.deepEqual(amountCompareShort({ today: 6e11, comparable: false, prevTotal: 1.1e12, prevDay: '2026-12-18' }), { text: '12-18 全天 1.10 万亿', title: '上一交易日全天 1.10 万亿', tone: 'flat' })
  assert.deepEqual(amountCompareShort({ today: 6e11, comparable: false }), { text: '', title: '', tone: 'flat' })
  // v9 L13-C：新装后上一交易日的全市场日线还没补齐，写“补齐中”，不写放量缩量。
  const filling = amountCompareShort({ today: 1.36e12, comparable: false, final: true, prevFilling: true })
  assert.equal(filling.text, '上一交易日补齐中')
  assert.equal(filling.tone, 'flat')
  assert.doesNotMatch(filling.text, /放量|缩量/)
  assert.equal(limitBrief({ limitUp: 68, limitDown: 7, broken: 15 }), '涨停 68 · 跌停 7 · 炸板率 18%')
  assert.equal(limitBrief({ limitUp: 0, limitDown: 0, broken: 0 }), '涨停 0 · 跌停 0')
  assert.equal(limitBrief(undefined), '')
})

test('手机宽度“我的”三格：盈亏百分比另起一行、建议仓位可折行，不用省略号截断', async () => {
  const { readFileSync } = await import('node:fs')
  const css = readFileSync(new URL('./today.css', import.meta.url), 'utf8')
  const phone = css.slice(css.indexOf('@media (max-width: 767px)'))
  assert.match(phone, /\.myday-kpis \.v \{ overflow: visible;/)
  assert.match(phone, /\.myday-kpis \.v \.pct \{ display: block; \}/)
  assert.match(phone, /\.myday-kpis \.v \.block, \.myday-kpis \.v-note \{ white-space: normal; \}/)
  assert.match(readFileSync(new URL('./MyDayPanel.tsx', import.meta.url), 'utf8'), /className="xs pct"/)
})

test('同股不同日期的财报预约各占一行，同日合并后的两个报告名都保留', () => {
  const texts = ['04-22 财报预约 · 2026 年报', '04-23 财报预约 · 2027 一季报、2027 半年报']
  const reasons = texts.map(text => ({ kind: 'event', tone: 'warn', text, sev: 1 }))
  const events = weekEvents([row('600519', 'watch', { reasons })], '2027-04-19')
  assert.deepEqual(events.map(e => e.text), texts)
  assert.ok(events.every(e => e.code === '600519' && e.name))
})
