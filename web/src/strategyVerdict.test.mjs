// 用例里的数字都是编的，只为踩在界线两边；内置策略的真实数字会随数据和回测修正变，不写进测试。
import test from 'node:test'
import assert from 'node:assert/strict'
import { benchText, judgeBacktest, noFollowText, strategyVerdict, VERDICT_LABEL, VERDICT_RULES } from './strategyVerdict.ts'

const bt = (patch = {}) => ({
  available: true, from: '2014-01-02', to: '2026-01-02', split: '2021-01-01', cagr: 0.08, benchCagr: 0.05, oosCagr: 0.04, oosBenchCagr: 0.02,
  maxDD: -0.2, trades: 40, turnover: 2, benchmark: '标的买入持有', dataTo: '2026-01-02', ...patch,
})
const check = (patch = {}) => ({ status: 'pass', dataTo: '2026-01-02', items: [], backtest: { benchMaxDD: -0.45 }, ...patch })
const item = (patch = {}) => ({ kind: 'rule', kindLabel: '条件择时', source: 'builtin', target: { kind: 'index', code: '000300', name: '沪深300' }, backtest: bt(), check: check(), live: null, pending: false, ...patch })
const level = (patch) => strategyVerdict(item(patch)).level
/** 一句话里有几个数字；“沪深300”是名字、“2021 年以来”是时间、“另有 N 条”是条数，不算。 */
const numbers = (text) => (text.replaceAll('沪深300', '').replace(/\d{4} 年( \d+ 月)?以来|另有 \d+ 条/g, '').match(/\d+(\.\d+)?/g) ?? []).length
const state = (v, id) => v.checks.find((c) => c.id === id)?.state

test('选股原方案保存到策略库后，年化差正负 0.1 个百分点仍算持平', () => {
  const verdict = (cagr, presetId) => strategyVerdict(item({ kind: 'multifactor', presetId, backtest: bt({ cagr, maxDD: -0.45 }) }))
  for (const value of [0.049, 0.051]) {
    const v = verdict(value, 'big-value')
    assert.match(v.text, /持平/)
    assert.equal(state(v, 'full'), 'no')
    assert.doesNotMatch(v.text, /[高低] 0\.1/)
  }
  assert.equal(verdict(0.04899, 'big-value').level, 'avoid')
  assert.equal(verdict(0.05101, 'big-value').level, 'follow')
  assert.equal(verdict(0.049).level, 'avoid')
  assert.equal(verdict(0.051).level, 'follow')
})

test('每一条都满足才写“可以跟”，理由写年化差和回撤差', () => {
  const v = strategyVerdict(item())
  assert.deepEqual([v.level, v.label, v.text, v.gap], ['follow', '可以跟', '年化比一直拿着沪深300 高 3.0 个百分点，最大回撤小 25.0 个百分点', ''])
  assert.ok(v.checks.every((c) => c.state === 'ok'))
  assert.equal(v.checks[0].detail, '策略 +8.0%，基准 +5.0%（一直拿着沪深300）')
})

test('任何一条不满足或缺数据都不能写“可以跟”', () => {
  const cases = {
    样本外跑输: [{ backtest: bt({ oosCagr: 0.019 }) }, /但 2021 年以来跑输基准$/],
    样本外没赚钱: [{ backtest: bt({ oosCagr: 0, oosBenchCagr: -0.05 }) }, /但 2021 年以来没赚钱$/],
    全程没赚钱: [{ backtest: bt({ cagr: -0.01, benchCagr: -0.03 }) }, /全程没赚钱/],
    回撤更大: [{ backtest: bt({ maxDD: -0.46 }) }, /最大回撤大 1\.0 个百分点/],
    回测太短: [{ backtest: bt({ from: '2021-06-01', split: '2023-01-01' }) }, /回测只有 4\.6 年/],
    样本外太短: [{ backtest: bt({ split: '2024-06-01' }) }, /但 2024 年 6 月以来才 1\.6 年，太短$/],
    调仓太少: [{ backtest: bt({ trades: 9 }) }, /只调仓 9 次，样本太少/],
    缺调仓次数: [{ backtest: bt({ trades: null }) }, /不过调仓次数还没接上$/],
    体检没通过: [{ check: check({ status: 'fail', items: [{ id: 'trades', status: 'fail' }] }) }, /体检没通过：交易次数太少/],
    体检有疑点: [{ check: check({ status: 'caution', items: [{ id: 'cost', status: 'caution' }] }) }, /体检有疑点：交易成本高一点就跑不赢/],
    没有体检: [{ check: null }, /不过还没做体检$/],
    缺样本外: [{ backtest: bt({ oosCagr: null, oosBenchCagr: null }) }, /不过 2021 年以来的表现还没单独算$/],
    缺最大回撤: [{ backtest: bt({ maxDD: null }) }, /不过最大回撤还没算出来$/],
    缺区间: [{ backtest: bt({ from: undefined }) }, /不过回测的起止日期还没接上$/],
    体检是另一天的数据: [{ check: check({ dataTo: '2025-12-31' }) }, /不过还没做体检$/],
    上线跑输: [{ live: { tracking: true, matured: 30, minSamples: 30, verdict: 'lose' } }, /上线以来跑输基准/],
    AI生成: [{ source: 'ai' }, /AI 写规则时看过这段历史/],
  }
  for (const [name, [patch, text]] of Object.entries(cases)) {
    const v = strategyVerdict(item(patch))
    assert.equal(v.level, 'reference', name)
    assert.match(v.text, text, name)
    assert.ok(v.gap, `${name}：要有“差在哪”`)
    assert.ok(numbers(v.text) <= 2, `${name}：一句结论不超过 2 个数字：${v.text}`)
    assert.ok(v.checks.some((c) => c.state !== 'ok'), name)
    assert.doesNotMatch(JSON.stringify([v.text, v.gap, v.checks]), /样本外|缺/, `${name}：不写行话，也不写“缺……”`)
    assert.equal(v.todo, /还没|要等/.test(v.gap) && name !== 'AI生成', `${name}：分清是数据没接上还是策略不达标`)
  }
})

