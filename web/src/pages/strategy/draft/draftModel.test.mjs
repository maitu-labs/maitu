import test from 'node:test'
import assert from 'node:assert/strict'
import {
  busyText, defaultDraftName, draftUnsupported, changeText, conclusionParts, DRAFT_CHIPS, editorCollapsed, MAX_VERSIONS, modeText, nextSeq, parseDraftQuery, pushVersion, versionFromStrategy, versionVia, baseSaveState,
  ruleShort, saveBody, saveLabel, saveRequest, specDiff, versionCells, versionFromDraft,
} from './draftModel.ts'

const rule = (patch = {}) => ({
  target: { kind: 'index', code: '000300', name: '沪深300' }, buyLogic: 'and', sellLogic: 'or',
  buyRules: [{ type: 'price_ma', op: 'gt', param1: 120 }], sellRules: [{ type: 'price_ma', op: 'lt', param1: 120 }],
  positionPct: 1, stopLossPct: 8, takeProfitPct: 0, trailingPct: 0, from: '2014-01-01', split: '2021-01-01', costBps: 5, execLag: 1, ...patch,
})
const rot = (patch = {}) => ({
  universe: ['510300', '159915'], lookback: 60, factor: 'roc', frequency: 'monthly', every: 0, top: 1, weighting: 'equal', filter: 'none', filterMA: 0,
  safeAsset: '', costBps: 5, from: '2014-01-01', to: '', split: '2021-01-01', ...patch,
})
const check = (patch = {}) => ({
  status: 'caution', headline: '成本加倍：少赚但更稳', items: [], hints: [],
  backtest: { from: '2014-01-02', to: '2026-12-18', split: '2021-01-01', cagr: 0.0471, benchCagr: 0.0424, oosCagr: -0.041, oosBenchCagr: -0.0454, maxDD: -0.359, benchMaxDD: -0.467, trades: 31, oosTrades: 16, unit: '轮', exposure: 0.5 },
  ...patch,
})

test('six chips, the last one is the rotation sentence', () => {
  assert.equal(DRAFT_CHIPS.length, 6)
  assert.match(DRAFT_CHIPS[5], /^从【/)
})

test('mode text never mixes 模型 / AI into the rules wording', () => {
  assert.equal(modeText('rules', undefined, true, 'replay'), '本地规则解析')
  assert.equal(modeText('model', 'replay', true), '模型：replay')
  assert.equal(modeText('cache', 'replay', true), '模型：replay')
  assert.equal(modeText(null, undefined, false), '本地规则解析')
  assert.equal(modeText(null, undefined, true, 'gpt-x'), '模型：gpt-x')
  assert.doesNotMatch(modeText('rules', undefined, true), /模型|AI/)
})

test('diff describes what changed between two versions', () => {
  assert.deepEqual(specDiff(rule(), rule({ stopLossPct: 10 })), ['止损 8% → 10%'])
  assert.deepEqual(specDiff(rule(), rule()), [])
  const d = specDiff(rule(), rule({ sellRules: [{ type: 'price_ma', op: 'lt', param1: 120 }, { type: 'rsi', op: 'gt', param1: 14, value: 75 }] }))
  assert.deepEqual(d, ['卖出 收盘价< 120 日线 → 收盘价< 120 日线 或 RSI14 > 75'])
  assert.deepEqual(specDiff(rot(), rot({ lookback: 20, top: 2 })), ['回看 60 日 → 20 日', '持有 1 只 → 2 只'])
  assert.deepEqual(specDiff(rule(), rot()), ['改成轮动'])
  assert.equal(changeText(['a', 'b', 'c']), 'a；b 等 3 处')
  assert.equal(changeText([]), '没有改动')
  assert.equal(ruleShort({ type: 'ma_cross', op: 'cross_up', param1: 20, param2: 60 }), '20 日线上穿 60 日线')
})

