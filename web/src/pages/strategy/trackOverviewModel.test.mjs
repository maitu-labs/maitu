import test from 'node:test'
import assert from 'node:assert/strict'
import {
  backtestEmptyText, backtestExcessCell, backtestHitCell, backtestSamplesCell, backtestVerdictCell, collectingTip, GROUP_LABEL, headlineText,
  liveCollectingCell, liveExcessCell, liveRecordCell, liveSettled, liveAnswers, liveVerdictCell, presetSignalRow, pushHint, shortDate, sortRows, zeroSignalReason,
} from './trackOverviewModel.ts'

const NOW = new Date('2026-12-19T12:00:00+08:00')

const live = (patch = {}) => ({
  recorded: 0, matured: 0, minSamples: 30, hitRate: null, avgExcess: null, maxDD: null, observed: 0, versioned: false, verdict: 'collecting',
  excessOf: '20 个交易日后相对沪深300 的超额（平均）', ...patch,
})

const row = (patch = {}) => ({
  key: 'position', kind: 'position', subject: 'CN', label: '仓位建议', desc: '', group: 'market',
  backtest: {
    available: true, from: '2014-01-02', to: '2026-12-10', unit: '交易日', n: 3100, hitRate: 0.54, avgExcess: 0.019, maxDD: -0.2377,
    baseline: '买入持有', annual: true, approx: false, verdict: 'win',
    sampleOf: '回测区间里建议仓位不是 50% 的交易日', hitOf: '同向的比例', excessOf: '年化收益差', maxDDOf: '净值最大回撤',
  },
  live: live({ versioned: true }),
  push: { enabled: false, configurable: false, master: false },
  ...patch,
})

const overview = (patch = {}) => ({ horizon: 20, minSamples: 30, anyMatured: false, rows: [row()], ...patch })

test('按内置方案 ID 定位，不按同名或同 ID 的策略跳转', () => {
  const preset = row({ group: 'screener', subject: 'big-value' })
  const rows = [row({ group: 'strategy', subject: 'big-value' }), row({ group: 'screener', subject: 'garp' }), preset]
  assert.equal(presetSignalRow(rows, 'big-value'), preset)
  assert.equal(presetSignalRow(rows, 'missing'), undefined)
  assert.equal(presetSignalRow(rows, ''), undefined)
})

test('回测段：样本带单位、超额年化写“/年”，结论写“跑赢 / 跑输 + 基准”，口径都在悬停里且带“回测”', () => {
  const r = row()
  assert.deepEqual(
    [backtestSamplesCell(r).text, backtestHitCell(r).text, backtestExcessCell(r).text, backtestVerdictCell(r).text],
    ['3,100 交易日', '54%', '+1.9%/年', '跑赢买入持有'],
  )
  assert.equal(backtestSamplesCell(r).sub, '2014–2026')
  assert.equal(backtestExcessCell(r).tone, 'up')
  for (const cell of [backtestSamplesCell(r), backtestHitCell(r), backtestExcessCell(r), backtestVerdictCell(r)]) assert.match(cell.tip, /^回测：/)

  // 择时：不是年化，跑输基准时结论用 warn 色
  const timing = row({ kind: 'timing', backtest: { ...r.backtest, unit: '次', n: 20, avgExcess: -0.022, annual: false, baseline: '随机买入', verdict: 'lose' } })
  assert.equal(backtestExcessCell(timing).text, '−2.2%')
  assert.equal(backtestExcessCell(timing).tone, 'down')
  assert.deepEqual([backtestVerdictCell(timing).text, backtestVerdictCell(timing).tone], ['跑输随机买入', 'warn'])

  // 选股方案：近似回测写在样本格下面
  const preset = row({ group: 'screener', backtest: { ...r.backtest, unit: '期', n: 37, approx: true, baseline: '沪深300', from: '2023-12-12' } })
  assert.equal(backtestSamplesCell(preset).sub, '近似回测 2023–2026')
  assert.match(backtestSamplesCell(preset).tip, /近似回测/)
  const updating = backtestSamplesCell({ ...preset, backtest: { ...preset.backtest, approx: false, updating: true } })
  assert.equal(updating.text, '37 期 · 正在更新')
  assert.equal(updating.sub, '截至 2026-12-10')

  // 没有回测：格子为空，整段合成一句原因；没有方向的信号命中率写“不适用”
  const none = row({ backtest: { available: false, n: 0, hitRate: null, avgExcess: null, maxDD: null, annual: false, approx: false, verdict: 'none', note: '没有历史回放，只看上线以来' } })
  assert.equal(backtestSamplesCell(none), null)
  assert.equal(backtestEmptyText(none), '没有历史回放，只看上线以来')
  assert.equal(backtestHitCell(row({ backtest: { ...r.backtest, hitRate: null } })).text, '不适用')
})

