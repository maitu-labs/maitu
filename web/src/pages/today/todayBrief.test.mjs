import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { TodayBrief } = await import('./TodayBrief.tsx')
const { MarketStrip } = await import('./MarketStrip.tsx')
const { pageHelpFor } = await import('../../help/registry.ts')

test('涨跌家数总数包含未成交标的，差额只放在提示中', () => {
  const breadth = { total: 5585, up: 2030, flat: 190, down: 3355, halted: 10, limitUp: 54, limitDown: 61, broken: 21 }
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(MarketStrip, {
    data: { sufficient: true, breadth }, today: '2026-12-28',
  }))
  assert.match(html, /5,585 只<span role="tooltip"[^>]*hidden[^>]*>含 10 只停牌或未成交/)
  assert.doesNotMatch(html.replace(/<span role="tooltip"[^>]*hidden[^>]*>.*?<\/span>/g, ''), /停牌或未成交/)
})

// v4 P18（复评 P2-13）：今日页和其他页面一样有“这页怎么用”，挂在今日一句话这一行的右侧（不增加首屏高度）。
test('today page shows the “how to use this page” button in the brief row', () => {
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(TodayBrief, { initial: undefined, phaseTitle: '休市', fallback: '' }))
  assert.match(html, /data-page-help="overview"/)
  assert.match(html, /这页怎么用/)
  assert.ok(pageHelpFor('overview'), 'overview page help entry exists')
})

// v9 L13-A：同一屏只有一个说法——速览和格子方向相反时写市场带的一句话；没说反时写速览并带数据时刻。
test('brief shows its data time, and falls back to the market sentence when it contradicts the cells', () => {
  const insight = { kind: 'today_brief', subject: 'live', label: '', mode: 'ai', headline: '现在放量[F1]', points: [], text: '', cites: ['F1'], notes: [], external: [], asOf: '2026-12-22 10:00', pending: false, configured: true, factsHash: 'x',
    facts: [{ id: 'F1', label: '成交额较上一交易日同一时刻', value: 1.48, unit: '%' }] }
  const market = (today) => ({ asOf: '2026-12-22T10:06:00+08:00', amount: { today, comparable: true, prevSame: 1e12 }, breadth: { up: 1, down: 0, flat: 0 } })
  const render = (m) => ReactDOMServer.renderToStaticMarkup(React.createElement(TodayBrief, { initial: insight, phaseTitle: '盘中', fallback: '涨多跌少', market: m, today: '2026-12-22' }))
  const same = render(market(1.02e12))
  assert.match(same, /放量/)
  assert.match(same, /data-brief-asof="">10:00</)
  const opposite = render(market(0.985e12))
  assert.doesNotMatch(opposite, /放量|data-brief-asof|AI 解读/)
  assert.match(opposite, /涨多跌少。/)
})

test('缺报时挡住缓存的持仓盈亏，即使市场摘要为空也不闪回旧金额', () => {
  const render = (waiting, mode, fallback, label, amount = 800) => {
    const initial = { kind: 'today_brief', subject: 'post', mode, headline: '模拟盘持仓 +800 元[F1]', points: [], facts: [{ id: 'F1', label, value: 800, unit: '元' }] }
    const holdings = { count: 2, waiting, dayPnL: waiting ? null : amount, available: true }
    return ReactDOMServer.renderToStaticMarkup(React.createElement(TodayBrief, { initial, holdings, phaseTitle: '盘后', fallback }))
  }
  for (const mode of ['ai', 'rule']) {
    for (const label of ['模拟盘持仓今日盈亏', '模拟盘持仓上一交易日盈亏']) {
      assert.match(render(0, mode, '', label), /800/)
      assert.doesNotMatch(render(1, mode, '', label), /800/)
      assert.match(render(1, mode, '', label), /1 只持仓待报价/)
      assert.doesNotMatch(render(0, mode, '', label, 700), /800/)
      assert.match(render(1, mode, '涨多跌少', label), /涨多跌少/)
    }
  }
})
