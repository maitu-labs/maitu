import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { USUnavailable, USStatusRetry } = await import('./USUnavailable.tsx')
const { USRulesBody } = await import('./USRulesDrawer.tsx')
const { USReadbarView } = await import('./USReadbar.tsx')
const { USRightRail } = await import('./USRightRail.tsx')

const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)
const tone = (v) => (v > 0 ? 'up' : v < 0 ? 'down' : '')

const rules = {
  name: '美股', currency: 'USD', tz: 'America/New_York', session: '美东 09:30–16:00（北京时间夏令时 21:30–次日 04:00，冬令时 22:30–次日 05:00）',
  lotSize: 1, priceLimit: false, sameDaySell: true,
  notes: ['美股没有涨跌停；个股有涨跌幅熔断（LULD），短时暂停交易后恢复', '标普 500 指数日内下跌 7%、13% 暂停交易 15 分钟，下跌 20% 当天休市'],
}
const today = { date: '2026-12-18', open: true, openAt: '2026-12-18 22:30', closeAt: '2026-12-19 05:00', trading: false }
const missing = { kind: 'us', code: 'QQQ', market: 'US', state: 'plugin_missing', available: false, title: '还没有安装美股插件', message: '美股的报价、K 线和读盘由“美股行情”插件提供。', rules, today }
const ready = { ...missing, state: 'ready', available: true, source: 'us-market', badge: { kind: 'license', text: '非交易所授权数据', title: '免费公开源，非交易所授权' } }

test('v5 W4 risk: without a running US plugin #/us shows one clear empty state with “去插件页”, no rules wall', () => {
  const markup = html(h(USUnavailable, { code: 'QQQ', status: missing, error: null, onRetry: () => {} }))
  assert.match(markup, /美股插件未运行/)
  assert.match(markup, /href="#\/system\/plugins"[^>]*>去插件页/)
  assert.match(markup, /data-empty/)
  assert.doesNotMatch(markup, /LULD|PDT|熔断|交易时段/, 'the rules live in the L3 drawer, not on the empty page')
  assert.doesNotMatch(markup, /data-ux-block="us-security"/)
})

test('v5 W4: a disabled US plugin gets the same “未运行” empty state, with the server’s “启用” hint', () => {
  const disabled = { ...missing, state: 'plugin_disabled', title: '美股插件已停用', message: '美股插件「us-market」已安装，但在插件页停用了。到“系统 → 插件”页启用后，这里会显示 QQQ 的名称、报价和走势。' }
  const markup = html(h(USUnavailable, { code: 'QQQ', status: disabled, error: null, onRetry: () => {} }))
  assert.match(markup, /美股插件未运行/)
  assert.match(markup, /在插件页停用了/)
  assert.match(markup, />去插件页</)
})

test('v5 W4: the other whole-page states (bad code, load error, loading) never render blank', () => {
  assert.match(html(h(USUnavailable, { code: '', status: null, error: null, onRetry: () => {} })), /这个美股代码不对/)
  assert.match(html(h(USUnavailable, { code: 'QQQ', status: null, error: new Error('网络断了'), onRetry: () => {} })), /美股状态读取失败/)
  assert.match(html(h(USUnavailable, { code: 'QQQ', status: null, error: null, onRetry: () => {} })), /正在读取美股状态/)
})

test('a failed status request offers retry in the terminal even when a live quote is available', () => {
  const markup = html(h(USStatusRetry, { onRetry: () => {} }))
  assert.match(markup, /美股状态读取失败/)
  assert.match(markup, /<button[^>]*>重试<\/button>/)
  assert.doesNotMatch(markup, /去插件页/)
})

test('v5 W4: the rules drawer shows API rules first, then LULD / 熔断 / PDT from help/us.ts', () => {
  const markup = html(h(USRulesBody, { status: ready }))
  assert.match(markup, /data-ux-block="us-rules"/)
  assert.match(markup, /今天（美东 2026-12-18）/)
  assert.match(markup, /1 股起买；没有涨跌停；当天买入当天可卖；价格单位 USD/)
  assert.doesNotMatch(markup, /休市预告/, '接口没给下一个休市日时不出现')
  const withNext = html(h(USRulesBody, { status: { ...ready, nextSpecialDay: { date: '2026-12-25', open: false, reason: '圣诞节' } } }))
  assert.match(withNext, /休市预告<\/dt><dd>美东 12-25（周五）休市：圣诞节/)
  assert.match(markup, /个股涨跌幅暂停（LULD）/)
  assert.match(markup, /全市场熔断/)
  assert.match(markup, /日内交易（PDT）/)
  assert.match(markup, /由插件「us-market」提供/)
  assert.ok(markup.indexOf('交易规则') < markup.indexOf('LULD）'), 'API rules come before the static explanations')
})

const quote = (symbol, price, pct, over = {}) => ({ symbol, price, prevClose: price / (1 + pct / 100), change: price - price / (1 + pct / 100), pct, ts: 1, date: '2026-12-18', delayed: false, session: 'closed', ...over })