test('上线段：积累中写“记录 n · 到期 m/30”和首批到期日，不给比率；悬停写清楚怎么算', () => {
  const r = row({ live: live({ recorded: 7, since: '2026-12-10', firstDue: '2027-01-08', versioned: true }) })
  assert.equal(liveSettled(r), false)
  assert.equal(liveRecordCell(r, 20, NOW).text, '记录 7 · 到期 0/30')
  const c = liveCollectingCell(r, 20, NOW)
  assert.deepEqual([c.text, c.sub, c.tone], ['积累中', '首批约 2027-01-08 到期', 'muted'])
  assert.equal(collectingTip(r, 20, NOW),
    '上线：已记录 7 次，其中 0 次已满 20 个交易日；满 30 次后给出命中率和平均超额。\n首批约 2027-01-08 到期。\n按当前参数版本统计，自 12-10 起。')
  // 已有到期但不满 30：写还差几个
  const half = row({ live: live({ recorded: 563, matured: 12, since: '2026-11-01', firstDue: '2026-11-30' }) })
  assert.equal(liveRecordCell(half, 20, NOW).text, '记录 563 · 到期 12/30')
  assert.equal(liveCollectingCell(half, 20, NOW).sub, '还差 18 个到期样本')
  // 还没有记录
  assert.equal(liveCollectingCell(row(), 20, NOW).sub, '收盘后开始记录')
  assert.match(collectingTip(row(), 20, NOW), /还没有记录/)
  // 择时：观察事件另计
  const timing = row({ kind: 'timing', live: live({ recorded: 1, observed: 2 }) })
  assert.equal(liveRecordCell(timing, 20, NOW).sub, '另有观察事件 2 次，不计入')
  // 不出现“已累计 n 次，满 30 次……”的旧句子
  for (const text of [liveRecordCell(half, 20, NOW).text, collectingTip(half, 20, NOW)]) assert.doesNotMatch(text, /已累计/)
})

test('上线段：满 30 个到期样本后给平均超额和“跑赢 / 跑输”；未跟踪只写未跟踪', () => {
  const lose = row({ live: live({ recorded: 260, matured: 240, avgExcess: -0.004, hitRate: 0.46, maxDD: -0.03, verdict: 'lose' }) })
  assert.equal(liveSettled(lose), true)
  assert.deepEqual([liveExcessCell(lose).text, liveExcessCell(lose).tone], ['−0.4%', 'down'])
  assert.match(liveExcessCell(lose).tip, /^上线：/)
  assert.match(liveExcessCell(lose).tip, /命中率 46%/)
  assert.deepEqual([liveVerdictCell(lose).text, liveVerdictCell(lose).tone], ['跑输', 'warn'])
  const win = row({ live: live({ matured: 31, avgExcess: 0.002, verdict: 'win' }) })
  assert.equal(liveVerdictCell(win).text, '跑赢')
  const off = row({ live: live({ verdict: 'none' }) })
  assert.equal(liveRecordCell(off, 20, NOW).text, '未跟踪')
  assert.equal(liveCollectingCell(off, 20, NOW).text, '未跟踪')

  // v6 评审第 5 条：仓位、择时两行有结论时悬停也带“按当前参数版本统计”
  const versioned = row({ live: live({ matured: 40, avgExcess: 0.003, verdict: 'win', versioned: true, since: '2026-12-10' }) })
  assert.match(liveExcessCell(versioned, NOW).tip, /按当前参数版本统计，自 12-10 起/)
  assert.match(liveVerdictCell(versioned, NOW).tip, /按当前参数版本统计，自 12-10 起/)
  assert.doesNotMatch(liveVerdictCell(win, NOW).tip, /参数版本/)
})

