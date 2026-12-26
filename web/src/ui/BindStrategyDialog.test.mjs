import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'

const { autoSimBlockReason, bindBlockReason, bindTargetNote, bindingOrderSummary, nextEvalText, BIND_MODES, DEFAULT_BIND_ALLOC } = await import('./BindStrategyDialog.tsx')
const { bindingLiveText, bindingCheckTag, bindingPreviewKey, finishPreview, proposalDifference } = await import('../pages/portfolio/SimFollow.tsx')

test('只比较同策略同日待确认的原提案，显示预算和每只证券的试算差额', () => {
  const buy = { code: '510300', side: 'buy', qty: 74800 }
  const proposal = { mode: 'proposal', status: 'pending', signalDate: '2026-12-25', strategyKey: 'a', plan: { orders: [buy], budget: 299137.60 } }
  const pv = { date: proposal.signalDate, strategyKey: 'a', names: { '510300': '沪深300ETF' }, plan: { orders: [{ ...buy, qty: 74900 }], budget: 299535 } }
  const diff = preview => proposalDifference(proposal, preview)
  assert.match(diff(pv), /预算增加 397.40 元，沪深300ETF 510300 多买 100 股。确认的是原提案/)
  assert.equal(buy.qty, 74800)
  for (const other of [undefined, '', '失败', { ...pv, strategyKey: 'b' }, { ...pv, date: '2026-12-24' }, { ...pv, plan: proposal.plan }]) assert.equal(diff(other), '')
  assert.equal(proposalDifference({ ...proposal, status: 'submitted' }, pv), '')
  assert.match(diff({ ...pv, plan: { orders: [], budget: 299100 } }), /预算减少 37.60 元，沪深300ETF 510300 少买 74,800 股/)
  const otherSide = diff({ ...pv, plan: { orders: [{ ...buy, side: 'sell' }] } })
  assert.match(otherSide, /少买 74,800 股.*多卖 74,800 股/)
  assert.doesNotMatch(otherSide, /预算/)
})

test('已有跟踪回填额度和方式，账户空余与单策略可调上限分开计算', async () => {
  const { bindingDefaults } = await import('./BindStrategyDialog.tsx')
  const a = { strategyKey: 'cs:1', allocPct: .3, mode: 'proposal' }
  const b = { strategyKey: 'cs:2', allocPct: .3, mode: 'track' }
  assert.deepEqual(bindingDefaults([a, b], a.strategyKey, 'track'), { modifying: true, alloc: 30, mode: 'proposal', free: 40, limit: 70 })
  assert.deepEqual(bindingDefaults([{ ...b, allocPct: .125 }], b.strategyKey), { modifying: true, alloc: 12.5, mode: 'track', free: 87.5, limit: 100 })
  assert.deepEqual(bindingDefaults([b], a.strategyKey, 'track'), { modifying: false, alloc: 30, mode: 'track', free: 70, limit: 70 })
})

test('跟踪设置改变就撤下旧试算，迟到的成功或错误不能写回新清单', () => {
  const row = { accountId: 1, id: 7, strategyKey: 'cs:9', specVersion: 'v1', allocPct: .3, mode: 'track' }
  const key = bindingPreviewKey(row)
  for (const change of [{ accountId: 2 }, { id: 8 }, { strategyKey: 'cs:8' }, { specVersion: 'v2' }, { allocPct: .1 }, { mode: 'proposal' }]) {
    assert.notEqual(bindingPreviewKey({ ...row, ...change }), key)
  }
  const pending = { [key]: { seq: 2, value: '' } }
  assert.deepEqual(finishPreview({}, key, 1, '已移除'), {})
  assert.equal(finishPreview(pending, key, 1, '旧请求失败'), pending)
  assert.equal(finishPreview(pending, key, 2, '新结果')[key].value, '新结果')
})

test('跟踪试算只列有委托的方向，空清单只显示能核实的原因', () => {
  const summary = (sides, emptyReason) => bindingOrderSummary({ plan: { orders: sides.map(side => ({ side })), emptyReason } })
  assert.equal(summary(['buy']), '买入 1 笔')
  assert.equal(summary(['sell']), '卖出 1 笔')
  assert.equal(summary(['sell', 'buy', 'buy']), '买入 2 笔 · 卖出 1 笔')
  assert.equal(summary([], '预算不足一手'), '预算不足一手')
  assert.equal(summary([]), '未生成委托')
})

const rule = (over = {}) => ({ key: 'cs:1', kind: 'rule', kindLabel: '条件择时', source: 'user', name: '均线', summary: '', target: { kind: 'stock', code: '600000', name: '浦发银行' }, copyable: true, hidden: false, check: null, bindings: [], ...over })

test('“自动模拟”不可选：AI 来源、AI 副本、未体检、体检未通过（V9、方案 D7 / C3）', () => {
  assert.match(autoSimBlockReason(rule({ source: 'ai' }), 'pass'), /AI 生成/, 'AI 来源即使体检通过也不行')
  assert.match(autoSimBlockReason(rule({ source: 'ai', kind: 'rotation' }), 'pass'), /AI 生成/, 'AI 副本（来源仍是 ai）')
  assert.match(autoSimBlockReason(rule(), 'none'), /还没有体检/)
  assert.match(autoSimBlockReason(rule(), undefined), /还没有体检/)
  assert.match(autoSimBlockReason(rule(), 'fail'), /体检未通过/)
  assert.equal(autoSimBlockReason(rule(), 'pass'), '')
  assert.equal(autoSimBlockReason(rule(), 'caution'), '')
  assert.equal(autoSimBlockReason(rule({ kind: 'thermo', source: 'builtin' }), 'unsupported'), '', '温度计不体检，不拦')
  // v7-W5b：多因子按体检结果拦，口径和规则策略一致。
  assert.match(autoSimBlockReason(rule({ kind: 'multifactor' }), undefined), /还没有体检结果/, '多因子未体检要拦')
  assert.match(autoSimBlockReason(rule({ kind: 'multifactor' }), 'fail'), /体检未通过/)
  assert.equal(autoSimBlockReason(rule({ kind: 'multifactor' }), 'pass'), '', '多因子体检通过可以')
})

