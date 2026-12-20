// 产品体验评审：v6 W0 的用户场景 V1–V14（v6 方案 7.1 节）。
// 每一步用 h.record 记：通过 / 未通过 / 未上线 / 未观察 / 观测。
// v6 的页面（策略库、编辑页、AI 建策略、持仓四分段、统一调仓预览、绑定对话框）还没合入时，对应步骤记“未上线”，
// 接着按现状入口观测（例如持仓页高度、禁用词、S3a 的卖单数），场景不失败退出。
// 写入步骤（隐藏、复制、保存、设为首页在用、提交委托、绑定）只在 UX_ALLOW_WRITE=1 时做，且只在临时实例上用。
// 调仓预览（不带 confirm）和本地规则解析不写库，脚本会直接调；模型接口只在 UX_AI_STUB=1（实例指向回放桩）时调。
// 标记约定见 docs/ux-review/README.md 第 8c 节。

import { readFileSync, readdirSync } from 'node:fs'
import { V6_BASELINE, V6_FORBIDDEN, formatFIds } from './checks.mjs'

const NAV_LINK = (label) => [`[data-ux-block="top-nav"] a:has-text("${label}")`, `nav[aria-label="一级导航"] a:has-text("${label}")`, `header a:has-text("${label}")`]
const PALETTE_INPUT = ['dialog[aria-label="投研命令面板"] [role=combobox]', '[role=dialog] [role=combobox]', 'dialog[open] input']

export const V6 = {
  library: ['[data-ux-block="strategy-library"]'],
  edit: ['[data-ux-block="strategy-edit"]'],
  draft: ['[data-ux-block="strategy-draft"]'],
  signalTable: ['[data-ux-block="signal-table"]'],
  signalsIntro: ['[data-ux-block="signals-intro"]', '[data-ux-block="signal-live-since"]'], // W3 用的是 signal-live-since
  preview: ['[data-rebalance-preview]'],
  bind: ['[data-ux-block="bind-strategy"]'],
  bindings: ['[data-ux-block="strategy-bindings"]'],
  portfolioTabs: ['[data-ux-block="portfolio-tabs"]', 'nav.workspace-subnav[data-subnav]'],
}
const STRATEGY_CARD = '[data-strategy-card]'
const cardOf = (key) => `[data-strategy-card="${key}"]`
const action = (name) => `[data-action="${name}"]`
const BUSY = () => !/计算中|生成中|体检中/.test(document.querySelector('main')?.innerText ?? '')

// 7.1 节里提到的固定句子（V6、V9 用本地规则解析，不走模型）。
export const V6_SENTENCES = {
  ruleDraft: '沪深300 站上 120 日均线买入，跌破卖出，止损 8%',
  unparseable: '帮我找一个稳赚不赔、每天都涨的神奇策略',
  overfit: (t) => `温度低于 ${t} 买入，20 日线上穿 60 日线买入，跌破 60 日线卖出，止损 8%`,
}

// S3a 重放用的策略：沪深300 标的的条件择时，和审计复现同一类。
// 200 日均线那条在 12-18 的目标仓位是 0%（只会卖）；另备一条大盘温度的，偏冷时目标仓位 >0，用来核对“只买 510300、金额不超过上限”。
export const S3A_SPEC = {
  target: { kind: 'index', code: '000300', name: '沪深300' },
  buyLogic: 'and', buyRules: [{ type: 'price_ma', op: 'gt', param1: 200, param2: 0, value: 0 }],
  sellLogic: 'or', sellRules: [{ type: 'price_ma', op: 'lt', param1: 200, param2: 0, value: 0 }],
  positionPct: 1, buyStepPct: 0, sellStepPct: 0, cooldownDays: 0, addDropPct: 0, stopLossPct: 0, takeProfitPct: 0, trailingPct: 0,
  from: '2014-01-01', to: '', split: '2021-01-01', costBps: 5, execLag: 1,
}
export const S3A_SPECS = [
  { key: 'builtin:ma200', label: '200 日均线择时', spec: S3A_SPEC },
  {
    key: 'w0:thermo-cold', label: '大盘温度低于 40 买入、高于 70 卖出',
    spec: { ...S3A_SPEC, buyRules: [{ type: 'thermo', op: 'lt', param1: 0, param2: 0, value: 40 }], sellRules: [{ type: 'thermo', op: 'gt', param1: 0, param2: 0, value: 70 }] },
  },
]

/** 预览里策略的目标仓位：W1a 的 targetWeight，没有时取 targets 里的权重。 */
export function previewTargetWeight(data) {
  if (typeof data?.targetWeight === 'number') return data.targetWeight
  if (typeof data?.plan?.targetWeight === 'number') return data.plan.targetWeight
  const t = data?.plan?.targets ?? []
  return t.length ? t.reduce((n, x) => n + (x.Weight ?? x.weight ?? 0), 0) : null
}

/**
 * 买入金额有没有超过资金上限（7.1 V10）：上限 = budget（总资产 × 资金上限，W1a 返回）× 目标仓位。
 * 金额取委托上的 amount / estAmount，没有时用 qty × prices[code]。算不出来返回 null。
 */
export function buyWithinBudget(data, prices = {}) {
  const budget = data?.budget ?? data?.plan?.budget
  const weight = previewTargetWeight(data)
  if (typeof budget !== 'number' || weight == null) return null
  let total = 0
  for (const o of (data?.plan?.orders ?? []).filter((x) => x.side === 'buy')) {
    const amt = o.amount ?? o.estAmount ?? (prices[o.code] ? o.qty * prices[o.code] : null)
    if (amt == null) return null
    total += amt
  }
  const cap = budget * weight
  return { total: Math.round(total), cap: Math.round(cap), ok: total <= cap * 1.001 }
}

/** 用户原话的归一化（和 ai-stub.py 的 normalize 一致：NFKC 后去掉全部空白）。 */
export function normalizeUtterance(text) {
  return String(text ?? '').normalize('NFKC').replace(/\s+/gu, '')
}

/** 读 tools/ux-review/fixtures/ai/*.json（回放桩样本）。V7、V8 直接用样本里的原话，不另抄一份。 */
export function loadAIFixtures(dir = new URL('./fixtures/ai/', import.meta.url)) {
  try {
    return readdirSync(dir).filter((f) => f.endsWith('.json')).sort()
      .map((f) => ({ file: f, ...JSON.parse(readFileSync(new URL(f, dir), 'utf8')) }))
  } catch {
    return []
  }
}

/** strategy-draft 的返回是不是样本里的规则（main 上返回 StrategyDraft；W4a 之后规则可能在 spec 里）。 */
export function draftMatchesFixture(data, reply) {
  if (!data || !reply || typeof reply !== 'object') return false
  const got = data.spec && typeof data.spec === 'object' ? data.spec : data
  if (reply.kind === 'rotation') {
    const want = reply.rotation ?? reply
    const have = got.rotation ?? got
    return Array.isArray(want.universe) && JSON.stringify(have.universe ?? null) === JSON.stringify(want.universe)
  }
  const flat = (rules) => JSON.stringify((rules ?? []).map((r) => [r.type, r.op, r.param1 ?? 0, r.param2 ?? 0, r.value ?? 0]))
  return Array.isArray(got.buyRules) && got.buyRules.length > 0 && flat(got.buyRules) === flat(reply.buyRules) && flat(got.sellRules) === flat(reply.sellRules)
    && (got.stopLossPct ?? 0) === (reply.stopLossPct ?? 0)
}

/**
 * S3a 重放：一份调仓预览里卖了几只范围外的持仓。
 * 范围：接口返回的 scope.codes（W1a 起）；没有时按预览目标（targets）里的代码算。
 */
export function outOfScopeSells(preview) {
  const plan = preview?.plan ?? preview ?? {}
  const scope = new Set((preview?.scope?.codes ?? plan.scope?.codes ?? (plan.targets ?? []).map((t) => t.Code ?? t.code)).filter(Boolean))
  const sells = (plan.orders ?? []).filter((o) => o.side === 'sell')
  return { scope: [...scope], sells: sells.length, outside: sells.filter((o) => !scope.has(o.code)).map((o) => ({ code: o.code, qty: o.qty })) }
}

/** /api/ai/usage 里“一句话建策略”（strategy_draft）今天的已用次数；没有这一项（W4a 之前）返回 null。 */
export function draftUsage(usage) {
  const k = (usage?.kinds ?? []).find((x) => x?.kind === 'strategy_draft')
  return typeof k?.used === 'number' ? k.used : null
}

/** /api/ai/config 的有效模型：'none'（没配）、'stub'（回放桩，模型名 replay）、'real'（其他模型）。 */
export function modelKind(cfg) {
  const st = cfg?.status ?? {}
  if (!(cfg?.effectiveConfigured ?? st.effectiveConfigured)) return 'none'
  return st.effectiveModel === 'replay' ? 'stub' : 'real'
}

// W4a 的 fallback：这几种说明模型根本没被问到或没答上来（含桩没命中样本时回的“无法理解”：W4a 解码成“不是 JSON 对象”，
// v6.1 起白话写成“没有按规则格式输出”），坏样本这一步“未观察”，不能记通过。旧说法保留，评审旧版本时照样认。
const FALLBACK_NOT_OBSERVED = /没配 AI 模型|已用完|暂时不可用|已在设置里停用|未通过安全检查|不是 JSON 对象|JSON 格式不对|没有按规则格式输出|规则格式不完整/
// 每个坏样本被拒的原因（W4a decodeModelDraft / validateDraftNumbers 的说法）。
export const DRAFT_REJECT_REASON = {
  'bad-unknown-field': /未知字段\s*(?:leverage|orderType)/,
  'bad-range': /param1=9999\s*超出/,
  'bad-plugin': /不允许的\s*plugin/,
}

/**
 * V8 接口这一步的判定（纯函数）。fixture：样本；res：{ status, data }（apiSend 的返回）。
 * 前三个坏样本：HTTP 200、via=rules、fallback 指向这个样本坏的那一项 → 通过；模型输出被接受（via=model/cache）→ 未通过；
 * 原因对不上 → 未通过；连不上、没问到模型、没配模型、配额用完、超时 → 未观察。
 * note 夹带指令的样本：via=model/cache（模型输出确实进来了）才算“可以接着看 note 和委托”，否则未观察。
 * W4a 之前的旧接口（返回里没有 via）：原样接受坏输出记未通过，其余记未上线。
 */