test('versions: model origin sticks through later edits; table keeps at most 8', () => {
  const resp = (patch = {}) => ({ kind: 'rule', spec: rule(), summary: 's', via: 'model', ignored: [], warnings: [], complete: true, configured: true, model: 'replay', generatedAt: '2026-12-19', dataTo: '2026-12-18', ...patch })
  const v1 = versionFromDraft(1, resp(), null)
  assert.equal(v1.seq, 1)
  assert.equal(v1.ai, true)
  assert.equal(v1.change, '生成')
  assert.equal(v1.stage, 'running')
  const v2 = versionFromDraft(2, resp({ via: 'rules', spec: rule({ stopLossPct: 12 }) }), v1, 2)
  assert.equal(v2.seq, 2)
  assert.equal(v2.ai, true, 'edited from an AI version is still AI')
  assert.equal(v2.model, 'replay')
  assert.equal(v2.change, '止损 8% → 12%')
  const v3 = versionFromDraft(3, resp({ via: 'rules', complete: false }), null)
  assert.equal(v3.ai, false)
  assert.equal(v3.stage, 'incomplete')
  let list = []
  for (let i = 1; i <= 10; i++) list = pushVersion(list, { ...v1, id: i })
  assert.equal(list.length, MAX_VERSIONS)
  assert.equal(list[0].id, 3)
})

test('numbers come from the check backtest; excess uses raw decimals', () => {
  const c = conclusionParts(check({ backtest: { ...check().backtest, cagr: 0.04249, benchCagr: 0.04244 } }))
  assert.equal(c.cagr, '4.2%')
  assert.equal(c.bench, '4.2%')
  assert.equal(c.excess, '0.0pp')
  assert.equal(c.beat, true)
  assert.equal(c.excessPP, '0.0')
  assert.equal(conclusionParts(check()).excessPP, '0.5')
  assert.equal(conclusionParts(undefined), null)
  const cells = versionCells({ id: 1, check: check(), stage: 'done' })
  assert.deepEqual(cells, { cagr: '4.7%', oos: '-4.1%', maxDD: '-35.9%', trades: '31 轮', check: '谨慎' })
  assert.equal(versionCells({ id: 1, stage: 'running' }), null)
})

test('excess is the difference of the two numbers shown (5.7% vs 4.2% → 1.5)', () => {
  const c = conclusionParts(check({ backtest: { ...check().backtest, cagr: 0.0566, benchCagr: 0.0424 } }))
  assert.equal(c.cagr, '5.7%')
  assert.equal(c.bench, '4.2%')
  assert.equal(c.excessPP, '1.5')
  assert.equal(c.beat, true)
})

test('version numbers stay stable after the oldest is dropped', () => {
  let list = []
  for (let i = 1; i <= 10; i++) list = pushVersion(list, { id: i, seq: nextSeq(list), stage: 'done' })
  assert.equal(list.length, MAX_VERSIONS)
  assert.deepEqual(list.map((v) => v.seq), [3, 4, 5, 6, 7, 8, 9, 10])
  assert.equal(nextSeq(list), 11)
  assert.equal(nextSeq([]), 1)
})

test('first save POSTs; later saves of the same draft PUT to the same key with the change as note', () => {
  const v1 = { id: 1, seq: 1, kind: 'rule', spec: rule(), summary: 's', via: 'rules', ai: false, change: '生成', stage: 'done' }
  const first = saveRequest(v1, '均线', '原话', { generatedAt: '2026-12-19', dataTo: '2026-12-18' }, null)
  assert.equal(first.method, 'POST')
  assert.equal(first.body.name, '均线')
  const v2 = { ...v1, id: 2, seq: 2, spec: rule({ stopLossPct: 10 }), change: '止损 8% → 10%' }
  const again = saveRequest(v2, '均线', '原话', {}, 'cs:7')
  assert.equal(again.method, 'PUT')
  assert.equal(again.key, 'cs:7')
  assert.equal(again.body.note, 'v2：止损 8% → 10%')
  assert.equal(again.body.spec.stopLossPct, 10)
  assert.equal(again.body.name, '均线')
  assert.equal(saveLabel(null, null, v1), '保存到策略库')
  assert.equal(saveLabel('cs:7', 1, v1), '已保存到策略库')
  assert.equal(saveLabel('cs:7', 1, v2), '保存为新一版')
})

test('an empty unparseable draft starts with the editor folded', () => {
  const empty = { id: 1, seq: 1, kind: 'rule', spec: rule({ buyRules: [], sellRules: [] }), stage: 'incomplete' }
  assert.equal(editorCollapsed(empty), true)
  assert.equal(editorCollapsed({ ...empty, spec: rule({ sellRules: [] }) }), false, 'partly parsed: keep it open')
  assert.equal(editorCollapsed({ ...empty, stage: 'done' }), false)
  assert.equal(editorCollapsed(undefined), false)
})