test('上线段：择时满 30 个到期样本但随机买入基线拿不到时写“算不出”，不说跑赢 / 跑输', () => {
  const timing = row({ kind: 'timing', key: 'timing', live: live({ recorded: 32, matured: 30, verdict: 'unknown', versioned: true, since: '2026-12-10',
    excessOf: '正式底部、顶部信号之后 20 个交易日的方向化收益，减去任意一天买入的平均收益（和回测同一个随机买入基线）' }) })
  assert.equal(liveSettled(timing), false)
  const cell = liveCollectingCell(timing, 20, NOW)
  assert.deepEqual([cell.text, cell.sub, cell.tone], ['算不出', '基准暂不可用', 'muted'])
  assert.match(cell.tip, /减去任意一天买入的平均收益/)
  assert.match(cell.tip, /按当前参数版本统计/)
  assert.doesNotMatch(cell.text + cell.tip, /跑赢|跑输/)
})

test('页顶一句写记录起始日和首批到期日', () => {
  assert.equal(headlineText(overview({ liveSince: '2026-12-10', firstDue: '2027-01-08' }), NOW),
    '本机从 12-10 开始记录。20 日口径的第一批样本约 2027-01-08 到期，在那之前只有回测可看。')
  assert.match(headlineText(overview(), NOW), /还没有上线记录/)
  assert.match(headlineText(overview({ liveSince: '2026-10-09', firstDue: '2026-11-06', anyMatured: true }), NOW), /满 30 个到期样本才给结论/)
  assert.equal(shortDate('2026-12-10', NOW), '12-10')
  assert.equal(shortDate('2027-01-08', NOW), '2027-01-08')
})

test('第一屏两问：到期不满 30 次写“样本还少，先看回测”，差距标明是回测', () => {
  const at = (n, patch = {}) => liveAnswers(overview({ rows: [row({ live: live({ recorded: 40, matured: n, ...patch }) })] }), NOW)
  assert.equal(liveAnswers(overview(), NOW).hit.text, '还没有上线记录')
  const few = at(29)
  assert.deepEqual([few.hit.text, few.hit.evidence], ['样本还少，先看回测', 'live'])
  assert.match(few.hit.sub, /有 29 次，满 30 次才下结论/)
  assert.deepEqual([few.money.text, few.money.evidence], ['回测里每年多赚 1.9 个百分点', 'backtest'])
  assert.match(few.money.sub, /不是上线成绩/)
  assert.deepEqual([few.money.tip, few.hit.tip.slice(0, 3)], ['回测：年化收益差', '上线：'], '每个数字悬停能看到口径')
  assert.match(at(0, { firstDue: '2027-01-08' }).hit.sub, /首批约 2027-01-08 到期/)

  const win = at(37, { hitN: 31, hits: 19, hitRate: 19 / 31, avgExcess: 0.004, verdict: 'win' })
  assert.deepEqual([win.hit.text, win.money.text, win.money.evidence], ['对 19 次、错 12 次', '平均每次多赚 0.4 个百分点', 'live'])
  assert.match(win.hit.sub, /37 次到期.*31 次/, '中性信号不计入对错')
  assert.equal(at(30, { hitN: 30, hits: 0, hitRate: 0 }).hit.text, '对 0 次、错 30 次')
  assert.equal(at(30, { hitN: 30, hits: 30, hitRate: 1 }).hit.text, '对 30 次、错 0 次')
  for (const fields of [{}, { hits: 19 }, { hitN: 31 }]) {
    assert.equal(at(37, { hitRate: 0.6, ...fields }).hit.text, '正在重算')
  }
  const lose = at(30, { hitN: 29, hits: 17, hitRate: null, avgExcess: -0.004, verdict: 'lose' })
  assert.deepEqual([lose.hit.text, lose.money.text, lose.money.tone], ['样本还少，先看回测', '平均每次少赚 0.4 个百分点', 'warn'])
  assert.equal(at(30, { hitRate: 0.5, avgExcess: null, verdict: 'unknown' }).money.text, '算不出')
})