test('界线：差 0.1 个百分点算高过基准，不到算差不多；回撤一样大、正好 5 年和 2 年算满足', () => {
  assert.equal(level({ backtest: bt({ cagr: 0.051 }) }), 'follow')
  const tie = strategyVerdict(item({ backtest: bt({ cagr: 0.0509 }) }))
  assert.deepEqual([tie.level, tie.gap], ['reference', '和基准差不多'])
  assert.match(tie.text, /差不多/)
  assert.equal(level({ backtest: bt({ cagr: 0.0491 }) }), 'reference')
  assert.equal(level({ backtest: bt({ trades: 10 }) }), 'follow')
  assert.equal(level({ backtest: bt({ maxDD: -0.45 }) }), 'follow')
  assert.equal(level({ backtest: bt({ oosCagr: 0.02 }) }), 'follow', '样本外打平不算输')
  assert.equal(level({ backtest: bt({ from: '2021-01-01', split: '2024-01-02' }) }), 'follow')
})

test('跑输基准：少 0.5 个百分点以内且回撤小三分之一以上归“只供参考”，差一点都归“不建议”', () => {
  const lag = (cagr, maxDD, benchMaxDD = -0.45) => strategyVerdict(item({ backtest: bt({ cagr, maxDD }), check: check({ backtest: { benchMaxDD } }) }))
  const steady = lag(0.045, -0.3)
  assert.deepEqual([steady.level, steady.text], ['reference', '少赚 0.5 个百分点，最大回撤小 15.0 个百分点'])
  assert.equal(lag(0.0449, -0.3).level, 'avoid', '多差一点')
  assert.equal(lag(0.045, -0.301).level, 'avoid', '回撤没小到三分之一')
  assert.equal(lag(0.02, -0.05).level, 'avoid', '差太多，回撤再小也不建议')
  assert.ok(numbers(lag(0.02, -0.05).text) <= 2 && numbers(steady.text) <= 2)
  assert.match(lag(0.02, -0.05).text, /^年化比一直拿着沪深300 低 3\.0 个百分点，最大回撤小 40\.0 个百分点$/)
  assert.equal(level({ backtest: bt({ cagr: -0.001, benchCagr: 0.002, maxDD: -0.1 }) }), 'avoid', '自己都没赚钱不算稳')
})

test('大盘择时用同次回测的基准回撤，旧摘要等重算，不把缺体检当通过', () => {
  const thermo = (patch) => strategyVerdict(item({ kind: 'thermo', kindLabel: '大盘择时',
    backtest: bt({ benchmark: '沪深300 买入持有', ...patch }), check: { status: 'unsupported' } }))
  const v = thermo({ benchMaxDD: -0.45 })
  assert.deepEqual([v.level, state(v, 'dd'), state(v, 'check')], ['reference', 'ok', 'missing'])
  assert.match(v.text, /回撤比一直拿着沪深300 小 25\.0 个百分点/)
  assert.doesNotMatch(JSON.stringify(v), /还没接上/)
  assert.equal(thermo({ cagr: 0.047, benchMaxDD: -0.45 }).level, 'reference')
  assert.equal(state(thermo({ benchMaxDD: 0 }), 'dd'), 'no')
  for (const benchMaxDD of [null, undefined]) {
    const old = thermo({ benchMaxDD })
    assert.equal(old.level, 'none')
    assert.match(old.text, /正在重算/)
  }
})