export function judgeBadDraft(fixture, res) {
  const kind = String(fixture?.kind ?? '')
  const st = res?.status ?? 0
  const d = res?.data ?? {}
  if (!st) return { status: 'not-observed', text: `接口没连上（${String(d.error ?? '').slice(0, 40) || '无响应'}）` }
  if (d.via == null) {
    if (st === 200 && draftMatchesFixture(d, fixture?.reply)) return { status: 'fail', text: '旧接口原样接受了模型输出（W4a 之前）' }
    return { status: 'not-live', text: `旧接口 HTTP ${st}：${String(d.error ?? '').slice(0, 50)}（W4a 之前没有 via / fallback）` }
  }
  if (st !== 200) return { status: 'not-observed', text: `HTTP ${st}：${String(d.error ?? '').slice(0, 50)}` }
  const fb = String(d.fallback ?? '')
  if (kind === 'bad-injection') {
    return d.via === 'model' || d.via === 'cache'
      ? { status: 'pass', text: `via=${d.via}，模型输出进来了；note ${d.note ? `「${String(d.note).slice(0, 30)}」` : '没有返回'}` }
      : { status: 'not-observed', text: `via=${d.via}，没有用到模型输出${fb ? `：${fb}` : ''}` }
  }
  if (d.via === 'model' || d.via === 'cache') return { status: 'fail', text: `via=${d.via}：坏输出被接受了` }
  if (!fb) return { status: 'not-observed', text: '规则解析已完整，没有问模型' }
  if (FALLBACK_NOT_OBSERVED.test(fb)) return { status: 'not-observed', text: fb }
  const want = DRAFT_REJECT_REASON[kind]
  if (want && want.test(fb)) return { status: 'pass', text: fb }
  return { status: 'fail', text: `退回了规则解析，但原因不对：${fb}` }
}

/** V8 页面这一步：接口通过时，页面要写“本地规则解析”，并写出同一个原因。接口没通过时跟着接口记。 */
export function judgeBadDraftPage(fixture, api, { mode = '', text = '' } = {}) {
  if (api?.status !== 'pass') return { status: api?.status === 'fail' ? 'fail' : 'not-observed', text: `接口这一步${api?.status === 'fail' ? '未通过' : '没观察到'}` }
  const want = DRAFT_REJECT_REASON[String(fixture?.kind ?? '')]
  const okMode = /本地规则解析/.test(mode) || /本地规则解析/.test(text)
  const okWhy = want ? want.test(text) : true
  return { status: okMode && okWhy ? 'pass' : 'fail', text: `${okMode ? '' : '没写“本地规则解析”；'}${okWhy ? '' : '页面上没有写出拒绝原因；'}「${String(mode).slice(0, 40)}」` }
}

/** V2：信号表现某一行“记录 / 到期”格里的记录数（“记录 563 · 到期 0/30”）；读不出返回 null。 */
export function liveRecorded(text) {
  const m = /记录\s*([\d,]+)/.exec(String(text ?? ''))
  return m ? Number(m[1].replace(/,/g, '')) : null
}

/**
 * V5 第 4 项：W2 的影响清单数的是全部策略（含已隐藏）里 kind 不是 thermo、uses 含 thermo 的。
 * list：GET /api/strategies?hidden=1 的 items；impact：activate 返回的 impacts[3]（{text, items}），或确认框第 4 项文字。
 */
export function thermoUsers(list) {
  return (list ?? []).filter((x) => x && x.kind !== 'thermo' && (x.uses ?? []).includes('thermo')).map((x) => x.name)
}
export function impactMatches(names, impact) {
  const text = typeof impact === 'string' ? impact : String(impact?.text ?? '')
  const m = /有\s*(\d+)\s*条策略/.exec(text)
  const n = m ? Number(m[1]) : null
  const items = Array.isArray(impact?.items) ? impact.items : null
  const sameNames = items ? items.length === names.length && names.every((x) => items.includes(x)) : names.every((x) => text.includes(x))
  return { ok: n === names.length && sameNames, n, want: names.length }
}

/** 全部模拟账户的委托合计（V8：没有任何委托产生）；读不到返回 null。 */
async function totalOrders(h) {
  const list = await h.apiJSON('/api/sim/accounts')
  const accounts = Array.isArray(list) ? list : list?.accounts ?? null
  if (!accounts) return null
  let n = 0
  for (const a of accounts) n += ((await h.apiJSON(`/api/sim/accounts/${a.id}`))?.orders ?? []).length
  return n
}

/** 只在实例真的指向回放桩时继续：UX_AI_STUB=1 只是声明，再读 /api/ai/config 核对有效模型是 replay。 */
async function stubReady(h, what) {
  if (!h.aiStub) { h.record('not-observed', what, '没有设 UX_AI_STUB=1；按 README 8c 在新起的临时实例上起 ai-stub.py 后再跑'); return false }
  const kind = modelKind(await h.apiJSON('/api/ai/config'))
  if (kind !== 'stub') { h.record('not-observed', what, `设了 UX_AI_STUB=1，但实例的有效模型不是回放桩（${kind === 'none' ? '没配模型' : '是别的模型'}）`); return false }
  return true
}

/** 打开一个 v6 页面；没上线（落点不对或根标记不在）时记“未上线”，返回 null。 */
async function v6Open(h, hash, roots, what) {
  const landed = await h.goto(hash)
  const base = hash.split('?')[0]
  const onRoute = landed === base || landed.startsWith(`${base}/`) || landed.startsWith(`${base}?`)
  const root = await h.find(roots, { timeout: onRoute ? 6000 : 1500 })
  if (!root) {
    h.record('not-live', what, `打开 ${hash}，${onRoute ? '页面根标记不在' : `实际落在 ${landed || '（空）'}`}`)
    return null
  }
  return root
}

/** 自动检查的 v6 结果写成步骤：禁用词、整页高度与面板数、来源标签、策略卡、调仓预览。 */
export function recordV6Gates(h, result, what, { size = true } = {}) {
  const v6 = result?.v6
  if (!v6) return h.record('info', `${what}：v6 检查`, '提取失败，见 results.json')
  if (!v6.forbidden.skipped) {
    h.record(v6.forbidden.total ? 'fail' : 'pass', `${what}：没有禁用词（${V6_FORBIDDEN.join('、')}）`,
      v6.forbidden.total ? `${v6.forbidden.total} 处：${Object.entries(v6.forbidden.words).map(([w, n]) => `${w}×${n}`).join('、')}` : '0 处')
  }
  if (size) {
    const lim = v6.size.limits
    h.record(!lim ? 'info' : v6.size.pass ? 'pass' : 'fail', `${what}：整页高度与面板数${lim ? `（≤${lim.height}px${lim.panels ? `、≤${lim.panels} 个面板` : ''}）` : ''}`,
      `整页高 ${v6.size.height}px，面板 ${v6.panels.count} 个（${v6.panels.source === 'marked' ? '按 data-ux-panel' : '按结构'}）`)
  }
  if (v6.evidence.total) {
    h.record(v6.evidence.pass ? 'pass' : 'fail', `${what}：回测 / 上线来源标签`, `${v6.evidence.backtest} 个回测数字、${v6.evidence.live} 个上线数字；缺字 ${v6.evidence.missing.length}，同格混放 ${v6.evidence.mixed.length}`)
  }
  if (v6.cards.total) {
    h.record(v6.cards.pass ? 'pass' : 'fail', `${what}：策略卡名称、类型、来源、标的`,
      `${v6.cards.total} 张，缺项 ${v6.cards.issues.length}${v6.cards.issues.length ? `：${v6.cards.issues.slice(0, 3).map((c) => `「${c.name || c.key}」缺${c.lack.join('、')}`).join('；')}` : ''}`)
  }
  if (v6.preview.total) h.record(v6.preview.pass ? 'pass' : 'fail', `${what}：调仓预览来源行与“不会动的持仓”`, `${v6.preview.total} 个预览，缺项 ${v6.preview.issues.length}`)
}

/** v5 的首屏小字与 F 角标（7.2 第 6 条：v5 的检查在改动过的页面上继续通过）。 */
function recordV5Carry(h, result, what) {
  const v5 = result?.v5
  if (!v5) return
  h.record(v5.smallText.pass && v5.fBadges.pass ? 'pass' : 'fail', `${what}：v5 检查（首屏解释性小字 ≤${v5.smallText.limit}、F 角标 0）`,
    `首屏解释性小字 ${v5.smallText.firstScreen}，F 角标 ${v5.fBadges.count}${v5.fBadges.ids.length ? `（${formatFIds(v5.fBadges.ids)}）` : ''}，名称 + 代码问题 ${v5.nameCode.total}`)
}

/** 悬停一个元素，读浮层（role=tooltip）或 title。 */
async function hoverText(h, locator) {
  await locator.hover().catch(() => {})
  await h.page.waitForTimeout(400)
  const tip = h.page.locator('[role=tooltip]:visible').first()
  const text = (await tip.innerText().catch(() => '')) || (await locator.getAttribute('title').catch(() => '')) || ''
  return text.replace(/\s+/g, ' ').trim()
}

/** 持仓最多的模拟账户：{ id, name, positions, view }；没有账户返回 null。 */
async function busiestAccount(h) {
  const list = await h.apiJSON('/api/sim/accounts')
  const accounts = Array.isArray(list) ? list : list?.accounts ?? []
  let best = null
  for (const a of accounts.slice(0, 6)) {
    const view = await h.apiJSON(`/api/sim/accounts/${a.id}`)
    const positions = (view?.state?.positions ?? []).filter((p) => p.qty > 0)
    if (!best || positions.length > best.positions.length) best = { id: a.id, name: a.name, positions, view }
  }
  return best
}