test('不能上模拟盘的策略写明原因', () => {
  assert.match(bindBlockReason(rule({ key: 'builtin:thermo-signal', kind: 'thermo', source: 'builtin', copyable: false })), /只作参照/)
  assert.match(bindBlockReason(rule({ target: { kind: 'index', code: '000905', name: '中证500' } })), /场内 ETF/)
  assert.equal(bindBlockReason(rule({ target: { kind: 'index', code: '000300', name: '沪深300' } })), '')
  assert.match(bindTargetNote(rule({ target: { kind: 'index', code: '000300', name: '沪深300' } })), /510300/)
  assert.match(bindTargetNote(rule({ kind: 'thermo', source: 'builtin' })), /510300/)
  assert.match(bindTargetNote(rule({ kind: 'multifactor', target: null })), /首次提案.*非调仓日/)
})

test('方式三种，资金上限默认 30%，下次评估写到分钟', () => {
  assert.deepEqual(BIND_MODES.map((m) => m.mode), ['track', 'proposal', 'auto_sim'])
  assert.equal(DEFAULT_BIND_ALLOC, 30)
  assert.equal(nextEvalText('2026-12-21T15:30:00+08:00'), '12-21 15:30（收盘同步后）')
  assert.equal(nextEvalText(''), '')
})

test('绑定行：上线以来的一句话带“上线”，不写分档；体检标记只对要体检的策略显示', () => {
  const live = (over) => ({ live: { tracking: true, recorded: 3, matured: 0, minSamples: 30, horizon: 20, hitRate: null, avgExcess: null, verdict: 'collecting', firstDue: '2027-01-15', ...over } })
  assert.equal(bindingLiveText(live({})), '上线：已记录 3 · 到期 0/30 · 首批约 01-15 到期')
  assert.match(bindingLiveText(live({ verdict: 'lose', matured: 31, avgExcess: -0.012 })), /^上线以来跑输满仓持有标的 -1\.2%/)
  assert.equal(bindingLiveText(live({ verdict: 'none', tracking: false })), '上线：未跟踪')
  assert.match(bindingLiveText({ kind: 'rotation', ...live({ verdict: 'win', matured: 30, avgExcess: 0.01 }) }), /跑赢标的池等权 \+1\.0%/)
  assert.match(bindingLiveText({ kind: 'multifactor', ...live({ verdict: 'win', matured: 30, avgExcess: 0.01 }) }), /跑赢沪深300/)
  for (const text of [bindingLiveText(live({})), bindingLiveText(live({ verdict: 'win', matured: 30, avgExcess: 0.01 }))]) {
    assert.doesNotMatch(text, /值得信|待观察|不建议参考|回测/)
  }
  assert.equal(bindingCheckTag({ checkStatus: 'fail' }).text, '未通过体检')
  assert.equal(bindingCheckTag({ checkStatus: 'none' }).text, '未体检')
  assert.equal(bindingCheckTag({ checkStatus: 'unsupported' }), null)
  assert.equal(bindingCheckTag({ checkStatus: 'pass' }), null)
})

test('v7：当天分数不完整时，策略跟踪那一行只写一句，解释放悬停', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('../pages/portfolio/SimFollow.tsx', import.meta.url), 'utf8')
  assert.match(src, /\{b\.hold && <p[^>]*data-field="hold" title=\{b\.hold\.tip\}>\{b\.hold\.text\}<\/p>\}/)
  assert.match(src, /b\.hold\?\.long && <span className="tag tag-bad"[^>]*title="[^"]*数据健康/, '连续多天取不到时单独醒目提示')
  assert.match(src, /pv\.gap && /, '立即试算写明那天的数据不完整')
  assert.match(src, /emptyReason=\{pv\.plan\.emptyReason /, '立即试算沿用计划的不下单原因')
})

test('规则更新时自动模拟保持拦截并说明原因', () => {
  const pendingNote = '规则更新，正在重算'
  assert.equal(bindingCheckTag({ checkStatus: 'updating' })?.text, pendingNote)
  assert.equal(autoSimBlockReason(rule(), 'updating'), pendingNote)
  assert.equal(autoSimBlockReason(rule({ pendingNote }), undefined), pendingNote)
})

test('绑定行只用可比样本给结论，已有到期不再预告首批', () => {
  const text = (patch) => bindingLiveText({ kind: 'rule', live: { tracking: true, recorded: 38, matured: 30, excessN: 15,
    minSamples: 30, horizon: 20, verdict: 'collecting', firstDue: '2026-11-16', ...patch } })
  assert.match(text({}), /到期 30 · 可比 15\/30/)
  assert.doesNotMatch(text({}), /首批|跑赢|跑输/)
  assert.match(text({ verdict: 'tie', excessN: 30, avgExcess: 0 }), /持平/)
  assert.match(text({ verdict: 'unknown', note: '规则更新，正在重算' }), /正在重算/)
})