test('少赚但稳很多：样本外、体检、上线有一条不好，就接在好话后面写出来', () => {
  const steady = (patch = {}, more = {}) => strategyVerdict(item({ backtest: bt({ cagr: 0.047, maxDD: -0.2, ...patch }), ...more }))
  const good = '少赚 0.3 个百分点，最大回撤小 25.0 个百分点'
  assert.equal(steady().text, good, '别的都满足时才只写好话')
  const cases = [
    [steady({ oosCagr: -0.01, oosBenchCagr: -0.05 }), '，但 2021 年以来没赚钱'],
    [steady({ oosCagr: 0.01 }), '，但 2021 年以来跑输基准'],
    [steady({}, { check: check({ status: 'fail', items: [{ id: 'perturb', status: 'fail' }] }) }), '，但体检没通过'],
    [steady({}, { check: check({ status: 'caution' }) }), '，但体检有疑点'],
    [steady({}, { live: { tracking: true, matured: 30, minSamples: 30, verdict: 'lose' } }), '，但上线跑输基准'],
    [steady({ oosCagr: -0.01 }, { check: check({ status: 'fail' }), live: { tracking: true, matured: 30, minSamples: 30, verdict: 'lose' } }), '，但上线跑输基准，另有 3 条不满足'],
    [steady({ trades: 6 }), '，但调仓次数太少'],
  ]
  for (const [v, bad] of cases) {
    assert.deepEqual([v.level, v.text], ['reference', good + bad])
    assert.ok(numbers(v.text) <= 2, v.text)
  }
  assert.equal(steady({}, { kind: 'multifactor', check: check({ status: 'none' }), pending: true }).level, 'avoid', '体检没算完就没有基准回撤，不能当成稳')
})

test('策略自己的短板排在“数据还没接上”前面', () => {
  const v = strategyVerdict(item({ backtest: bt({ oosCagr: null, oosBenchCagr: null }), check: check({ status: 'caution' }) }))
  assert.deepEqual([v.gap, v.todo], ['体检有疑点', false])
})

test('调仓太少又跑输基准的归“不建议”：先看跑没跑赢', () => {
  assert.equal(level({ backtest: bt({ cagr: 0.01, trades: 3 }) }), 'avoid')
})

test('首页依据、选股方案用同一个函数：只给手上有的字段，没有的写还没算，不会写成“可以跟”', () => {
  const preset = (cagr) => judgeBacktest({ cagr, benchCagr: 0.05, bench: '沪深300', from: '2020-01-02', to: '2026-01-02', maxDD: -0.3, trades: 37 })
  assert.deepEqual([preset(0.1).level, preset(0.1).text], ['reference', '年化比沪深300 高 5.0 个百分点，不过没用来定规则的那几年的表现还没单独算'])
  assert.deepEqual([preset(-0.2).level, preset(-0.2).text], ['avoid', '年化比沪深300 低 25.0 个百分点'])
  const { kind, kindLabel, source, target, pending, ...facts } = item()
  const direct = judgeBacktest({ ...facts.backtest, bench: benchText(item()), kindLabel: '条件择时', benchMaxDD: facts.check.backtest.benchMaxDD, check: facts.check, live: facts.live })
  assert.deepEqual(direct, strategyVerdict(item()), '同一条策略在两处说同样的话')
})

test('没算出来时写“暂无结论”和原因，不猜', () => {
  const text = (patch) => { const v = strategyVerdict(item(patch)); assert.equal(v.level, 'none'); return v.text }
  assert.equal(text({ backtest: null }), '还没有回测')
  assert.equal(text({ backtest: null, pending: true }), '回测正在后台计算')
  assert.equal(text({ backtest: null, pending: true, pendingNote: '数据同步进行中，同步完自动计算' }), '数据同步进行中，同步完自动计算')
  assert.equal(text({ backtest: bt({ available: false, reason: '缺估值数据' }) }), '缺估值数据')
  assert.equal(text({ backtest: bt({ benchCagr: null }) }), '回测的年化还没算出来')
  assert.equal(text({ backtest: bt({ cagr: Number.NaN }) }), '回测的年化还没算出来')
  assert.equal(text({ kind: 'multifactor', check: null, pending: true }), '体检还在算，算完给结论')
})

test('上线：不满次数不影响结论；AI 生成的上线跑赢后才可能“可以跟”', () => {
  assert.equal(level({ live: { tracking: true, matured: 29, minSamples: 30, verdict: 'lose' } }), 'follow')
  assert.equal(level({ source: 'ai', live: { tracking: true, matured: 29, minSamples: 30, verdict: 'win' } }), 'reference')
  assert.equal(level({ source: 'ai', live: { tracking: true, matured: 30, minSamples: 30, verdict: 'win' } }), 'reference', '缺可比次数不推断达标')
  assert.equal(level({ source: 'ai', live: { tracking: true, matured: 30, excessN: 30, minSamples: 30, verdict: 'win' } }), 'follow')
})