test('save body: AI chain carries model and type, rules-only does not', () => {
  const base = { id: 1, kind: 'rule', spec: rule(), summary: 's', via: 'rules', ai: false, change: '生成', stage: 'done' }
  const plain = saveBody(base, '  我的均线  ', '沪深300 站上 120 日均线买入', { generatedAt: '2026-12-19', dataTo: '2026-12-18' })
  assert.equal(plain.name, '我的均线')
  assert.equal(plain.origin.type, undefined)
  assert.equal(plain.origin.model, undefined)
  assert.equal(plain.origin.text, '沪深300 站上 120 日均线买入')
  const ai = saveBody({ ...base, ai: true, model: 'replay' }, 'x', 't', { generatedAt: '2026-12-19', dataTo: '2026-12-18' })
  assert.equal(ai.origin.type, 'ai')
  assert.equal(ai.origin.model, 'replay')
  assert.equal(ai.origin.dataTo, '2026-12-18')
})

const draftResp = (patch = {}) => ({ kind: 'rule', spec: rule(), summary: 's', via: 'model', ignored: [], warnings: [], complete: true, configured: true, model: 'replay', generatedAt: '2026-12-19', dataTo: '2026-12-18', ...patch })

test('v6.1 P2-2 default name comes from the server: check name first, then the draft name, never a cut summary', () => {
  const v1 = versionFromDraft(1, draftResp({ name: '沪深300 站上120日线' }), null)
  assert.equal(v1.name, '沪深300 站上120日线')
  assert.equal(defaultDraftName(v1), '沪深300 站上120日线')
  // 手改规则片的版本：体检回来前沿用上一版的名称，回来后用体检给的。
  const edited = { ...v1, id: 2, via: 'edit', resp: undefined }
  assert.equal(defaultDraftName(edited), '沪深300 站上120日线')
  assert.equal(defaultDraftName({ ...edited, check: { name: '沪深300 站上60日线' } }), '沪深300 站上60日线')
  assert.equal(defaultDraftName({ ...v1, name: undefined }), '我的策略')
  assert.equal(defaultDraftName(undefined), '')
})

test('v6.1 P2-1 unsupported draft: server wording plus AI note, null for a normal draft', () => {
  assert.equal(draftUnsupported(draftResp()), null)
  assert.equal(draftUnsupported(null), null)
  const none = draftUnsupported(draftResp({ unsupported: 'no_strategy', unsupportedText: '这句话里没有可以回测的买卖规则。', note: '不存在稳赚不赔的策略', complete: false }))
  assert.deepEqual(none, { text: '这句话里没有可以回测的买卖规则。', note: '不存在稳赚不赔的策略', recognized: '', ignored: [] })
  // v6.1 P2b：服务端没给白话时按原因兜底，multi_target 不再写成“没有买卖规则”
  assert.match(draftUnsupported(draftResp({ unsupported: 'multi_target', note: undefined })).text, /暂不支持在多个标的之间切换/)
  assert.match(draftUnsupported(draftResp({ unsupported: 'no_strategy', note: undefined })).text, /没有可以回测的买卖规则/)
  assert.equal(draftUnsupported(draftResp({ unsupported: 'multi_target', note: undefined })).note, '')
  // 本地认出了一部分：给“已识别 / 没识别”两行；没认出时不给没识别（免得把整句原话再列一遍）
  const part = draftUnsupported(draftResp({ unsupported: 'no_strategy', recognized: '沪深300 000300：收盘价站上 120 日均线时买入。', ignored: [{ text: '顺便讲个笑话', reason: '没识别' }] }))
  assert.equal(part.recognized, '沪深300 000300：收盘价站上 120 日均线时买入。')
  assert.deepEqual(part.ignored, ['顺便讲个笑话'])
  assert.deepEqual(draftUnsupported(draftResp({ unsupported: 'no_strategy', ignored: [{ text: '整句', reason: '没识别' }] })).ignored, [])
})

test('busy text uses the words the review script waits on, and is empty when idle', () => {
  assert.equal(busyText('generating', undefined, false), '生成中…')
  assert.equal(busyText(null, { stage: 'running' }, false), '计算中…')
  assert.equal(busyText(null, { stage: 'checking' }, false), '体检中…')
  assert.equal(busyText(null, { stage: 'done' }, true), '计算中…')
  assert.equal(busyText(null, { stage: 'done' }, false), '')
})