test('第一屏第二问：回测没有、或没和拿着沪深300 比过时写还不知道；没有仓位行时不出', () => {
  const withBt = (patch) => liveAnswers(overview({ rows: [row({ backtest: { ...row().backtest, ...patch } })] }), NOW).money
  assert.deepEqual([withBt({ avgExcess: -0.026 }).text, withBt({ avgExcess: -0.026 }).tone], ['回测里每年少赚 2.6 个百分点', 'warn'])
  assert.equal(withBt({ avgExcess: 0.0001 }).text, '回测里差不多')
  assert.match(withBt({ baseline: '只看估值' }).sub, /回测只和“只看估值”比过/)
  assert.match(withBt({ available: false, avgExcess: null, note: '历史数据补齐后计算' }).sub, /历史数据补齐后计算/)
  assert.equal(liveAnswers(overview({ rows: [] }), NOW), null)
})

test('排序：按组排列，大盘组保持后端顺序；其余组“上线跑输 → 回测跑输 → 其余”沉底；没有我的策略时不出这一组', () => {
  const pos = row()
  const tim = row({ key: 'timing', kind: 'timing', backtest: { ...row().backtest, verdict: 'lose' } })
  const a = row({ key: 'screener:a', kind: 'screener', group: 'screener', backtest: { ...row().backtest, verdict: 'lose' } })
  const b = row({ key: 'screener:b', kind: 'screener', group: 'screener', live: live({ verdict: 'lose' }) })
  const c = row({ key: 'screener:c', kind: 'screener', group: 'screener' })
  const ev = row({ key: 'news', kind: 'news', group: 'event' })
  const sorted = sortRows([pos, ev, a, b, tim, c])
  assert.deepEqual(sorted.map((r) => r.key), ['position', 'timing', 'screener:c', 'screener:a', 'screener:b', 'news'])
  assert.ok(!sorted.some((r) => r.group === 'strategy'))
  assert.equal(GROUP_LABEL.strategy, '我的策略')
})

test('推送开关的提示：总开关没开时写明，不替用户打开', () => {
  assert.equal(pushHint(row()), '')
  assert.match(pushHint(row({ push: { enabled: true, configurable: true, master: false } })), /总开关没开/)
  // v6 评审第 2 条：开关也管进入观察 / 警戒的推送，估值档切换不受影响
  const on = pushHint(row({ push: { enabled: true, configurable: true, master: true } }))
  assert.match(on, /回测与上线表现/)
  assert.match(on, /观察 \/ 警戒/)
  assert.match(on, /估值档切换不受影响/)
  const offHint = pushHint(row({ push: { enabled: false, configurable: true, master: true } }))
  assert.match(offHint, /正式底部、顶部信号和进入观察 \/ 警戒区都不推送/)
  assert.match(offHint, /估值档切换不受影响/)
})

test('全部文案不出现合成分档的词', () => {
  const rows = [
    row({ live: live({ recorded: 7, firstDue: '2027-01-08' }) }),
    row({ live: live({ matured: 40, avgExcess: -0.01, verdict: 'lose' }), backtest: { ...row().backtest, verdict: 'lose', avgExcess: -0.02 } }),
  ]
  const texts = rows.flatMap((r) => [
    backtestSamplesCell(r), backtestHitCell(r), backtestExcessCell(r), backtestVerdictCell(r), liveRecordCell(r, 20, NOW),
    liveSettled(r) ? liveExcessCell(r) : liveCollectingCell(r, 20, NOW), liveSettled(r) ? liveVerdictCell(r) : null,
  ]).filter(Boolean).flatMap((c) => [c.text, c.tip, c.sub ?? ''])
  texts.push(headlineText(overview({ liveSince: '2026-12-10', firstDue: '2027-01-08' }), NOW))
  for (const r of rows) { const a = liveAnswers(overview({ rows: [r] }), NOW); texts.push(a.hit.text, a.hit.sub, a.money.text, a.money.sub) }
  for (const text of texts) assert.doesNotMatch(text, /值得信|待观察|不建议参考|分档/, text)
})