test('多因子摘要没有样本外时用体检那次回测的，起点也从那里取', () => {
  const v = strategyVerdict(item({ kind: 'multifactor', backtest: bt({ split: '', oosCagr: null, oosBenchCagr: null, benchmark: '沪深300' }),
    check: check({ backtest: { split: '2021-01-01', oosCagr: 0.03, oosBenchCagr: 0.02, benchMaxDD: -0.45 } }) }))
  assert.equal(v.level, 'follow')
  assert.equal(state(v, 'oos'), 'ok')
})

test('基准写成白话', () => {
  const name = (benchmark, target = null) => benchText({ backtest: { benchmark }, target })
  assert.equal(name('标的买入持有', { kind: 'fund', name: '某 ETF' }), '一直拿着某 ETF')
  assert.equal(name('沪深300 买入持有'), '一直拿着沪深300')
  assert.equal(name('标的池等权买入持有'), '平均拿着池子里的几只')
  assert.equal(name(undefined), '基准')
})

test('没有一条“可以跟”时说清差在哪；有“可以跟”或都没算完时不写', () => {
  const ref = strategyVerdict(item({ backtest: bt({ oosCagr: -0.01, oosBenchCagr: -0.05 }) }))
  const bad = strategyVerdict(item({ backtest: bt({ cagr: 0.01 }) }))
  const none = strategyVerdict(item({ backtest: null }))
  assert.equal(noFollowText([ref, bad, bad, none]), '现在没有哪条达到“可以跟”，差在：年化比基准低的 2 条，2021 年以来没赚钱的 1 条。')
  const todo = strategyVerdict(item({ kind: 'thermo', kindLabel: '大盘择时', backtest: bt({ benchMaxDD: -0.45 }), check: { status: 'unsupported' } }))
  assert.equal(noFollowText([bad, todo, todo]), '现在没有哪条达到“可以跟”，差在：年化比基准低的 1 条。还有 2 条是我们的数据没接全，不是策略的问题：大盘择时暂不支持体检。')
  assert.equal(noFollowText([todo]), '现在没有哪条达到“可以跟”。还有 1 条是我们的数据没接全，不是策略的问题：大盘择时暂不支持体检。')
  assert.equal(noFollowText([strategyVerdict(item()), bad]), '')
  assert.equal(noFollowText([none]), '')
  assert.equal(noFollowText([]), '')
})

test('规则说明覆盖每一档，不写行话', () => {
  assert.doesNotMatch(JSON.stringify(VERDICT_RULES), /样本外|缺/)
  assert.deepEqual(VERDICT_RULES.map((r) => r.level), Object.keys(VERDICT_LABEL))
})

test('内置规则正在重算时不沿用旧结论，同版行情更新时仍可看上次成绩', () => {
  const pendingNote = '规则更新，正在重算'
  for (const backtest of [null, bt()]) {
    const v = strategyVerdict(item({ pending: true, pendingNote, backtest }))
    assert.deepEqual([v.level, v.text, v.gap, v.checks], ['none', pendingNote, '', []])
  }
  const direct = judgeBacktest({ ...bt(), bench: '沪深300', pending: true, pendingNote })
  assert.deepEqual([direct.level, direct.text, direct.checks], ['none', pendingNote, []])
  assert.equal(level({ pending: true, pendingNote: '数据同步进行中' }), 'follow')
})

test('历史更正后保留数字，暂不评胜负', () => {
  const pendingNote = '数据有更正，正在重算'
  const v = strategyVerdict({ kind: 'multifactor', pending: true, pendingNote, backtest: bt({ cagr: -0.3 }) })
  assert.equal(v.level, 'none')
  assert.equal(v.text, pendingNote)
})

test('AI 策略需要可比次数满额并跑赢，不能用方向命中数或到期数代替', () => {
  const strategy = (patch) => strategyVerdict(item({ source: 'ai', live: {
    tracking: true, matured: 45, hitN: 45, minSamples: 30, verdict: 'win', excessN: 29, ...patch,
  } }))
  assert.equal(strategy({}).level, 'reference')
  assert.match(strategy({}).checks.find(c => c.id === 'live').detail, /可比 29\/30/)
  assert.equal(strategy({ excessN: 30 }).level, 'follow')
  assert.equal(strategy({ excessN: 30, verdict: 'tie' }).level, 'reference')
  assert.equal(state(strategy({ excessN: 30, verdict: 'lose' }), 'live'), 'no')
})