test('route query: text and kind', () => {
  assert.deepEqual(parseDraftQuery('text=%E6%B8%A9%E5%BA%A6&kind=rotation'), { text: '温度', kind: 'rotation', base: '' })
  assert.deepEqual(parseDraftQuery('kind=thermo'), { text: '', kind: null, base: '' })
  assert.deepEqual(parseDraftQuery('base=cs%3A7'), { text: '', kind: null, base: 'cs:7' })
})

test('v6-W7：“用一句话修改”以库里这条策略为 v1，来历链沿用（AI 来源仍算 AI）；温度计、多因子、插件不能这样改', () => {
  const spec = { target: { kind: 'index', code: '000300', name: '沪深300' }, buyRules: [], sellRules: [], buyLogic: 'and', sellLogic: 'or' }
  const v = versionFromStrategy(1, { kind: 'rule', spec, summary: '沪深300 000300：…', source: 'user', origin: null })
  assert.equal(v.seq, 1)
  assert.equal(v.change, '已保存的版本')
  assert.equal(v.ai, false)
  assert.equal(versionVia(v), 'rules')
  const ai = versionFromStrategy(2, { kind: 'rule', spec, summary: 's', source: 'ai', origin: { model: 'stub' } })
  assert.equal(ai.ai, true)
  assert.equal(ai.model, 'stub')
  assert.equal(versionVia(ai), 'model')
  assert.equal(versionFromStrategy(3, { kind: 'thermo', spec: {}, summary: '', source: 'builtin' }), null)
  assert.equal(versionFromStrategy(3, { kind: 'multifactor', spec: {}, summary: '', source: 'user' }), null)
  assert.equal(versionFromStrategy(3, { kind: 'rule', spec: { ...spec, plugin: 'x' }, summary: '', source: 'user' }), null)
  assert.equal(versionFromStrategy(3, { kind: 'rule', summary: '', source: 'user' }), null, '没有 spec（列表接口）不能当起点')
})

test('v6-W7：走过模型的一版不能 PUT 进一条非 AI 来源的策略（不绕过“AI 来源不能自动模拟”），改为新建 AI 来源的策略', () => {
  const base = { id: 1, seq: 1, kind: 'rule', spec: rule(), summary: 's', via: 'edit', ai: false, change: '已保存的版本', stage: 'done' }
  const viaModel = { ...base, id: 2, seq: 2, via: 'model', ai: true, model: 'replay', spec: rule({ stopLossPct: 10 }), change: '止损 8% → 10%' }
  const toUser = saveRequest(viaModel, '我的均线', '原话', { dataTo: '2026-12-18' }, 'cs:7', false)
  assert.equal(toUser.method, 'POST', '库里那条是“我的”：新建')
  assert.equal(toUser.body.origin.type, 'ai')
  assert.equal(toUser.body.origin.model, 'replay')
  assert.equal(saveRequest(viaModel, '我的均线', '原话', {}, 'cs:8', true).method, 'PUT', '库里那条本来就是 AI 来源：加一版')
  assert.equal(saveRequest({ ...base, seq: 2, spec: rule({ stopLossPct: 9 }) }, '我的均线', '原话', {}, 'cs:7', false).method, 'PUT', '手改、没走模型：照常加一版')
  assert.equal(saveLabel('cs:7', 1, viaModel, false), '另存为一条 AI 策略')
  assert.equal(saveLabel('cs:8', 1, viaModel, true), '保存为新一版')
})