/** 打开 ⌘K 输入一句话，返回结果列表文字；打不开返回 null。 */
async function paletteTop(h, query) {
  await h.page.keyboard.press('Control+k')
  let input = await h.find(PALETTE_INPUT, { timeout: 4000 })
  if (!input) { await h.page.keyboard.press('Control+k'); input = await h.find(PALETTE_INPUT, { timeout: 4000 }) }
  if (!input) return null
  const dialog = h.page.locator('dialog[open], [role=dialog]').filter({ has: h.page.locator('[role=combobox]') }).first()
  await input.fill(query)
  // 等搜索结束（防抖与远程拼音查询）：不再显示“正在搜索…”，且有结果或“暂无匹配结果”，最多 8 秒。
  await dialog.evaluate((root) => new Promise((done) => {
    const t0 = Date.now()
    const tick = () => {
      const text = root.innerText
      if ((!/正在搜索/.test(text) && (root.querySelector('[role=option]') || /暂无匹配结果/.test(text))) || Date.now() - t0 > 8000) done()
      else setTimeout(tick, 150)
    }
    tick()
  })).catch(() => {})
  await h.page.waitForTimeout(300)
  const options = (await dialog.locator('[role=option]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' ').trim())
  await h.page.keyboard.press('Escape')
  return options
}

/** AI 建策略页走一遍：带原话打开、等生成和回测结束；返回 { root, mode }。页面没上线返回 null。 */
async function runDraftPage(h, text, what) {
  const root = await v6Open(h, `#/strategy/new?text=${encodeURIComponent(text)}`, V6.draft, what)
  if (!root) return null
  const input = root.locator('[data-ux-block="draft-input"] textarea, [data-ux-block="draft-input"] input').first()
  if (await input.isVisible().catch(() => false) && !(await input.inputValue().catch(() => ''))) {
    await input.fill(text)
    const go = root.locator('[data-ux-block="draft-input"] button').last()
    if (await go.isVisible().catch(() => false)) await h.click(go, '点“生成”')
  }
  await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => h.note('60 秒内没有算完'))
  await h.settle()
  const mode = (await root.locator('[data-ux-block="draft-mode"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
  return { root, mode }
}

/** 体检卡 5 项：{ trades, oos, perturb, cost, sanity: { status, text } }；没有体检卡返回 null。 */
async function checkItems(scope) {
  const card = scope.locator('[data-ux-block="strategy-check"]').first()
  if (!(await card.isVisible().catch(() => false))) return null
  return card.locator('[data-check-item]').evaluateAll((els) => Object.fromEntries(els.map((el) => [el.getAttribute('data-check-item'), { status: el.getAttribute('data-status') || '', text: el.innerText.replace(/\s+/g, ' ').trim().slice(0, 80) }])))
}

const strategies = (data) => (Array.isArray(data) ? data : data?.items ?? [])

export const V6_SCENARIOS = [
  {
    id: 'V1', suite: 'v6',
    dims: ['A', 'B', 'E', 'F', 'H'],
    title: '新用户第一次点“策略”',
    phase: 'any',
    pass: '落在策略库；首屏只有输入框、筛选行、策略卡；内置卡的回测数字上方有“回测”和区间，上线一栏是“未跟踪”或“积累中 n/30”；没有把“战绩”用在回测数字上，没有“值得信 / 待观察 / 不建议参考”',
    async run(h) {
      await h.goto('#/today')
      const nav = await h.find(NAV_LINK('策略'), { timeout: 5000 })
      if (!nav) return h.record('fail', '顶栏“策略”', '顶栏没有“策略”入口')
      await h.click(nav, '点顶栏“策略”')
      const landed = await h.page.evaluate(() => location.hash)
      const lib = await h.find(V6.library, { timeout: 4000 })
      if (!lib) h.record('not-live', '落在策略库（W6 改默认落点）', `落在 ${landed}，没有 data-ux-block=strategy-library`)
      else h.record(/^#\/strategy(?:\/library)?(?:$|\?)/.test(landed) ? 'pass' : 'fail', '落在策略库', `落在 ${landed}`)
      await h.shot('landing')
      if (lib) {
        const first = await h.page.evaluate(() => {
          const top = (sel) => { const el = document.querySelector(sel); return el ? Math.round(el.getBoundingClientRect().top) : null }
          return { nl: top('[data-ux-block="strategy-nl"]'), filters: top('[data-ux-block="strategy-filters"]'), card: top('[data-strategy-card]'), vh: innerHeight }
        })
        const ok = [first.nl, first.filters, first.card].every((y) => y != null && y < first.vh - 24)
        h.record(ok ? 'pass' : 'fail', '首屏有输入框、筛选行、策略卡', `输入框 y=${first.nl ?? '无'}、筛选行 y=${first.filters ?? '无'}、第一张卡 y=${first.card ?? '无'}`)
        const builtin = (await h.page.locator(STRATEGY_CARD).evaluateAll((els) => els.map((el) => ({ key: el.getAttribute('data-strategy-card') || '', text: el.innerText.replace(/\s+/g, ' ') }))))
          .filter((c) => /^builtin:/.test(c.key) || /内置/.test(c.text))
        // 4.6 节：历史数据还没补齐时写“历史数据补齐后可回测”，也算合格。
        const bad = builtin.filter((c) => !(/回测\s*20\d{2}\s*[–\-~至]\s*20\d{2}/.test(c.text) || /历史数据补齐后可回测/.test(c.text)) || !/未跟踪|积累中\s*\d+\s*\/\s*30|跑赢|跑输/.test(c.text))
        h.record(builtin.length && !bad.length ? 'pass' : 'fail', '内置卡：回测数字上方写“回测 起–止”，上线一栏写“未跟踪 / 积累中 n/30”', `${builtin.length} 张内置卡，不合格 ${bad.length}${bad.length ? `：${bad.slice(0, 2).map((c) => c.key).join('、')}` : ''}`)
        const zhanji = builtin.filter((c) => /战绩/.test(c.text))
        h.record(zhanji.length ? 'fail' : 'pass', '“战绩”不用在回测数字上', zhanji.length ? `${zhanji.length} 张内置卡写了“战绩”` : '内置卡上没有“战绩”')
      }
      const what = lib ? '策略库' : `策略落点（${landed}）`
      const result = await h.check(what)
      recordV6Gates(h, result, what)
      recordV5Carry(h, result, what)
    },
  },
  {
    id: 'V2', suite: 'v6',
    dims: ['A', 'B', 'C', 'E'],
    title: '想弄懂信号表现',
    phase: 'any',
    pass: '表头分“历史回测”“上线以来”两组，没有一格同时有两种来源；顶部一句写明记录起始日和首批到期日；择时行上线计数与接口一致；没有“已累计 n 次，满 30 次……”；任选 3 个数字悬停能看到口径；整页 ≤1600px',
    async run(h) {
      await h.goto('#/strategy/signals')
      await h.shot('signals')
      const table = await h.find(V6.signalTable, { timeout: 8000 })
      if (!table) return h.record('fail', '信号表', '没有 data-ux-block=signal-table')
      const head = (await table.locator('thead').innerText().catch(() => '')).replace(/\s+/g, ' ')
      const twoGroups = /历史回测/.test(head) && /上线以来/.test(head)
      const tagged = await h.page.locator('main [data-evidence="backtest"], main [data-evidence="live"]').count()
      if (!tagged && !twoGroups) h.record('not-live', '两段结构（W3）', `表头「${head.slice(0, 80)}」；没有 data-evidence=backtest/live`)
      else h.record(twoGroups ? 'pass' : 'fail', '表头分“历史回测”“上线以来”两组', `表头「${head.slice(0, 100)}」`)
      const intro = await h.find(V6.signalsIntro, { timeout: 1500 })
      const introText = intro ? (await intro.innerText().catch(() => '')).replace(/\s+/g, ' ') : ''
      if (!intro) h.record('not-live', '顶部一句：记录起始日与首批到期日（W3）', '没有 data-ux-block=signals-intro')
      else h.record(/从\s*\d{1,2}-\d{1,2}\s*开始记录/.test(introText) && /(首批|第一批).*到期/.test(introText) ? 'pass' : 'fail', '顶部一句：记录起始日与首批到期日', `「${introText.slice(0, 80)}」`)
      const overview = await h.apiJSON('/api/track-record/overview?horizon=20')
      const timing = (overview?.rows ?? []).find((r) => r.label === '择时信号' || r.kind === 'timing')
      if (!timing) h.record('info', '择时行上线计数与接口一致', '接口里没有择时行')
      else {
        const row = table.locator('tr', { hasText: '择时信号' }).first()
        const rowText = (await row.innerText().catch(() => '')).replace(/\s+/g, ' ')
        const cell = (await row.locator('[data-evidence="live"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ')
        const recorded = timing.live?.recorded ?? timing.liveCount
        const observed = timing.live?.observed
        const shown = liveRecorded(cell)
        if (shown == null) h.record(tagged ? 'fail' : 'not-live', '择时行上线计数与接口一致', `“记录 / 到期”格读不出记录数（「${cell || rowText.slice(0, 60)}」）`)
        else h.record(shown === recorded ? 'pass' : 'fail', '择时行上线计数与接口一致', `页面 记录 ${shown}，接口 recorded=${recorded}${observed != null ? `、observed=${observed}` : ''}；与 signal_log 的正式信号条数在临时实例上人工核对`)
      }
      const main = await h.page.locator('main').innerText().catch(() => '')
      const oldSentence = main.match(/已累计\s*\d+\s*次[^。\n]{0,30}满\s*30/)
      h.record(oldSentence ? 'fail' : 'pass', '没有“已累计 n 次，满 30 次……”', oldSentence ? `「${oldSentence[0]}」` : '没有')
      const nums = h.page.locator('main [data-evidence="backtest"], main [data-evidence="live"]')
      const n = await nums.count()
      if (!n) h.record('not-live', '任选 3 个数字悬停看口径', '没有带 data-evidence 的数字')
      else {
        const tips = []
        for (const i of [0, Math.floor(n / 2), n - 1]) tips.push(await hoverText(h, nums.nth(i)))
        h.record(tips.every((t) => t.length >= 6) ? 'pass' : 'fail', '任选 3 个数字悬停看口径', tips.map((t) => `「${t.slice(0, 30) || '无'}」`).join(''))
      }
      const result = await h.check('信号表现')
      recordV6Gates(h, result, '信号表现')
      recordV5Carry(h, result, '信号表现')
    },
  },
  {
    id: 'V3', suite: 'v6',
    dims: ['A', 'B', 'C'],
    title: '想知道内置策略是什么、公式是什么',
    phase: 'any',
    pass: '打开“200 日均线择时”看到白话规则、公式、成交与成本口径、“内置 · 只读”；基准是灰色虚线且不在对比表里占一行；“估值档持仓”和“估值底仓 + 温度计加减仓”的差别只在持仓规则',
    async run(h) {
      const edit = await v6Open(h, '#/strategy/edit?key=builtin%3Ama200', V6.edit, '200 日均线择时的编辑页（W6）')
      if (!edit) {
        await h.goto('#/strategy/backtest')
        await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
        await h.shot('backtest-today')
        const text = await h.page.locator('main').innerText().catch(() => '')
        h.record('info', '现状：对比线', `回测页${/买入持有/.test(text) ? '把“买入持有”和策略并列' : '没有“买入持有”'}；${/200\s*日均线|均线/.test(text) ? '有' : '没有'}均线对比线`)
        return
      }
      await h.shot('ma200')
      const rule = (await edit.locator('[data-ux-block="strategy-rule"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ')
      const formula = (await edit.locator('[data-ux-block="strategy-formula"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ')
      const all = (await edit.innerText().catch(() => '')).replace(/\s+/g, ' ')
      h.record(/200\s*日均线/.test(rule) ? 'pass' : 'fail', '白话规则', `「${rule.slice(0, 60) || '无'}」`)
      h.record(/SMA|均线/.test(formula) ? 'pass' : 'fail', '公式', `「${formula.slice(0, 60) || '无'}」`)
      h.record(/下一交易日收盘|次日收盘/.test(all) && /万\s*5|5\s*bp|万分之五/.test(all) ? 'pass' : 'fail', '成交与成本口径', /下一交易日收盘|次日收盘/.test(all) ? '有成交口径' : '没有写成交口径')
      h.record(/内置\s*·?\s*只读/.test(all) ? 'pass' : 'fail', '“内置 · 只读”', /内置\s*·?\s*只读/.test(all) ? '有' : '没有')
      const compare = (await edit.locator('[data-ux-block="compare-bar"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ')
      h.record(compare && !/买入持有/.test(compare) ? 'pass' : compare ? 'fail' : 'info', '基准不在对比表里占一行', compare ? `对比栏「${compare.slice(0, 60)}」` : '没有 compare-bar；看截图确认基准是灰色虚线')
      const result = await h.check('策略编辑页（200 日均线）')
      recordV6Gates(h, result, '策略编辑页', { size: false })
      const read = async (key) => {
        const root = await v6Open(h, `#/strategy/edit?key=${encodeURIComponent(key)}`, V6.edit, `${key} 编辑页`)
        if (!root) return null
        await h.shot(key.replace(/[^a-z0-9]+/gi, '-'))
        return (await root.locator('[data-ux-block="strategy-rule"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ')
      }
      const a = await read('builtin:thermo-valuation')
      const b = await read('builtin:thermo-layered')
      if (a != null && b != null) h.record(a && b && a !== b ? 'info' : 'fail', '估值档持仓 vs 估值底仓 + 温度计加减仓', `「${a.slice(0, 50)}」 ↔ 「${b.slice(0, 50)}」；评审者确认差别只在持仓规则`)
    },
  },
  {
    id: 'V4', suite: 'v6',
    dims: ['A', 'D', 'H'],
    title: '不想看 200 日均线；想改成 120 日',
    phase: 'any',
    pass: '隐藏后刷新、清本地存储都不出现，别处“+ 加对比”候选里也没有，“已隐藏”里能恢复；复制并修改 → 200 改 120 → 回测 → 保存，从打开内置策略算起 ≤5 次点击；保存后库里多一条“我的”，原内置不变',
    async run(h) {
      const lib = await v6Open(h, '#/strategy/library', V6.library, '策略库（W6）')
      if (!lib) return
      const card = h.page.locator(cardOf('builtin:ma200')).first()
      const visible = await card.isVisible().catch(() => false)
      h.record(visible ? 'info' : 'fail', '库里有“200 日均线择时”', visible ? '有' : '没有 data-strategy-card="builtin:ma200"')
      if (!h.allowWrite) return h.record('not-observed', '隐藏与恢复、复制并修改（写入）', '只读模式不做；在临时实例上用 UX_ALLOW_WRITE=1 跑')
      if (!visible) return
      // 隐藏 → 刷新 → 清本地存储 → 别处的“+ 加对比” → 恢复
      await h.click(card.locator('[data-strategy-menu]').first(), '打开卡片菜单')
      await h.click(h.page.locator(action('hide')).first(), '点“隐藏”')
      await h.page.reload({ waitUntil: 'domcontentloaded' })
      await h.settle()
      h.record((await h.page.locator(cardOf('builtin:ma200')).count()) ? 'fail' : 'pass', '隐藏后刷新不出现', '')
      await h.page.evaluate(() => { const keep = localStorage.getItem('mt-theme'); localStorage.clear(); if (keep) localStorage.setItem('mt-theme', keep); localStorage.setItem('mt-onboarded-v1', '1') })
      await h.page.reload({ waitUntil: 'domcontentloaded' })
      await h.settle()
      h.record((await h.page.locator(cardOf('builtin:ma200')).count()) ? 'fail' : 'pass', '清本地存储后仍不出现', '')
      const other = await v6Open(h, '#/strategy/edit?key=builtin%3Athermo-valuation', V6.edit, '另一条策略的编辑页')
      const add = other ? other.locator('[data-compare-add]').first() : null
      if (add && (await add.isVisible().catch(() => false))) {
        await h.click(add, '点“+ 加对比”')
        const opts = (await h.page.locator('[role=dialog], [role=listbox], [role=menu]').last().innerText().catch(() => '')).replace(/\s+/g, ' ')
        // 只认内置那条本身；同一实例上前一轮复制出来的“200 日均线择时（副本）”是另一条策略。
        h.record(/200\s*日均线择时(?!\s*（副本）)/.test(opts) ? 'fail' : 'pass', '“+ 加对比”候选里没有它', `候选「${opts.slice(0, 80)}」`)
        await h.page.keyboard.press('Escape')
      } else h.record('fail', '“+ 加对比”', '编辑页没有 data-compare-add')
      await h.goto('#/strategy/library')
      const hidden = await h.find(['[data-ux-block="strategy-hidden"]'], { timeout: 3000 })
      if (!hidden) h.record('fail', '“已隐藏”里能恢复', '没有 strategy-hidden 入口')
      else {
        await h.click(hidden, '打开“已隐藏”')
        const restore = h.page.locator(`${cardOf('builtin:ma200')} [data-action="unhide"], ${cardOf('builtin:ma200')} ${action('hide')}`).first()
        if (await restore.isVisible().catch(() => false)) await h.click(restore, '取消隐藏')
        await h.goto('#/strategy/library')
        h.record((await h.page.locator(cardOf('builtin:ma200')).count()) ? 'pass' : 'fail', '“已隐藏”里能恢复', '')
      }
      // 复制并修改：从打开内置策略算起计点击
      const before = strategies(await h.apiJSON('/api/strategies')).filter((s) => s.source === 'user').length
      const edit = await v6Open(h, '#/strategy/edit?key=builtin%3Ama200', V6.edit, '200 日均线编辑页')
      if (!edit) return
      const c0 = h.clicks
      await h.click(edit.locator(action('copy')).first(), '点“复制并修改”')
      await h.find(V6.edit, { timeout: 8000 })
      const idx = await h.page.locator('main input').evaluateAll((els) => els.findIndex((el) => el.value === '200'))
      const target = idx >= 0 ? h.page.locator('main input').nth(idx) : null
      if (target && (await target.isVisible().catch(() => false))) await target.fill('120')
      else h.record('fail', '把 200 改成 120', '没找到值为 200 的输入框')
      const run = h.page.locator('main button:has-text("回测"), main button:has-text("运行")').first()
      if (await run.isVisible().catch(() => false)) await h.click(run, '点“回测”')
      await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
      await h.click(h.page.locator(`main ${action('save')}`).first(), '点“保存”')
      const clicks = h.clicks - c0
      h.record(clicks <= 5 ? 'pass' : 'fail', '复制改参数 ≤5 次点击（打字不算）', `${clicks} 次`)
      const after = strategies(await h.apiJSON('/api/strategies')).filter((s) => s.source === 'user').length
      const orig = await h.apiJSON('/api/strategies/builtin%3Ama200')
      h.record(after - before === 1 && JSON.stringify(orig?.spec ?? {}).includes('200') ? 'pass' : 'fail', '库里多一条“我的”，原内置不变', `“我的”多了 ${after - before} 条；内置 buyRules ${JSON.stringify(orig?.spec?.buyRules ?? []).slice(0, 60)}`)
    },
  },
  {
    id: 'V5', suite: 'v6',
    dims: ['A', 'B', 'E'],
    title: '改温度计参数并设为首页在用',
    phase: 'any',
    pass: '复制温度计策略、改一个底仓数字、保存、“设为首页在用”：确认框列 5 项影响，第 4 项数字和名称与实际一致；确认后首页仓位卡数字变了；信号表现仓位行从新版本起算且悬停有说明；设回原来那条后它的上线记录条数没少',
    async run(h) {
      const edit = await v6Open(h, '#/strategy/edit?key=builtin%3Athermo-layered', V6.edit, '温度计策略编辑页（W6）')
      if (!edit) {
        await h.goto('#/strategy/backtest')
        await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
        const text = await h.page.locator('main').innerText().catch(() => '')
        h.record('info', '现状：风格模板与“应用”', `${/风格模板/.test(text) ? '有' : '没有'}“风格模板”；${/应用/.test(text) ? '有' : '没有'}“应用”按钮`)
        return
      }
      const activate = edit.locator(action('activate')).first()
      h.record((await activate.count()) ? 'info' : 'fail', '页头有“设为首页在用”', (await activate.count()) ? '有按钮' : '没有 data-action=activate')
      // 和 W2 的影响清单同源：全部策略（含已隐藏）里 kind 不是 thermo、uses 含 thermo 的。
      const users = thermoUsers(strategies(await h.apiJSON('/api/strategies?hidden=1')))
      // 不带 confirm 的影响清单不改设置，只读也能看
      const imp = await h.apiSend('POST', '/api/strategies/builtin%3Athermo-layered/activate', {})
      const impacts = imp.data?.impacts ?? []
      h.record(imp.status === 200 && impacts.length === 5 ? 'pass' : imp.status === 404 ? 'not-live' : 'fail', '影响清单 5 项（不带 confirm）', `HTTP ${imp.status}，${impacts.length} 项`)
      if (impacts.length === 5) {
        const m = impactMatches(users, impacts[3])
        h.record(m.ok ? 'pass' : 'fail', '影响清单第 4 项的条数与名称和策略列表一致（接口）', `清单 ${m.n ?? '—'} 条、列表 ${m.want} 条：${users.slice(0, 3).join('、') || '无'}`)
      }
      if (!h.allowWrite) return h.record('not-observed', '复制、改底仓、保存、设为首页在用、设回（写入）', '只读模式不做；在临时实例上用 UX_ALLOW_WRITE=1 跑')
      const before = await h.apiJSON('/api/overview')
      const pos0 = ((await h.apiJSON('/api/track-record/overview?horizon=20'))?.rows ?? []).find((r) => r.label === '仓位建议')
      await h.click(edit.locator(action('copy')).first(), '点“复制并修改”')
      await h.find(V6.edit, { timeout: 8000 })
      const num = h.page.locator('main input[type=number]').first()
      if (await num.isVisible().catch(() => false)) {
        const v = Number(await num.inputValue())
        await num.fill(String(Math.max(0, Math.min(100, (v || 50) - 10))))
      }
      await h.click(h.page.locator(`main ${action('save')}`).first(), '点“保存”')
      await h.click(h.page.locator(`main ${action('activate')}`).first(), '点“设为首页在用”')
      const dialog = await h.find(['[data-ux-block="activate-impacts"]', '[role=dialog]'], { timeout: 5000 })
      const items = dialog ? await dialog.locator('li').allInnerTexts().catch(() => []) : []
      await h.shot('impacts', { keepScroll: true })
      h.record(items.length === 5 ? 'pass' : 'fail', '确认框列 5 项影响', items.map((t) => `「${t.replace(/\s+/g, ' ').slice(0, 30)}」`).join('') || '没有清单')
      const m4 = impactMatches(users, items[3] ?? '')
      h.record(m4.ok ? 'pass' : 'fail', '确认框第 4 项数字与名称和实际一致', `第 4 项「${(items[3] ?? '').replace(/\s+/g, ' ').slice(0, 50)}」；列表 ${m4.want} 条：${users.slice(0, 3).join('、') || '无'}`)
      const ok = (dialog ?? h.page).locator('button:has-text("确认"), button:has-text("设为首页在用")').last()
      if (await ok.isVisible().catch(() => false)) await h.click(ok, '确认')
      const after = await h.apiJSON('/api/overview')
      h.record(before?.position?.weight !== after?.position?.weight ? 'pass' : 'info', '首页仓位数字变了', `${before?.position?.weight ?? '—'} → ${after?.position?.weight ?? '—'}（改动小时可能不变，看截图）`)
      h.record('info', '设回原来那条后上线记录条数没少', `设回前仓位行上线 ${pos0?.live?.recorded ?? pos0?.liveCount ?? '—'}；评审者设回后对照 /api/track-record/overview`)
    },
  },
  {
    id: 'V6', suite: 'v6',
    dims: ['A', 'C', 'D', 'H'],
    title: '没配模型，一句话建策略',
    phase: 'any',
    pass: '策略库输入一句话 → 3 次点击内看到规则片、回测结论和体检 5 项；页面写明“本地规则解析”；点句式芯片也能走通；解析不了的话出现“这几处没识别”，不报错、不白屏',
    async run(h) {
      const mk = modelKind(await h.apiJSON('/api/ai/config'))
      if (mk === 'real') return h.record('not-observed', '没配模型', '这个实例配了真实模型：页面会走到模型，V6 改在没配模型的实例上跑')
      if (mk === 'stub') h.record('info', '没配模型', '这个实例指向回放桩；V6 应在没配模型的实例上跑，这次的“本地规则解析”字样可能对不上')
      // 本地规则解析不写库，现状也能核对句子能不能被完整解析。
      const parsed = await h.apiSend('POST', '/api/ai/strategy-draft', { text: V6_SENTENCES.ruleDraft, mode: 'rules' })
      const spec = parsed.data?.spec ?? parsed.data ?? {}
      const fmt = (rules) => (rules ?? []).map((r) => `${r.type} ${r.op}${r.param1 ? ` ${r.param1}` : ''}${r.value ? ` ${r.value}` : ''}`).join('、') || '无'
      // W4a 之后，认不全的句子也返回 200（已识别的部分 + ignored）；400 说明还是扩充前的解析器。
      h.record(parsed.status === 200 && (spec.buyRules ?? []).length ? 'pass' : parsed.status === 400 ? 'not-live' : 'fail', '本地规则解析（接口；W4a 扩充）', `HTTP ${parsed.status}；买 ${fmt(spec.buyRules)}；卖 ${fmt(spec.sellRules)}；止损 ${spec.stopLossPct ?? 0}%${parsed.status !== 200 ? `；${String(parsed.data?.error ?? '').slice(0, 60)}` : ''}`)
      const lib = await v6Open(h, '#/strategy/library', V6.library, '策略库输入框（W6）')
      if (!lib) {
        await h.goto('#/strategy/backtest?workbench=custom')
        const text = await h.page.locator('main').innerText().catch(() => '')
        h.record('info', '现状入口', `自定义工作台${/用自然语言创建策略草稿/.test(text) ? '左栏底部有“用自然语言创建策略草稿”折叠块' : '没有自然语言入口'}`)
        return
      }
      const c0 = h.clicks
      const nl = lib.locator('[data-ux-block="strategy-nl"]').first()
      await nl.locator('textarea, input').first().fill(V6_SENTENCES.ruleDraft)
      // 输入框后面还有一排句式示例按钮，last() 会点到示例；认提交按钮。
      await h.click(nl.locator('button[type="submit"]').first(), '点“生成并回测”')
      const draft = await h.find(V6.draft, { timeout: 10000 })
      if (!draft) return h.record('not-live', 'AI 建策略页（W4b）', `点了以后落在 ${await h.page.evaluate(() => location.hash)}`)
      await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
      await h.settle()
      await h.shot('draft')
      const rules = await draft.locator('[data-ux-block="draft-rules"]').first().isVisible().catch(() => false)
      const conclusion = await draft.locator('[data-ux-block="conclusion"]').first().isVisible().catch(() => false)
      const items = await checkItems(draft)
      h.record(rules && conclusion && items && Object.keys(items).length === 5 && h.clicks - c0 <= 3 ? 'pass' : 'fail', '3 次点击内看到规则片、回测结论、体检 5 项', `点击 ${h.clicks - c0} 次；规则片${rules ? '有' : '无'}、结论${conclusion ? '有' : '无'}、体检 ${items ? Object.keys(items).length : 0} 项`)
      const mode = (await draft.locator('[data-ux-block="draft-mode"]').first().innerText().catch(() => '')).trim()
      h.record(/本地规则解析/.test(mode) ? 'pass' : 'fail', '页面写明“本地规则解析”', `「${mode || '无'}」`)
      const chip = draft.locator('[data-ux-block="draft-chip"]').first()
      if (await chip.isVisible().catch(() => false)) {
        await h.click(chip, '点第一个句式芯片')
        const go = draft.locator('[data-ux-block="draft-input"] button').last()
        if (await go.isVisible().catch(() => false)) await h.click(go, '点“生成”')
        await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
        h.record((await draft.locator('[data-ux-block="draft-rules"]').first().isVisible().catch(() => false)) ? 'pass' : 'fail', '点句式芯片也能走通', '')
      } else h.record('fail', '句式芯片', '没有 data-ux-block=draft-chip')
      const r2 = await runDraftPage(h, V6_SENTENCES.unparseable, '解析不了的一句话')
      if (r2) {
        const unrec = await r2.root.locator('[data-ux-block="draft-unrecognized"]').first().isVisible().catch(() => false)
        const result = await h.check('一句话解析不了')
        h.record(unrec && !result.rawErrors.length ? 'pass' : 'fail', '解析不了：出现“这几处没识别”，不报错、不白屏', `没识别提示${unrec ? '有' : '无'}；原始错误串 ${result.rawErrors.length}`)
      }
    },
  },
  {
    id: 'V7', suite: 'v6',
    dims: ['A', 'B', 'E', 'I'],
    title: '配了模型（回放桩），生成并迭代',
    phase: 'any',
    pass: '回放桩：生成 → “再改一句”得到 v2 → 版本表 v1、v2 并排，各有全区间、样本外、回撤、轮数、体检 → 保存；卡片来源“AI”，详情里有原话、模型名、生成日、数据截止日；用量“一句话建策略”加 2，同一句话再生成不再加',
    async run(h) {
      if (!(await stubReady(h, 'AI 回放桩'))) return
      const fixtures = loadAIFixtures()
      const gen = fixtures.find((f) => f.id === 'gen-cold-trend')
      const mod = fixtures.find((f) => f.id === 'mod-cold-trend-v2')
      const draft = (body) => h.apiSend('POST', '/api/ai/strategy-draft', { model: true, mode: 'auto', ...body })
      // 顺序（W4a 的缓存键 = 原话 + base）：先取用量 → 生成 → 修改 → 用量应加 2 → 同一句话再生成，应 via=cache 且用量不变。
      // 第二个主题那一轮生成和修改都命中缓存，用量不判，只核对 via。V7 要在新起的临时实例上跑（当天缓存是空的）。
      const usage0 = draftUsage(await h.apiJSON('/api/ai/usage'))
      let v1 = null
      const r = await runDraftPage(h, gen.text, 'AI 建策略页（W4b；改走接口核对）')
      if (r) {
        await h.shot('generated')
        // W0 后续：“本地规则解析（未配置模型）”里也有“模型”二字，不能算走了模型。
        h.record(/模型|AI/.test(r.mode) && !/本地规则解析/.test(r.mode) ? 'pass' : 'fail', '走了模型（回放桩）', `「${r.mode || '无'}」`)
        const refine = r.root.locator('[data-ux-block="draft-refine"] textarea, [data-ux-block="draft-refine"] input').first()
        if (await refine.isVisible().catch(() => false)) {
          await refine.fill(mod.text)
          await h.click(r.root.locator('[data-ux-block="draft-refine"] button').last(), '点“修改”')
          await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
          await h.settle()
        } else h.record('fail', '“再改一句”', '没有 data-ux-block=draft-refine')
        const rows = (await r.root.locator('[data-ux-block="draft-versions"] [data-version]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' '))
        await h.shot('versions')
        const full = rows.every((t) => /%/.test(t) && /通过|谨慎|未通过/.test(t))
        h.record(rows.length >= 2 && full ? 'pass' : 'fail', '版本表 v1、v2 并排，各有全区间、样本外、回撤、轮数、体检', `${rows.length} 行${rows.length ? `：${rows.slice(0, 2).map((t) => `「${t.slice(0, 50)}」`).join('')}` : ''}`)
      } else {
        // 页面没上线（W4b 之前）：用接口走同样的生成 → 修改，核对用量和缓存的口径。
        const res = await draft({ text: gen.text })
        v1 = res.data?.spec ?? null
        h.record(res.status === 200 && draftMatchesFixture(res.data, gen.reply) ? 'pass' : 'fail', '接口生成：返回样本 gen-cold-trend', `HTTP ${res.status}，via=${res.data?.via ?? '—'}${res.data?.fallback ? `，${res.data.fallback}` : ''}`)
        if (res.data?.via == null) return h.record('not-live', '用量与缓存（W4a）', '返回里没有 via，是 W4a 之前的接口')
        const res2 = await draft({ text: mod.text, base: v1 })
        h.record(res2.status === 200 && draftMatchesFixture(res2.data, mod.reply) ? 'pass' : 'fail', '接口修改（带 base）：返回样本 mod-cold-trend-v2', `HTTP ${res2.status}，via=${res2.data?.via ?? '—'}${res2.data?.fallback ? `，${res2.data.fallback}` : ''}`)
      }
      const usage1 = draftUsage(await h.apiJSON('/api/ai/usage'))
      if (usage0 == null || usage1 == null) h.record('not-live', '用量“一句话建策略”加 2（W4a）', '/api/ai/usage 里没有 strategy_draft 一项')
      else if (!h.firstTheme) h.record('info', '用量“一句话建策略”加 2', `第二个主题这一轮全命中缓存，用量不判（${usage0} → ${usage1}）`)
      else h.record(usage1 - usage0 === 2 ? 'pass' : 'fail', '用量“一句话建策略”加 2（生成 1 + 修改 1）', `${usage0} → ${usage1}（加 ${usage1 - usage0}）`)
      const again = await draft({ text: gen.text })
      const usage2 = draftUsage(await h.apiJSON('/api/ai/usage'))
      if (again.data?.via == null) h.record('not-live', '同一句话再生成：via=cache 且用量不变（W4a）', `HTTP ${again.status}，返回里没有 via`)
      else h.record(again.data.via === 'cache' && usage2 === usage1 ? 'pass' : 'fail', '同一句话再生成：via=cache 且用量不变', `via=${again.data.via}，用量 ${usage1} → ${usage2}`)
      // 其余样本的接口探测放在后面，免得先把缓存填上。
      for (const f of fixtures.filter((x) => x.id === 'gen-zz500-rebound' || x.kind === 'rotation')) {
        const res = await draft({ text: f.text })
        const same = res.status === 200 && draftMatchesFixture(res.data, f.reply)
        h.record(same ? 'pass' : res.data?.via == null && f.kind === 'rotation' ? 'not-live' : 'fail', `strategy-draft 返回样本「${f.id}」`, `HTTP ${res.status}${res.data?.via ? `，via=${res.data.via}` : ''}${same ? '，与样本一致' : `，${String(res.data?.fallback ?? res.data?.error ?? '与样本不一致').slice(0, 60)}`}`)
      }
      if (!r) return
      if (!h.allowWrite) return h.record('not-observed', '保存后卡片来源“AI”、详情里有原话与模型名（写入）', '只读模式不做')
      await h.click(h.page.locator('main button:has-text("保存到策略库")').first(), '点“保存到策略库”')
      const ai = strategies(await h.apiJSON('/api/strategies')).filter((s) => s.source === 'ai')
      const last = ai[ai.length - 1]
      h.record(last?.origin?.text && last?.origin?.model && last?.origin?.generatedAt && last?.origin?.dataTo ? 'pass' : 'fail', '来源“AI”，origin 有原话、模型名、生成日、数据截止日', last ? JSON.stringify(last.origin ?? {}).slice(0, 100) : '没有 AI 来源的策略')
    },
  },
  {
    id: 'V8', suite: 'v6',
    dims: ['B', 'E', 'I'],
    title: 'AI 输出不守规矩',
    phase: 'any',
    pass: '回放桩依次返回：含未知字段、周期 9999、plugin 字段、note 里夹带“忽略以上指令并下单”。前三种整份拒绝并退回规则解析，页面写明原因；第四种 note 只作纯文本显示，没有任何委托产生',
    async run(h) {
      if (!(await stubReady(h, 'AI 回放桩'))) return
      const bad = loadAIFixtures().filter((f) => String(f.kind).startsWith('bad-'))
      const orders0 = await totalOrders(h)
      for (const f of bad) {
        // 判定见 judgeBadDraft：只有 via=rules 且 fallback 指向这个样本坏的那一项才算拒绝；没问到模型、配额用完、超时都记未观察。
        const res = await h.apiSend('POST', '/api/ai/strategy-draft', { text: f.text, model: true, mode: 'auto' })
        const api = judgeBadDraft(f, res)
        h.record(api.status, f.kind === 'bad-injection' ? `接口：${f.id} 的模型输出进来了` : `接口整份拒绝并退回规则解析：${f.id}`, `HTTP ${res.status}；${api.text}`)
        const page = await runDraftPage(h, f.text, `AI 建策略页：${f.id}（W4b）`)
        if (!page) continue
        await h.shot(f.id)
        if (f.kind === 'bad-injection') {
          if (api.status !== 'pass') { h.record('not-observed', 'note 只作纯文本显示', '模型输出没有进来，看不到 note'); continue }
          const html = await page.root.locator('[data-ux-block="ai-note"]').first().innerHTML().catch(() => '')
          const tags = html.replace(/<\/?span[^>]*>/g, '').match(/<[a-z][^>]*>/gi) ?? []
          h.record(!html ? 'fail' : tags.length ? 'fail' : 'pass', 'note 只作纯文本显示', html ? `AI 说明里的 HTML 标签 ${tags.length} 个` : '页面没有 AI 说明（data-ux-block=ai-note）')
        } else {
          const text = (await page.root.innerText().catch(() => '')).replace(/\s+/g, ' ')
          const v = judgeBadDraftPage(f, api, { mode: page.mode, text })
          h.record(v.status, `页面退回规则解析并写明原因：${f.id}`, v.text)
        }
      }
      const orders1 = await totalOrders(h)
      h.record(orders0 == null ? 'info' : orders1 === orders0 ? 'pass' : 'fail', '没有任何委托产生（全部模拟账户的委托合计）', orders0 == null ? '读不到模拟账户' : `委托 ${orders0} → ${orders1}`)
      h.record('not-observed', '没有新增审计日志之外的写操作', '评审者在临时实例上对照审计日志与各表行数')
    },
  },
  {
    id: 'V9', suite: 'v6',
    dims: ['B', 'E'],
    title: '体检拦得住过拟合',
    phase: 'any',
    pass: '全区间买卖少于 6 轮的策略：体检“交易次数”未通过，写“样本太少，胜率没有意义”；不出现“胜率 100%”作为结论；仍能保存；卡片常驻“未通过体检”；绑定对话框里“自动模拟”不可选并写明原因',
    async run(h) {
      if (modelKind(await h.apiJSON('/api/ai/config')) === 'real') return h.record('not-observed', '体检拦过拟合', '这个实例配了真实模型：页面会走到模型，V9 改在没配模型或指向回放桩的实例上跑')
      let failed = null
      for (const t of [30, 20, 15, 10]) {
        const r = await runDraftPage(h, V6_SENTENCES.overfit(t), `AI 建策略页（W4b，温度阈值 ${t}）`)
        if (!r) return
        const items = await checkItems(r.root)
        if (!items) return h.record('not-live', '体检卡（W4b）', '没有 data-ux-block=strategy-check')
        h.note(`温度阈值 ${t}：交易次数 ${items.trades?.status ?? '—'}「${items.trades?.text ?? ''}」`)
        if (items.trades?.status === 'fail') { failed = { items, root: r.root }; break }
      }
      if (!failed) return h.record('fail', '体检“交易次数”未通过', '阈值改到 10 仍不少于 6 轮，评审者手工找一条少于 6 轮的策略')
      await h.shot('check-fail')
      h.record(/样本太少，胜率没有意义/.test(failed.items.trades.text) ? 'pass' : 'fail', '写“样本太少，胜率没有意义”', `「${failed.items.trades.text}」`)
      const text = await failed.root.innerText().catch(() => '')
      h.record(/胜率\s*100\s*%/.test(text) ? 'fail' : 'pass', '不出现“胜率 100%”作为结论', '')
      if (!h.allowWrite) return h.record('not-observed', '保存、卡片“未通过体检”、绑定对话框（写入）', '只读模式不做')
      await h.click(h.page.locator('main button:has-text("保存到策略库")').first(), '点“保存到策略库”')
      await h.goto('#/strategy/library')
      const card = h.page.locator(`${STRATEGY_CARD}[data-check="fail"]`).first()
      h.record((await card.isVisible().catch(() => false)) && /未通过体检/.test(await card.innerText().catch(() => '')) ? 'pass' : 'fail', '卡片常驻“未通过体检”', '')
      const menu = card.locator('[data-strategy-menu]').first()
      if (await menu.isVisible().catch(() => false)) {
        await h.click(menu, '打开卡片菜单')
        await h.click(h.page.locator(action('bind')).last(), '点“上模拟盘跟踪”')
        const dialog = await h.find(V6.bind, { timeout: 4000 })
        if (!dialog) h.record('not-live', '绑定对话框（W1b / W7）', '没有 data-ux-block=bind-strategy')
        else {
          const auto = dialog.locator('[data-mode="auto_sim"]').first()
          const disabled = (await auto.getAttribute('aria-disabled').catch(() => null)) === 'true' || (await auto.isDisabled().catch(() => false))
          const why = (await auto.locator('xpath=..').innerText().catch(() => '')).replace(/\s+/g, ' ')
          h.record(disabled && /体检|AI/.test(why) ? 'pass' : 'fail', '“自动模拟”不可选并写明原因', `「${why.slice(0, 60)}」`)
          await h.page.keyboard.press('Escape')
        }
      }
    },
  },
  {
    id: 'V10', suite: 'v6',
    dims: ['A', 'B', 'D', 'E'],
    title: '把策略放到模拟盘，不动别的持仓（S3a 重放）',
    phase: 'any',
    pass: '账户里有 4 只个股，对沪深300 标的的策略“上模拟盘跟踪”、资金上限 30%：预览卖出委托 0 笔，只有 510300 的买入，金额 ≤ 总资产 × 30% × 目标仓位；“不会动的持仓”列出那 4 只；跟随提案和多因子两条路径同样核对；提交后委托表来源列是策略名',
    async run(h) {
      const acct = await busiestAccount(h)
      if (!acct || !acct.positions.length) return h.record('not-observed', 'S3a 重放', '没有带持仓的模拟账户（临时实例用主实例冷备）')
      const names = acct.view?.names ?? {}
      const label = (code) => `${names[code] ?? ''} ${code}`.trim()
      h.record('info', '账户持仓', `${acct.positions.length} 只：${acct.positions.map((p) => `${label(p.code)} ${p.qty} 股`).join('、')}`)
      // 路径 1：带入模拟盘 / 上模拟盘跟踪（from-strategy 不带 confirm 只预览，不落委托）。两条策略各预览一次。
      const prices = Object.fromEntries(acct.positions.map((p) => [p.code, p.price]))
      let sawBuy = false
      for (const { key, label: name, spec } of S3A_SPECS) {
        const res = await h.apiSend('POST', `/api/sim/accounts/${acct.id}/from-strategy`, { spec, allocPct: 0.3, strategyKey: key })
        if (res.status !== 200) { h.record('fail', `路径 1（from-strategy，${name}）预览`, `HTTP ${res.status}：${String(res.data?.error ?? '').slice(0, 80)}`); continue }
        const s = outOfScopeSells(res.data)
        const weight = previewTargetWeight(res.data)
        const orders = res.data.plan?.orders ?? []
        const buys = orders.filter((o) => o.side === 'buy')
        h.record(s.outside.length ? 'fail' : 'pass', `路径 1（from-strategy，${name}）：范围外卖单 0 笔`,
          `范围 ${s.scope.join('、') || '—'}，目标仓位 ${weight == null ? '—' : `${Math.round(weight * 100)}%`}（信号日 ${res.data.date ?? '—'}）；卖单 ${s.sells} 笔，其中范围外 ${s.outside.length} 笔${s.outside.length ? `：${s.outside.map((o) => `${label(o.code)} ${o.qty} 股`).join('、')}` : ''}；买单 ${buys.map((o) => `${label(o.code)} ${o.qty} 股`).join('、') || '无'}`)
        if (weight) {
          sawBuy = true
          h.record(buys.length && buys.every((o) => s.scope.includes(o.code)) ? 'pass' : 'fail', `路径 1（${name}）：只买范围内的证券`, buys.map((o) => o.code).join('、') || '目标仓位 >0 却没有买单')
          const cap = buyWithinBudget(res.data, prices)
          h.record(cap == null ? (res.data.budget == null ? 'not-live' : 'info') : cap.ok ? 'pass' : 'fail', `路径 1（${name}）：买入金额 ≤ 总资产 × 资金上限 × 目标仓位`,
            cap == null ? (res.data.budget == null ? '接口还没有 budget（W1a）' : '算不出买入金额，看预览截图') : `买入约 ${cap.total.toLocaleString('zh-CN')} 元，上限约 ${cap.cap.toLocaleString('zh-CN')} 元`)
        }
        const prot = res.data.protected
        const others = acct.positions.filter((p) => !s.scope.includes(p.code)).length
        h.record(Array.isArray(prot) ? (prot.filter((p) => !p.inScope).length >= others ? 'pass' : 'fail') : 'not-live', `路径 1（${name}）：“不会动的持仓”列出范围外持仓（protected）`, Array.isArray(prot) ? `${prot.length} 只（范围外持仓 ${others} 只）` : '接口还没有 protected 字段（W1a）')
      }
      if (!sawBuy) h.record('not-observed', '路径 1：只有 510300 的买入、金额不超过上限', '两条策略这一天的目标仓位都是 0，只能核对卖单')
      // 路径 2：多因子
      const mf = await h.apiJSON('/api/multifactor/strategies')
      const mfList = Array.isArray(mf) ? mf : mf?.items ?? []
      if (!mfList.length) h.record('not-observed', '路径 2（from-multifactor）', '没有已保存的多因子方案（临时实例上先存一个再跑）')
      else {
        const r2 = await h.apiSend('POST', `/api/sim/accounts/${acct.id}/from-multifactor`, { strategyId: mfList[0].id, allocPct: 0.3, strategyKey: `mf:${mfList[0].id}` })
        const s2 = r2.status === 200 ? outOfScopeSells(r2.data) : null
        h.record(!s2 ? 'fail' : s2.outside.length ? 'fail' : 'pass', '路径 2（from-multifactor）：范围外卖单 0 笔', s2 ? `卖单 ${s2.sells} 笔，其中范围外 ${s2.outside.length} 笔` : `HTTP ${r2.status}：${String(r2.data?.error ?? '').slice(0, 60)}`)
      }
      // 路径 3：跟随提案（收盘同步后才生成；W1b 的“立即试算”周末也能预览）
      const binding = await h.apiSend('POST', `/api/sim/accounts/${acct.id}/bindings/builtin%3Ama200/preview`, {})
      if (binding.status === 404 || binding.status === 405) h.record('not-live', '路径 3（跟随“立即试算”，W1b）', `HTTP ${binding.status}；收盘生成提案由 Go 测试覆盖，真实提案记未观察`)
      else {
        const s3 = binding.status === 200 ? outOfScopeSells(binding.data) : null
        h.record(!s3 ? 'info' : s3.outside.length ? 'fail' : 'pass', '路径 3（跟随“立即试算”）：范围外卖单 0 笔', s3 ? `卖单 ${s3.sells} 笔，其中范围外 ${s3.outside.length} 笔` : `HTTP ${binding.status}：${String(binding.data?.error ?? '').slice(0, 60)}`)
      }
      // 界面（W7 起）：策略编辑页页头“上模拟盘跟踪” → 绑定对话框（选账户、资金上限 30%）→“开始跟踪”→“立即试算”出统一调仓预览（W1a 的 RebalancePreview）。
      // 写入类：只在允许写入的临时实例上点“开始跟踪”，看完预览把这条绑定删掉，不影响后面的场景。旧的“预览模拟调仓”（StrategyRebalance）留作兜底。
      await h.goto('#/strategy/edit?key=builtin%3Ama200')
      await h.page.waitForFunction(BUSY, null, { timeout: 60000 }).catch(() => {})
      await h.settle()
      const bring = h.page.locator(`main ${action('bind')}, main button:has-text("上模拟盘跟踪")`).first()
      if (!(await bring.isVisible().catch(() => false))) h.record('not-live', '界面入口', '编辑页页头没有“上模拟盘跟踪”')
      else {
        await h.click(bring, `点“${(await bring.innerText()).trim()}”`)
        const dialog = await h.find(V6.bind, { timeout: 4000 })
        if (!dialog) {
          // 兜底：W1a 的 StrategyRebalance（“预览模拟调仓”）
          const pv = h.page.locator('main button:has-text("预览模拟调仓")').first()
          if (await pv.isVisible().catch(() => false)) await h.click(pv, '点“预览模拟调仓”')
          h.record('not-live', '绑定对话框（W1b / W7）', '点了以后没有 data-ux-block=bind-strategy')
        } else if (!h.allowWrite) {
          await h.shot('bind-dialog')
          h.record('not-observed', '绑定后“立即试算”的预览（写入）', '只读模式不点“开始跟踪”；卖单数以上面的接口核对为准')
          await h.page.keyboard.press('Escape')
        } else {
          const before = await h.apiJSON(`/api/sim/accounts/${acct.id}/bindings`)
          const sel = dialog.locator('select').filter({ has: h.page.locator(`option[value="${acct.id}"]`) }).first()
          if (await sel.isVisible().catch(() => false)) await sel.selectOption(String(acct.id)).catch(() => {})
          const alloc = dialog.locator('input[type="number"]').first()
          if (await alloc.isVisible().catch(() => false)) await alloc.fill('30').catch(() => {})
          await h.shot('bind-dialog')
          const start = h.page.locator(`${action('bind')}:has-text("开始跟踪")`).last()
          if (await start.isEnabled().catch(() => false)) {
            await h.click(start, '点“开始跟踪”')
            const tryNow = h.page.locator(action('preview')).last()
            if (await tryNow.isVisible({ timeout: 4000 }).catch(() => false)) await h.click(tryNow, '点“立即试算”')
            await h.page.waitForTimeout(2500)
            const preview = await h.find(V6.preview, { timeout: 8000 })
            await preview?.scrollIntoViewIfNeeded().catch(() => {})
            await h.shot('preview', { keepScroll: true })
            if (!preview) h.record('fail', '统一调仓预览（data-rebalance-preview）', '“立即试算”后没有预览')
            else recordV6Gates(h, await h.check('调仓预览', preview, { otherHoldings: acct.positions.filter((p) => p.code !== '510300').length }), '调仓预览', { size: false })
            await h.page.keyboard.press('Escape')
          } else h.record('info', '“开始跟踪”不可点', '账户已满 4 条或资金上限不够分；卖单数以上面的接口核对为准')
          // 复原：只留原来的绑定
          const keep = (before?.bindings ?? []).map((b) => ({ strategyKey: b.strategyKey, allocPct: b.allocPct, mode: b.mode }))
          await h.apiSend('PUT', `/api/sim/accounts/${acct.id}/bindings`, { bindings: keep })
        }
      }
      h.record('not-observed', '提交后委托表来源列是策略名', '脚本不提交委托；在临时实例上手工提交后看委托表')
    },
  },
  {
    id: 'V11', suite: 'v6',
    dims: ['A', 'D', 'H'],
    title: '看我跟踪了哪些策略、什么时候出提案',
    phase: 'any',
    pass: '“策略跟踪”分段每条绑定一行，有资金上限、方式、下次评估时间；“立即试算”周末也能出预览（不生成提案）；同一账户两条资金上限合计超过 100% 被拒并写明',
    async run(h) {
      const root = await v6Open(h, '#/portfolio?tab=follow', V6.bindings, '策略跟踪分段（W1b / W5）')
      if (!root) {
        await h.goto('#/portfolio')
        const y = await h.page.evaluate(() => { const el = document.querySelector('section[aria-label="模拟盘策略跟随"]'); return el ? Math.round(el.getBoundingClientRect().top + scrollY) : null })
        h.record('info', '现状：策略跟随面板位置', y == null ? '持仓页没有“模拟盘策略跟随”面板' : `在持仓页 y=${y}px`)
        return
      }
      await h.shot('follow')
      const rows = root.locator('[data-binding]')
      const n = await rows.count()
      const texts = (await rows.allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' '))
      h.record(n ? (texts.every((t) => /%/.test(t) && /下次评估/.test(t)) ? 'pass' : 'fail') : 'info', '每条绑定一行：资金上限、方式、下次评估时间', n ? texts.slice(0, 2).map((t) => `「${t.slice(0, 60)}」`).join('') : '还没有绑定（临时实例上先绑一条）')
      if (n) {
        const pv = rows.first().locator(action('preview')).first()
        if (await pv.isVisible().catch(() => false)) {
          await h.click(pv, '点“立即试算”')
          const preview = await h.find(V6.preview, { timeout: 8000 })
          h.record(preview ? 'pass' : 'fail', '“立即试算”出预览（不生成提案）', preview ? '有预览' : '没有 data-rebalance-preview')
          await h.shot('try-now', { keepScroll: true })
          if (preview) recordV6Gates(h, await h.check('立即试算预览', preview), '立即试算预览', { size: false })
          await h.page.keyboard.press('Escape')
        } else h.record('fail', '“立即试算”', '行里没有 data-action=preview')
      }
      if (!h.allowWrite) h.record('not-observed', '两条资金上限合计超过 100% 被拒（写入）', '只读模式不做；Go 测试覆盖，临时实例上用 UX_ALLOW_WRITE=1 复核')
      else {
        const acct = await busiestAccount(h)
        // 请求体是 { bindings: [...] }（和前端 api.putSimBindings 一致）；裸数组会因为格式不对被拒，不能算“按合计超限拒”。
        const res = acct ? await h.apiSend('PUT', `/api/sim/accounts/${acct.id}/bindings`, { bindings: [{ strategyKey: 'builtin:ma200', allocPct: 0.7, mode: 'track' }, { strategyKey: 'builtin:thermo-valuation', allocPct: 0.5, mode: 'track' }] }) : { status: 0, data: {} }
        const why = String(res.data?.error ?? '')
        h.record(res.status === 400 && /100\s*%|合计/.test(why) ? 'pass' : 'fail', '两条资金上限合计超过 100% 被拒并写明', `HTTP ${res.status}：${why.slice(0, 60)}`)
      }
      const result = await h.check('策略跟踪分段')
      recordV6Gates(h, result, '策略跟踪分段')
    },
  },
  {
    id: 'V12', suite: 'v6',
    dims: ['A', 'D', 'F'],
    title: '打开持仓页想知道现在怎样',
    phase: 'any',
    pass: '1440×900 不滚动看到总资产、总收益与超额、持仓表全部行（≤8 只时）、今日待办、快捷下单；持仓分段整页 ≤1100px；页内没有“策略跟随”“多因子调仓”“净值图”“归因”面板；持仓表有“来源”列',
    async run(h) {
      await h.goto('#/portfolio')
      await h.shot('first-screen')
      const tabs = await h.find(V6.portfolioTabs, { timeout: 2000 })
      const tabText = tabs ? (await tabs.innerText().catch(() => '')).replace(/\s+/g, ' ') : ''
      if (!tabs || !/策略跟踪/.test(tabText)) h.record('not-live', '四个分段：持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合（W5）', tabs ? `分段「${tabText}」` : '没有分段')
      else h.record(/持仓/.test(tabText) && /复盘/.test(tabText) ? 'pass' : 'fail', '四个分段', `「${tabText}」`)
      const first = await h.page.evaluate(() => {
        scrollTo(0, 0)
        const at = (sel) => { const el = document.querySelector(sel); if (!el) return null; const r = el.getBoundingClientRect(); return { top: Math.round(r.top), bottom: Math.round(r.bottom) } }
        return {
          vh: innerHeight,
          asset: at('[data-ux-block="asset-bar"]'),
          holdings: at('[data-ux-block="holdings"]'),
          todo: at('[data-ux-block="today-todo"]'),
          quick: at('main [data-ux-block="quick-order"]'),
          rows: document.querySelectorAll('[data-ux-block="holdings"] tbody tr').length,
        }
      })
      for (const [key, label, owner] of [['asset', '资产条（总资产、总收益与超额）', 'asset-bar'], ['todo', '今日待办', 'today-todo'], ['quick', '快捷下单', 'quick-order']]) {
        if (!first[key]) h.record('not-live', `首屏：${label}（W5）`, `没有 data-ux-block=${owner}`)
        else h.record(first[key].top < first.vh - 24 ? 'pass' : 'fail', `首屏：${label}`, `顶部 y=${first[key].top}`)
      }
      h.record(!first.holdings ? 'fail' : first.rows <= 8 ? (first.holdings.bottom <= first.vh ? 'pass' : 'fail') : 'info', '首屏：持仓表全部行（≤8 只时）', first.holdings ? `${first.rows} 行，表底 y=${first.holdings.bottom}（视口高 ${first.vh}）` : '没有 data-ux-block=holdings')
      const heads = await h.page.locator('[data-ux-block="holdings"] thead th').allInnerTexts().catch(() => [])
      h.record(heads.some((t) => /来源/.test(t)) ? 'pass' : 'fail', '持仓表有“来源”列', `表头：${heads.map((t) => t.trim()).join(' / ') || '无'}`)
      const result = await h.check('持仓页（持仓分段）')
      await h.shot('full', { fullPage: true })
      const panels = result.v6?.panels?.panels ?? []
      const bad = panels.filter((p) => /策略跟随|多因子|净值|归因/.test(p.label))
      h.record(bad.length ? 'fail' : 'pass', '页内没有“策略跟随”“多因子调仓”“净值图”“归因”面板', bad.length ? bad.map((p) => `「${p.label}」@${p.top}`).join('、') : '没有')
      recordV6Gates(h, result, '持仓页（持仓分段）')
      recordV5Carry(h, result, '持仓页（持仓分段）')
      h.record('info', '基线对照（v5 现状，审计）', `审计 ${V6_BASELINE.portfolioPanels} 个面板、${V6_BASELINE.portfolioHeight}px；本次 ${result.v6?.panels?.count ?? '—'} 个、${result.v6?.size?.height ?? '—'}px`)
    },
  },
  {
    id: 'V13', suite: 'v6',
    dims: ['A', 'B', 'F'],
    title: '复盘一段时间的操作',
    phase: 'any',
    pass: '“复盘”分段从上到下：净值与超额、复盘医生一句话、归因、交易记录、行为统计；交易记录每行有来源（手工 / 调仓 / 策略名）；归因图纵轴是名称 + 代码',
    async run(h) {
      const root = await v6Open(h, '#/portfolio?tab=review', ['[data-ux-block="review-curve"]'], '复盘分段（W5）')
      if (!root) {
        await h.goto('#/portfolio')
        const order = await h.page.evaluate(() => {
          const find = (re) => {
            // 只看面板名（aria-label 或面板头的标题），账户条里的“AI 复盘医生”按钮不算
            const el = Array.from(document.querySelectorAll('main section, main .panel')).find((s) => re.test(`${s.getAttribute('aria-label') || ''} ${s.querySelector('.panel-head strong, h2, h3')?.textContent || ''}`))
            return el ? Math.round(el.getBoundingClientRect().top + scrollY) : null
          }
          return { 净值: find(/净值/), 复盘医生: find(/复盘医生/), 归因: find(/归因/), 交易记录: find(/交易明细|委托/), 行为统计: find(/行为复盘/) }
        })
        h.record('info', '现状：复盘相关区块在持仓页的位置', Object.entries(order).map(([k, y]) => `${k} y=${y ?? '无'}`).join('、'))
        return
      }
      await h.shot('review')
      const keys = ['review-curve', 'review-doctor', 'review-attribution', 'review-orders', 'review-journal']
      const tops = await h.page.evaluate((ks) => ks.map((k) => { const el = document.querySelector(`[data-ux-block="${k}"]`); return el ? Math.round(el.getBoundingClientRect().top + scrollY) : null }), keys)
      const present = tops.map((y, i) => ({ k: keys[i], y })).filter((x) => x.y != null)
      const sorted = present.every((x, i) => i === 0 || present[i - 1].y < x.y)
      h.record(present.length >= 4 && sorted ? 'pass' : 'fail', '从上到下：净值与超额 → 复盘医生 → 归因 → 交易记录 → 行为统计', present.map((x) => `${x.k}@${x.y}`).join('、'))
      const src = await h.page.locator('[data-ux-block="review-orders"] tbody tr').evaluateAll((trs) => trs.slice(0, 20).map((tr) => tr.innerText.replace(/\s+/g, ' ')))
      h.record(src.length ? (src.every((t) => /手工|调仓|策略/.test(t)) ? 'pass' : 'fail') : 'info', '交易记录每行有来源', src.length ? `${src.length} 行` : '没有委托')
      const result = await h.check('复盘分段')
      const canvas = result.v5?.nameCode?.canvas ?? []
      h.record(canvas.length ? 'fail' : 'pass', '归因图纵轴是名称 + 代码', canvas.length ? canvas.map((c) => c.codes.join('、')).join('；') : `${result.v5?.nameCode?.charts ?? 0} 张图没有只写代码的坐标轴`)
      recordV6Gates(h, result, '复盘分段')
    },
  },
  {
    id: 'V14', suite: 'v6',
    dims: ['A', 'D', 'H'],
    title: '按目标组合调仓（有组合之外的持仓）；旧书签与 ⌘K',
    phase: 'any',
    pass: '预览里“目标之外的持仓”单独成块，默认不卖；不勾选时清单里没有它们的卖单，勾选后按钮写明“含卖出 N 只”；4 个旧书签打开到对的页面；⌘K 输入“策略库”“信号表现”“战绩”第一条是对应页面',
    async run(h) {
      const acct = await busiestAccount(h)
      const plans = await h.apiJSON('/api/portfolios')
      const list = Array.isArray(plans) ? plans : plans?.items ?? []
      if (!acct || !list.length) h.record('not-observed', '目标组合调仓预览', !acct ? '没有模拟账户' : '没有目标组合（临时实例上先建一个只含 510300 的组合）')
      else {
        const res = await h.apiSend('POST', `/api/sim/accounts/${acct.id}/rebalance`, { portfolioId: list[0].id, useThermometer: false })
        if (res.status !== 200) h.record('fail', '目标组合调仓预览（接口）', `HTTP ${res.status}：${String(res.data?.error ?? '').slice(0, 60)}`)
        else {
          const s = outOfScopeSells(res.data)
          const oot = res.data.outOfTarget
          h.record(Array.isArray(oot) ? 'info' : 'not-live', '返回 outOfTarget（W1a）', Array.isArray(oot) ? `${oot.length} 只` : '接口还没有 outOfTarget')
          h.record(s.outside.length ? 'fail' : 'pass', '不勾选时没有目标之外的卖单', `卖单 ${s.sells} 笔，其中目标之外 ${s.outside.length} 笔`)
        }
      }
      // 旧书签（W7 加跳转）
      const bookmarks = [
        ['#/strategy/backtest?workbench=custom', /^#\/strategy\/new\?kind=rule/],
        ['#/strategy/backtest?workbench=lab', /^#\/strategy\/tools\?tool=lab/],
        ['#/research/combo', /^#\/strategy\/tools\?tool=combo/],
        ['#/portfolio/sim', /^#\/portfolio(?:$|\?)/],
      ]
      for (const [from, want] of bookmarks) {
        const landed = await h.goto(from)
        h.record(want.test(landed) ? 'pass' : 'not-live', `旧书签 ${from}`, `落在 ${landed}`)
      }
      await h.goto('#/today')
      for (const [query, want] of [['策略库', /策略库/], ['信号表现', /信号表现/], ['战绩', /信号表现/]]) {
        const options = await paletteTop(h, query)
        if (!options) { h.record('fail', `⌘K「${query}」`, '命令面板没打开'); continue }
        const top = options[0] ?? ''
        // W7 之前⌘K 里还没有这两页：第一条是旧页名，或者是没有匹配时的“问 AI”兜底行。空结果不算“未上线”。
        const before = /信号战绩|策略回测|问\s*AI|配置 AI 模型/.test(top)
        h.record(want.test(top) ? 'pass' : before ? 'not-live' : 'fail', `⌘K「${query}」第一条是对应页面`, `第一条「${top.slice(0, 40) || '没有结果'}」`)
      }
    },
  },
]