test('正式信号为 0 时说明原因：缺数据还是冷清', () => {
  assert.match(zeroSignalReason(12), /12 个交易日缺数据/)
  assert.match(zeroSignalReason(0), /每年只有 1–3 次/)
})

// ---------- v7-W3：行可点 ----------
import { sessionWithPreset, signalRowLink } from './trackOverviewModel.ts'

test('signal rows link to where each signal comes from', () => {
  assert.deepEqual(signalRowLink({ kind: 'strategy', subject: 'custom:12', group: 'strategy' }), { href: '#/strategy/edit?key=custom%3A12' })
  assert.deepEqual(signalRowLink({ kind: 'screener', subject: 'low-pct', group: 'screener' }), { href: '#/screener', preset: 'low-pct' })
  assert.deepEqual(signalRowLink({ kind: 'position', subject: 'cn', group: 'market' }), { href: '#/research/valuation' })
  assert.deepEqual(signalRowLink({ kind: 'timing', subject: 'cn', group: 'market' }), { href: '#/research/valuation' })
  assert.equal(signalRowLink({ kind: 'alert', subject: '', group: 'event' }), null)
})

test('selecting a preset resets other filters but keeps the cross-section date and top N', () => {
  const init = { kind: 'stock', mvMin: '50', peMax: '', sort: 'mv', asOf: '' }
  const session = { filter: { ...init, peMax: '30', asOf: '2026-12-18' }, preset: 'garp', topN: 30 }
  assert.deepEqual(sessionWithPreset(session, init, { id: 'low-pct', patch: { mvMin: '100', sort: 'pePct' } }), {
    filter: { kind: 'stock', mvMin: '100', peMax: '', sort: 'pePct', asOf: '2026-12-18' }, preset: 'low-pct', topN: 30,
  })
})

test('缺少目标权重的旧战绩标明等权估算次数', () => {
  const r = row({ group: 'strategy', live: live({ recorded: 35, matured: 32, estimated: 3, verdict: 'win' }) })
  assert.equal(liveRecordCell(r, 20, NOW).sub, '其中 3 次按等权估算')
  assert.equal(liveRecordCell(row(), 20, NOW).sub, undefined)
})

test('选股持平和旧成绩失效时都不显示跑赢跑输', () => {
  const r = row({ kind: 'screener', live: live({ note: '规则更新，正在重算' }) })
  r.backtest.verdict = 'tie'
  r.backtest.baseline = '沪深300 全收益（含分红）'
  assert.equal(backtestVerdictCell(r).text, '与沪深300 全收益（含分红）持平')
  assert.equal(liveCollectingCell(r, 20).text, '规则更新，正在重算')
})

test('我的策略按可比次数显示进度，命中单独计，满额零超额显示持平', () => {
  const strategy = (patch) => row({ group: 'strategy', kind: 'strategy', live: live({
    recorded: 38, matured: 30, excessN: 15, hitN: 30, hits: 18, hitRate: .6, excessOf: '转满仓只计方向', ...patch,
  }) })
  const partial = strategy({})
  const cell = liveRecordCell(partial, 20)
  assert.match(cell.text, /到期 30 · 可比 15\/30/)
  assert.match(cell.tip, /命中 18\/30/)
  assert.match(cell.tip, /转满仓/)
  assert.match(liveCollectingCell(partial, 20).sub, /还差 15 .*可比/)
  assert.equal(liveSettled(strategy({ verdict: 'win', excessN: 29 })), false)
  assert.equal(liveCollectingCell(strategy({ note: '缺少数据', verdict: 'unknown' }), 20).text, '缺少数据')
  const tied = strategy({ verdict: 'tie', matured: 32, excessN: 30, avgExcess: 0 })
  assert.equal(liveSettled(tied), true)
  assert.equal(liveVerdictCell(tied).text, '持平')
  assert.match(liveExcessCell(tied).tip, /可比 30/)
  assert.doesNotMatch(liveRecordCell(strategy({ matured: 15 }), 20).text, /可比/)
})