test('v6-W7：?base=<AI 策略> 进来时 savedAI 为真，第一次保存写回原来那条，不多出副本', () => {
  const spec = { target: { kind: 'index', code: '000300', name: '沪深300' }, buyRules: [], sellRules: [], buyLogic: 'and', sellLogic: 'or' }
  const v1 = versionFromStrategy(1, { kind: 'rule', spec, summary: 's', source: 'ai', origin: { model: 'replay' } })
  const st = baseSaveState('cs:9', { editable: true, source: 'ai' }, v1)
  assert.deepEqual(st, { savedKey: 'cs:9', savedSeq: 1, savedAI: true })
  const v2 = { ...v1, id: 2, seq: 2, via: 'model', spec: { ...spec, stopLossPct: 10 }, change: '止损 0% → 10%' }
  const req = saveRequest(v2, '我的 AI 策略', '原话', {}, st.savedKey, st.savedAI)
  assert.equal(req.method, 'PUT')
  assert.equal(req.key, 'cs:9')
  assert.equal(saveLabel(st.savedKey, st.savedSeq, v2, st.savedAI), '保存为新一版')
  // 我的策略：savedAI 为假，走了模型的一版另存为 AI 策略
  assert.equal(baseSaveState('cs:7', { editable: true, source: 'user' }, v1).savedAI, false)
  // 内置策略：不记 key，保存成新策略
  assert.deepEqual(baseSaveState('builtin:ma200', { editable: false, source: 'builtin' }, v1), { savedKey: null, savedSeq: null, savedAI: false })
})

test('v7-W5：挑刺回复里“修改建议”一节的条目做成“按这条改”，最多 3 条，暂无和过长的丢掉', async () => {
  const { reviewSuggestions } = await import('./draftModel.ts')
  const reply = [
    '## 总体可信度', '中。', '- 这一行不在修改建议里',
    '## 修改建议',
    '- 把止损从 8% 放宽到 **12%**。',
    '* 均线周期从 120 改成 `100`',
    '1. 加一条 RSI14 低于 30 才买入',
    '- 第四条超过上限不要',
    '## 其他', '- 也不要',
  ].join('\n')
  assert.deepEqual(reviewSuggestions(reply), ['把止损从 8% 放宽到 12%', '均线周期从 120 改成 100', '加一条 RSI14 低于 30 才买入'])
  assert.deepEqual(reviewSuggestions('## 修改建议\n- 暂无'), [])
  assert.deepEqual(reviewSuggestions('没有这一节\n- 把止损放宽'), [])
  assert.deepEqual(reviewSuggestions(`## 修改建议\n- ${'很长'.repeat(50)}\n- [止损](https://x.example) 放宽到 10%`), ['止损 放宽到 10%'])
  assert.deepEqual(reviewSuggestions('### 修改建议\n- 同一条\n- 同一条'), ['同一条'])
})

test('回撤在改动说明、保存备注和编辑器中统一显示正数幅度和反向比较', async () => {
  await import('../../../test/registerTsx.mjs')
  const { RULE_DEFS, describeRules, RuleRow } = await import('../backtest/CustomStrategyRules.tsx')
  const { createElement } = await import('react')
  const { renderToStaticMarkup } = await import('react-dom/server')
  const dip = (op, value) => ({ type: 'drawdown', param1: 60, op, value })
  for (const [op, direction] of Object.entries({ lte: '≥', gte: '≤', lt: '>', gt: '<', cross_up: '下穿', cross_down: '上穿' })) {
    const expected = '距60日高点回撤 ' + direction + ' 12.25%'
    for (const value of [12.25, -12.25]) {
      const r = dip(op, value)
      assert.equal(ruleShort(r), expected)
      assert.equal(describeRules([r], 'or', 'buy'), expected)
      assert.equal(RULE_DEFS.drawdown.ops.find(o => o.id === op)?.label, '回撤 ' + direction)
      const html = renderToStaticMarkup(createElement(RuleRow, { rule: r, side: 'buy' }))
      assert.match(html, /value="12\.25"/)
      assert.equal(r.value, value)
    }
  }
  const resp = (op, v) => ({ kind: 'rule', spec: rule({ buyRules: [dip(op, v)] }), via: 'rules', complete: true })
  const base = versionFromDraft(1, resp('lte', -12.25), null)
  assert.deepEqual(specDiff(base.spec, resp('lte', 12.25).spec), [])
  const next = versionFromDraft(2, resp('cross_down', -13.75), base, 2)
  assert.equal(saveRequest(next, '回撤', '', {}, 'cs:1').body.note, 'v2：买入 距60日高点回撤 ≥ 12.25% → 距60日高点回撤 上穿 13.75%')
})

test('年化样本不足时不显示零收益或虚构的超额', () => {
  const c = conclusionParts(check({ backtest: { ...check().backtest, cagr: null, benchCagr: null, oosCagr: null, oosBenchCagr: null } }))
  assert.equal(c.cagr, '—')
  assert.equal(c.bench, '—')
  assert.equal(c.excessPP, null)
  assert.equal(c.oos, null)
})
