import test from 'node:test'
import assert from 'node:assert/strict'
import { strategyVerdict } from '../../../strategyVerdict.ts'
import {
  CORE_BUILTIN_KEYS, backtestSpan, canStartTracking, checkText, filterCounts, filterItems, foldText, isTemplateBuiltin, liveText, pctText,
  sortItems, splitFolded, tradeProfile, summaryBody, staleSummaryText, showStatNow, STAT_NOW_AFTER_MS, pendingCheckText } from './libraryModel.ts'

const bt = (patch = {}) => ({
  available: true, from: '2014-01-02', to: '2026-12-18', cagr: 0.05, benchCagr: 0.04, oosCagr: 0.03, oosBenchCagr: 0.02, maxDD: -0.2, trades: 12, turnover: 1.24, ...patch,
})
const item = (key, patch = {}) => ({
  key, kind: 'rule', kindLabel: '条件择时', source: key.startsWith('builtin:') ? 'builtin' : 'user', name: key, summary: '', target: null,
  specVersion: 'x', uses: [], editable: false, copyable: true, homeable: false, hidden: false, home: false, homeStale: false, origin: null,
  backtest: null, check: null, live: null, bindings: [], ...patch,
})

const BUILTINS = [
  'builtin:thermo-valuation', 'builtin:thermo-layered', 'builtin:thermo-signal', 'builtin:ma200',
  'builtin:phased-dip', 'builtin:turtle-breakout', 'builtin:dual-ma', 'builtin:a', 'builtin:b', 'builtin:c', 'builtin:rot-1', 'builtin:rot-2', 'builtin:rot-3',
].map((key) => item(key))

const AVOID = { backtest: bt({ cagr: 0.01, benchCagr: 0.04 }) }

test('还没有结论时只摊开 4 条核心内置，其余模板类折叠，我的与 AI 不折叠', () => {
  assert.equal(CORE_BUILTIN_KEYS.length, 4)
  const all = [item('cs:1'), item('cs:2', { source: 'ai' }), ...BUILTINS]
  const { shown, folded } = splitFolded(all, 'all', false)
  assert.deepEqual(shown.map((x) => x.key), ['cs:1', 'cs:2', ...CORE_BUILTIN_KEYS])
  assert.ok(folded.length === 9 && folded.every(isTemplateBuiltin))
  assert.equal(splitFolded(all, 'all', true).folded.length, 0, '展开后全部摊开')
  assert.match(foldText(folded), /^另有 9 条内置策略（/)
})

test('有结论后按结论折叠：“不建议”的内置收起；首页在用、绑了模拟盘的、我的和 AI 的始终看得到', () => {
  const all = [
    item('builtin:ma200', AVOID), item('builtin:turtle-breakout', { backtest: bt() }), item('builtin:thermo-valuation', { ...AVOID, home: true }),
    item('builtin:dual-ma', { ...AVOID, bindings: [{ accountId: 1, accountName: 'A', allocPct: 0.3, mode: 'track' }] }), item('cs:1', AVOID), item('cs:2', { ...AVOID, source: 'ai' }),
  ]
  const { shown, folded } = splitFolded(all, 'all', false)
  assert.deepEqual(folded.map((x) => x.key), ['builtin:ma200'])
  assert.equal(shown.length, 5)
  assert.equal(foldText(folded), '另有 1 条内置策略不建议（builtin:ma200）')
  assert.equal(splitFolded(filterItems(all, 'user'), 'user', false).folded.length, 0)
})

test('“开始跟踪”：已经在记录的、只作参照的内置策略不给', () => {
  assert.equal(canStartTracking(item('builtin:ma200')), true)
  assert.equal(canStartTracking(item('builtin:ma200', { live: { tracking: true } })), false)
  assert.equal(canStartTracking(item('builtin:thermo-signal', { kind: 'thermo', copyable: false })), false)
})

test('筛选计数按来源', () => {
  const all = [item('cs:1'), item('cs:2', { source: 'ai' }), item('mf:3'), ...BUILTINS]
  assert.deepEqual(filterCounts(all), { all: 16, user: 2, ai: 1, builtin: 13 })
  assert.deepEqual(filterItems(all, 'ai').map((x) => x.key), ['cs:2'])
})

