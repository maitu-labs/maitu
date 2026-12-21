import assert from 'node:assert/strict'
import test from 'node:test'
import { declutterMarkers, markerTextWidth } from './markers.ts'

const dates = Array.from({ length: 30 }, (_, i) => `2026-12-${String(i + 1).padStart(2, '0')}`)

test('markerTextWidth counts CJK wider than digits', () => {
  assert.equal(markerTextWidth('新闻 3'), 12 * 2 + 7 * 2)
  assert.equal(markerTextWidth(''), 0)
})

test('declutterMarkers merges markers of the same day and side', () => {
  const out = declutterMarkers([
    { date: '2026-12-10', side: 'sell', text: '新闻 3', detail: 'a；b；c' },
    { date: '2026-12-10', side: 'sell', text: '涨停', detail: '封板' },
    { date: '2026-12-10', side: 'buy', text: '买 100' },
    { date: '2026-12-31', side: 'sell', text: '不在数据里' },
  ], dates, 20)
  assert.deepEqual(out.map((m) => [m.date, m.side, m.text]), [['2026-12-10', 'buy', '买 100'], ['2026-12-10', 'sell', '新闻 3·涨停']])
  assert.equal(out[1].detail, 'a；b；c\n封板')
})

test('declutterMarkers caps merged text at two parts', () => {
  const out = declutterMarkers([
    { date: '2026-12-10', side: 'sell', text: '新闻 3' }, { date: '2026-12-10', side: 'sell', text: '涨停' }, { date: '2026-12-10', side: 'sell', text: '异动' },
    { date: '2026-12-10', side: 'sell', text: '涨停' },
  ], dates, 20)
  assert.equal(out[0].text, '新闻 3·涨停…')
})

test('declutterMarkers keeps the newest text and leaves only arrows on crowded older markers of the same side', () => {
  const ms = [
    { date: '2026-12-26', side: 'sell', text: '新闻 2' },
    { date: '2026-12-27', side: 'sell', text: '异动' },
    { date: '2026-12-28', side: 'sell', text: '涨停' },
    { date: '2026-12-28', side: 'buy', text: '买 100' }, // 另一侧（K 线下方），不和上方的抢位置
    { date: '2026-12-10', side: 'sell', text: '新闻 1' },
  ]
  // 每根 6px：相邻两天的文字放不下
  const tight = declutterMarkers(ms, dates, 6)
  assert.deepEqual(tight.map((m) => [m.date, m.side, m.text]), [
    ['2026-12-10', 'sell', '新闻 1'], ['2026-12-26', 'sell', ''], ['2026-12-27', 'sell', ''], ['2026-12-28', 'buy', '买 100'], ['2026-12-28', 'sell', '涨停'],
  ])
  // 每根 40px：都放得下
  assert.ok(declutterMarkers(ms, dates, 40).every((m) => m.text !== ''))
  // 缩放到每根 18px：隔一天的能写，挨着的不写
  assert.deepEqual(declutterMarkers(ms, dates, 18).filter((m) => m.side === 'sell').map((m) => m.text), ['新闻 1', '新闻 2', '', '涨停'])
})