test('v5 W4: the right rail is indices + China ADRs + a two-line session strip; the rules are behind a button', () => {
  const quotes = { SPX: quote('SPX', 7301.33, 1.46), BABA: quote('BABA', 83.64, 0.07), PDD: quote('PDD', 87.51, -1.01) }
  const markup = html(h(USRightRail, { status: ready, quotes, overnight: null, active: 'SPX', tone, palette: 'cn', onOpenRules: () => {} }))
  assert.match(markup, /data-ux-block="us-indices"/)
  assert.match(markup, /data-ux-block="us-china"/)
  assert.match(markup, /data-ux-block="us-session"/)
  assert.match(markup, /data-sec="us:SPX"/)
  assert.match(markup, /7301\.33/)
  assert.match(markup, /href="#\/us\?code=BABA"/)
  assert.match(markup, /美东 12-18 收盘/)
  assert.match(markup, /1 涨<\/span> <span class="down">1 跌/)
  assert.match(markup, /美东 12-18 · 开市 · 北京 22:30–05:00/)
  assert.match(markup, />规则</)
  assert.doesNotMatch(markup, /LULD|PDT|熔断/, 'no rules wall in the right rail')
  assert.doesNotMatch(markup, /—/, 'symbols without a quote say 取价中 instead of a dash')
  assert.match(markup, /取价中/)
})

test('v5 W4: overnight closes fill the rail before live quotes arrive', () => {
  const overnight = { show: true, installed: true, date: '2026-12-18', groups: [{ key: 'index', label: '主要指数', items: [{ code: 'NDX', name: '纳斯达克100', close: 27826.76, prevClose: 27390, pct: 1.53, date: '2026-12-18' }] }] }
  const markup = html(h(USRightRail, { status: ready, quotes: {}, overnight, active: 'QQQ', tone, palette: 'cn', onOpenRules: () => {} }))
  assert.match(markup, /27826\.76/)
  assert.match(markup, /\+1\.53%/)
})

const candle = (patch = {}) => ({
  date: '2026-12-18', open: 664.88, high: 678, low: 663.33, close: 677.9, volume: 1e6, direction: 'bull', bodyPct: 89.4, upperWickPct: 1, lowerWickPct: 9.6,
  closePosPct: 100, rangeAtr: 1.2, rangePct: 2.2, changePct: 1.57, gapPct: 0, prevHigh: 667.68, prevLow: 660, closedAbovePrevHigh: true, closedBelowPrevLow: false,
  pattern: 'NONE', relVol: 1.13, ...patch,
})
const readbar = (patch = {}) => ({
  code: 'QQQ', kind: 'us', name: '纳指100ETF', asOf: '2026-12-18', market: 'US', currency: 'USD', tradable: true, pending: false, stale: false,
  risk: null, plan: { decision: 'WAIT', label: '观望', blocks: [], missing: [] }, scoreStatus: 'failed', scoreStatusText: '',
  reading: { candle: candle(), recent: { candles: [], bull: 3, bear: 2, flat: 0, unknown: 0, changePct: 5.83 }, score: { total: 0, factors: [], complete: true } },
  facts: [{ id: 'F1', label: 'K 线｜收盘位置', value: 100, unit: '%', asOf: '2026-12-18', source: '本地日线' }],
  notes: [], lines: ['阳线，收在全天振幅的 100% 高位[F1]。', '摆动结构：高低点同步抬升。'],
  ...patch,
})

test('v5 W4: US readbar = four conclusion cards + two lines whose numbers carry their source on hover (no F badges)', () => {
  const markup = html(h(USReadbarView, { data: readbar(), tone }))
  assert.match(markup, /data-ux-block="us-readbar"/)
  assert.equal((markup.match(/data-card=/g) ?? []).length, 4)
  assert.match(markup, /阳线 · 实体 89%/)
  assert.match(markup, /1\.13 倍/)
  assert.match(markup, /收破前高 667\.68/)
  assert.match(markup, /3 阳 2 阴 · \+5\.83%/)
  assert.match(markup, /data-evidence="F1"/, 'numbers are dotted-underlined with their source (EvidenceText)')
  assert.doesNotMatch(markup, /\[F1\]/, 'no raw F badges in the text')
  assert.match(markup, /不构成买卖建议/)
})

test('v5 W4: US readbar states', () => {
  assert.match(html(h(USReadbarView, { data: null, tone })), /正在读最近一根已收盘的日 K/)
  assert.match(html(h(USReadbarView, { data: null, error: new Error('x'), tone })), /暂时读不到/)
  assert.match(html(h(USReadbarView, { data: readbar({ reading: null, lines: [] }), tone })), /本地还没有这只的日线/)
})

test('休市时右栏和规则抽屉都写下次开市；开市日自己提前收盘时不重复写两行', () => {
  const rail = (over) => html(h(USRightRail, { status: { ...ready, ...over }, quotes: {}, overnight: null, active: 'SPX', tone, palette: 'cn', onOpenRules: () => {} }))
  const closed = { today: { date: '2026-12-25', open: false, reason: '圣诞节' }, nextOpenDay: { date: '2026-12-28', open: true, openAt: '2026-12-28 22:30' }, nextSpecialDay: { date: '2027-01-01', open: false, reason: '元旦' } }
  assert.match(rail(closed), /下次开市<\/span><span class="mono">美东 12-28（周一）· 北京 12-28 22:30 开盘/)
  assert.match(rail(closed), /接下来<\/span><span class="mono">美东 01-01 · 休市（元旦）/)
  assert.match(html(h(USRulesBody, { status: { ...ready, ...closed } })), /下次开市<\/dt><dd>美东 12-28（周一）/)
  assert.doesNotMatch(rail({}), /下次开市/)
  const friday = { date: '2026-11-27', open: true, earlyClose: '13:00', openAt: '2026-11-27 22:30' }
  const thanksgiving = rail({ today: { date: '2026-11-26', open: false, reason: '感恩节' }, nextOpenDay: friday, nextSpecialDay: friday })
  assert.match(thanksgiving, /下次开市/)
  assert.doesNotMatch(thanksgiving, /接下来/)
})