test('默认按结论：只供参考 → 暂无结论 → 不建议；同一档里首页在用 → 有绑定 → 我的 → AI → 内置', () => {
  const all = [
    item('builtin:ma200'), item('builtin:thermo-valuation'), item('cs:9', { source: 'ai' }), item('cs:1'),
    item('cs:2', { bindings: [{ accountId: 1, accountName: 'A', allocPct: 0.3, mode: 'track' }] }), item('thermo:x', { home: true, kind: 'thermo' }),
  ]
  assert.deepEqual(sortItems(all, 'default').map((x) => x.key), ['thermo:x', 'cs:2', 'cs:1', 'cs:9', 'builtin:ma200', 'builtin:thermo-valuation'])
})

test('默认排序先看结论', () => {
  const all = [item('cs:bad', AVOID), item('cs:none'), item('builtin:ok', { backtest: bt() })]
  assert.deepEqual(sortItems(all, 'default').map((x) => x.key), ['builtin:ok', 'cs:none', 'cs:bad'])
})

test('按样本外年化从高到低、按回撤从浅到深；没有数字的沉底', () => {
  const all = [item('a', { backtest: bt({ oosCagr: 0.01, maxDD: -0.3 }) }), item('b'), item('c', { backtest: bt({ oosCagr: 0.08, maxDD: -0.1 }) })]
  assert.deepEqual(sortItems(all, 'oos').map((x) => x.key), ['c', 'a', 'b'])
  assert.deepEqual(sortItems(all, 'maxdd').map((x) => x.key), ['c', 'a', 'b'])
})

test('卡片文字：回测区间、空态原因、交易画像，不写 0 冒充没有的数', () => {
  assert.equal(backtestSpan(bt()), '回测 2014–2026')
  assert.equal(backtestSpan(null), '回测')
  assert.equal(tradeProfile(bt()), '调仓 12 次 · 年换手 1.2 倍')
  assert.equal(tradeProfile(bt({ trades: null, turnover: null })), '')
  assert.equal(pctText(0.0512), '+5.1%')
  assert.equal(pctText(-0.2), '−20.0%')
  assert.equal(pctText(null), '')
})

test('体检与上线两格：没有数据写“未体检”“未跟踪”，不足 30 写积累中', () => {
  assert.deepEqual(checkText(null), { text: '未体检', status: 'none', reason: '', tip: '' })
  assert.equal(checkText({ status: 'fail' }).text, '未通过')
  assert.equal(checkText({ status: 'fail', headline: '交易次数：只有 3 轮买卖，样本太少' }).reason, '交易次数：只有 3 轮买卖，样本太少')
  assert.equal(checkText({ status: 'caution', items: [{ id: 'trades', status: 'pass' }, { id: 'perturb', status: 'caution', reason: '相邻参数一半掉到跑输' }] }).reason, '相邻参数一半掉到跑输')
  assert.equal(checkText({ status: 'pass', headline: '不该显示' }).reason, '')
  assert.deepEqual(checkText({ status: 'unsupported', reason: '大盘择时本轮不做体检' }), { text: '不适用', status: 'unsupported', reason: '', tip: '大盘择时本轮不做体检' })
  assert.equal(liveText(null), '未跟踪')
  assert.equal(liveText({ tracking: false }), '未跟踪')
  assert.equal(liveText({ tracking: true, matured: 3, minSamples: 30, verdict: 'collecting' }), '积累中 3/30')
  assert.equal(liveText({ tracking: true, matured: 31, minSamples: 30, verdict: 'win' }), '跑赢')
  assert.equal(liveText({ tracking: true, matured: 31, minSamples: 30, verdict: 'lose' }), '跑输')
})

test('v6-W7：服务端白话开头的“名称 代码：”在卡片上不重复写', () => {
  const hs300 = { name: '沪深300', code: '000300' }
  assert.equal(summaryBody('沪深300 000300：收盘价站上 200 日均线时买入；收盘价跌破 200 日均线时卖出。', hs300), '收盘价站上 200 日均线时买入；收盘价跌破 200 日均线时卖出。')
  assert.equal(summaryBody('沪深300：由外部插件给出目标仓位', hs300), '由外部插件给出目标仓位')
  assert.equal(summaryBody('估值进入便宜档满仓', hs300), '估值进入便宜档满仓', '不是以标的开头的原样')
  assert.equal(summaryBody('沪深300ETF 510300：…', hs300), '沪深300ETF 510300：…', '名字只是前缀相同的不动')
  assert.equal(summaryBody('从 A、B 里每月持有', null), '从 A、B 里每月持有')
})

test('v7-W5：标签已经写了标的时，“名称 + 空格”开头的白话也不重复', () => {
  const hs300 = { name: '沪深300', code: '000300' }
  assert.equal(summaryBody('沪深300 收盘价高于 200 日均线满仓，否则空仓', hs300), '收盘价高于 200 日均线满仓，否则空仓')
  assert.equal(summaryBody('沪深300 000300 收盘价高于 200 日均线满仓', hs300), '收盘价高于 200 日均线满仓')
  assert.equal(summaryBody('沪深300ETF 收盘价…', hs300), '沪深300ETF 收盘价…', '名字只是前缀相同的不动')
  assert.equal(summaryBody('沪深300', hs300), '')
})

test('v7-W5：排队时写说明；旧摘要写“数据截至 mm-dd · 正在更新”；30 秒后给“立即计算”', () => {
  const old = { available: true, dataTo: '2026-12-17', cagr: 0.05 }
  assert.equal(staleSummaryText({ backtest: old, pending: true }), '数据截至 12-17 · 正在更新')
  assert.equal(staleSummaryText({ backtest: old, pending: true, pendingNote: '数据同步进行中，同步完自动计算' }), '数据截至 12-17 · 数据同步进行中，同步完自动计算')
  assert.equal(staleSummaryText({ backtest: old, pending: false }), '')
  assert.equal(staleSummaryText({ backtest: null, pending: true }), '')
  assert.equal(showStatNow({ pending: true }, STAT_NOW_AFTER_MS - 1, false), false)
  assert.equal(showStatNow({ pending: true }, STAT_NOW_AFTER_MS, false), true)
  assert.equal(showStatNow({ pending: true }, 0, true), true, '轮询停了也给')
  assert.equal(showStatNow({ pending: false }, STAT_NOW_AFTER_MS * 2, true), false)
})

test('v7-W5b：多因子等体检结果时写“体检计算中，约几分钟”，不写“未体检”', () => {
  assert.equal(pendingCheckText({ kind: 'multifactor', pending: true, check: null }), '体检计算中，约几分钟')
  assert.equal(pendingCheckText({ kind: 'multifactor', pending: true, check: { status: 'none' } }), '体检计算中，约几分钟')
  assert.equal(pendingCheckText({ kind: 'multifactor', pending: true, check: { status: 'pass' } }), '', '有旧结论就照常显示')
  assert.equal(pendingCheckText({ kind: 'multifactor', pending: false, check: null }), '', '不在排队时照常写未体检')
  assert.equal(pendingCheckText({ kind: 'rule', pending: true, check: null }), '', '规则策略体检一两秒就算完')
})

test('规则更新的旧摘要和体检统一提示重算', () => {
  const pendingNote = '规则更新，正在重算'
  const strategy = item('cs:1', { pending: true, pendingNote })
  assert.equal(strategyVerdict(strategy).text, pendingNote)
  assert.equal(pendingCheckText(strategy), pendingNote)
})

test('策略卡在到期数和可比数不同时写清分母，持平与缺数据分开', () => {
  const live = { tracking: true, matured: 30, minSamples: 30, excessN: 15, verdict: 'collecting' }
  assert.match(liveText(live), /到期 30 · 可比 15\/30/)
  assert.match(liveText({ ...live, excessN: 30, avgExcess: 0, verdict: 'tie' }), /持平/)
  assert.match(liveText({ ...live, excessN: 30, avgExcess: -.01, verdict: 'lose' }, 'rotation'), /跑输.*标的池等权/)
  assert.equal(liveText({ ...live, note: '正在重算' }), '正在重算')
})
