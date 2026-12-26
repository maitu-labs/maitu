// v6-W4b：一句话建策略页（方案 6.3）的纯逻辑：句式芯片、版本、改动说明、来源、文案。页面组件只负责渲染和请求。
import type {
  CustomRule, CustomSpec, RotationSpec, StrategyCheckResult, StrategyDraftResp, StrategyDraftSaveBody,
} from '../../../api/types'
import type { DraftCurve } from './DraftChart'
import { describeDrawdown } from '../drawdown.ts'

/** 句式芯片（方案 4.7；W4a 的规则解析器有测试保证每一句都能完整识别）。方括号处可改。 */
export const DRAFT_CHIPS = [
  '【沪深300】站上【120】日均线买入，跌破卖出',
  '大盘温度低于【30】买入，高于【70】卖出',
  '【20】日均线上穿【60】日均线买入，下穿卖出，止损【8】%',
  '估值分位低于【30】买入，高于【70】卖出',
  'RSI14 低于【30】买入，高于【70】卖出，移动止盈【10】%',
  '从【510300、510500、159915、518880】里每月持有近【60】日涨幅最高的【1】只',
] as const

/** 规则片改动后多久再回测（方案 8.3 风险：自动重算太频繁）。 */
export const EDIT_DEBOUNCE_MS = 600
/** 版本表最多保留本次会话的几个版本（方案 6.3）。 */
export const MAX_VERSIONS = 8
export const MAX_TEXT = 500
export const MAX_NAME = 40

export type DraftKind = 'rule' | 'rotation'
export type DraftSpec = CustomSpec | RotationSpec
/** 这一版从哪来：规则解析、模型（或命中缓存）、手动改规则片。 */
export type DraftVia = 'rules' | 'model' | 'cache' | 'edit'
export type VersionStage = 'incomplete' | 'running' | 'checking' | 'done' | 'error'

export type DraftVersion = {
  id: number
  /** 本条草稿里的版本号（v1、v2…），创建时定下，丢掉最早的版本后也不变。 */
  seq: number
  baseId?: number
  baseSeq?: number
  generatedAt?: string
  dataTo?: string
  curve?: DraftCurve
  kind: DraftKind
  spec: DraftSpec
  summary: string
  via: DraftVia
  /** 这一条链上有没有走过模型（复制、手改之后仍算 AI 来源，方案 4.7）。 */
  ai: boolean
  model?: string
  /** 改了什么（第一版写“生成”）。 */
  change: string
  stage: VersionStage
  check?: StrategyCheckResult
  error?: string
  /** 生成这一版时接口返回的提示（没识别的片段、退回原因、AI 说明……）；手改出来的版本没有。 */
  resp?: StrategyDraftResp
  /** v6.1 P2-2：服务端给的默认名称（生成时取接口的 name，手改的版本取体检返回的 name）。 */
  name?: string
}

export const isRotation = (spec: DraftSpec): spec is RotationSpec => Array.isArray((spec as RotationSpec).universe)

/** 当前版本该显示哪种解析方式：手改的版本跟着它的来源走。 */
export function versionVia(v: DraftVersion | undefined): DraftVia | null {
  if (!v) return null
  if (v.via === 'edit') return v.ai ? 'model' : 'rules'
  return v.via
}

/** 页头的解析方式：只写“本地规则解析”或“模型：名称”，不混别的字（评审脚本按“模型 / AI”判断走没走模型）。 */
export function modeText(via: DraftVia | null, model: string | undefined, configured: boolean, configuredModel?: string): string {
  if (via === 'model' || via === 'cache') return `模型：${model || configuredModel || '已配置'}`
  if (via === 'rules') return '本地规则解析'
  return configured ? `模型：${configuredModel || '已配置'}` : '本地规则解析'
}

export const CHECK_STATUS_TEXT: Record<string, string> = { pass: '通过', caution: '谨慎', fail: '未通过', unsupported: '不做体检', none: '未体检' }

export const pct = (v: number | null | undefined, digits = 1) => (v == null || !Number.isFinite(v) ? '—' : `${(v * 100).toFixed(digits)}%`)
const signedPP = (v: number) => `${v > 0 ? '+' : ''}${(v * 100).toFixed(1)}pp`

/** 版本表一行的数字（取自体检返回的回测摘要，一次计算、前端不另算）。 */
export function versionCells(v: DraftVersion) {
  const bt = v.check?.backtest
  if (!bt) return null
  return {
    cagr: pct(bt.cagr),
    oos: bt.oosCagr == null ? '—' : pct(bt.oosCagr),
    maxDD: pct(bt.maxDD),
    trades: `${bt.trades} ${bt.unit || '轮'}`,
    check: CHECK_STATUS_TEXT[v.check?.status ?? 'none'] ?? '未体检',
  }
}

/** 结论条：全区间年化与基准、样本外、最大回撤、交易次数。超额用原始小数相减，不拿四舍五入后的字符串算。 */
export function conclusionParts(check: StrategyCheckResult | undefined) {
  const bt = check?.backtest
  if (!bt) return null
  // 超额用显示出来的两个一位小数相减，免得“5.7% 对 4.2%，多 1.4”这种对不上的 0.1。
  const shownDiff = bt.cagr == null || bt.benchCagr == null ? null : (Math.round(bt.cagr * 1000) - Math.round(bt.benchCagr * 1000)) / 10
  const excess = shownDiff == null ? null : shownDiff / 100
  return {
    range: `${bt.from} ~ ${bt.to}`,
    cagr: pct(bt.cagr),
    bench: pct(bt.benchCagr),
    excess: excess == null ? '—' : signedPP(excess),
    /** 超额的绝对值（个百分点，一位小数），配合 beat 写“多 / 少 x 个百分点”。 */
    excessPP: shownDiff == null ? null : Math.abs(shownDiff).toFixed(1),
    beat: excess != null && excess >= 0,
    oos: bt.oosCagr == null || bt.oosBenchCagr == null ? null : { cagr: pct(bt.oosCagr), bench: pct(bt.oosBenchCagr), split: bt.split },
    maxDD: pct(bt.maxDD),
    benchMaxDD: pct(bt.benchMaxDD),
    trades: `${bt.trades} ${bt.unit || '轮'}`,
  }
}

const OP_TEXT: Record<string, string> = { gt: '>', gte: '≥', lt: '<', lte: '≤', cross_up: '上穿', cross_down: '下穿' }
const TYPE_TEXT: Record<string, string> = {
  ma_cross: '均线交叉', price_ma: '收盘价与均线', rsi: 'RSI', macd: 'MACD', boll: '布林带', roc: '涨跌幅', bias: '乖离率', kdj: 'KDJ',
  breakout: '通道突破', vol_ratio: '量比', atr_pct: 'ATR 波动', thermo: '大盘温度', valuation: '估值分位', pe: 'PE', pb: 'PB',
  roe: 'ROE', div_yield: '股息率', profit_yoy: '净利润同比', debt_ratio: '资产负债率',
}

/** 一条规则的短写（改动说明用）。 */
export function ruleShort(r: CustomRule): string {
  if (r.type === 'drawdown') return describeDrawdown(r)
  const name = TYPE_TEXT[r.type] ?? r.type
  const op = OP_TEXT[r.op] ?? r.op
  if (r.type === 'ma_cross') return `${r.param1 ?? 20} 日线${op} ${r.param2 ?? 60} 日线`
  if (r.type === 'price_ma') return `收盘价${op} ${r.param1 ?? 200} 日线`
  if (r.type === 'macd') return `MACD ${op}`
  const period = r.param1 ? `${r.param1}` : ''
  return `${name}${period} ${op} ${r.value ?? 0}`
}

const num = (v: number | undefined) => (v == null ? 0 : v)
const pctText = (v: number | undefined) => `${num(v)}%`
const shareText = (v: number | undefined) => `${Math.round(num(v) * 100)}%`

/** 两版之间改了什么（前端按差异生成，例如“止损 8% → 10%”）；没有变化返回空数组。 */
export function specDiff(prev: DraftSpec, next: DraftSpec): string[] {
  if (isRotation(prev) !== isRotation(next)) return [isRotation(next) ? '改成轮动' : '改成条件择时']
  const out: string[] = []
  const field = (label: string, a: string, b: string) => { if (a !== b) out.push(`${label} ${a} → ${b}`) }
  if (isRotation(prev) && isRotation(next)) {
    field('标的池', prev.universe.join('、'), next.universe.join('、'))
    field('回看', `${prev.lookback} 日`, `${next.lookback} 日`)
    field('排名指标', prev.factor, next.factor)
    field('调仓', prev.frequency === 'days' ? `每 ${prev.every} 日` : prev.frequency, next.frequency === 'days' ? `每 ${next.every} 日` : next.frequency)
    field('持有', `${prev.top} 只`, `${next.top} 只`)
    field('权重', prev.weighting, next.weighting)
    field('避险', prev.filter === 'ma' ? `均线 ${prev.filterMA}` : prev.filter, next.filter === 'ma' ? `均线 ${next.filterMA}` : next.filter)
    return out
  }
  const a = prev as CustomSpec, b = next as CustomSpec
  field('标的', a.target.name || a.target.code, b.target.name || b.target.code)
  const rules = (label: string, x: CustomRule[], y: CustomRule[], lx: string, ly: string) => {
    const sx = x.map(ruleShort).join(lx === 'or' ? ' 或 ' : ' 且 ') || '无'
    const sy = y.map(ruleShort).join(ly === 'or' ? ' 或 ' : ' 且 ') || '无'
    if (sx !== sy) out.push(`${label} ${sx} → ${sy}`)
  }
  rules('买入', a.buyRules, b.buyRules, a.buyLogic, b.buyLogic)
  rules('卖出', a.sellRules, b.sellRules, a.sellLogic, b.sellLogic)
  field('止损', pctText(a.stopLossPct), pctText(b.stopLossPct))
  field('止盈', pctText(a.takeProfitPct), pctText(b.takeProfitPct))
  field('移动止盈', pctText(a.trailingPct), pctText(b.trailingPct))
  field('最大仓位', shareText(a.positionPct || 1), shareText(b.positionPct || 1))
  field('每次加仓', shareText(a.buyStepPct), shareText(b.buyStepPct))
  field('每次减仓', shareText(a.sellStepPct), shareText(b.sellStepPct))
  field('冷却', `${num(a.cooldownDays)} 日`, `${num(b.cooldownDays)} 日`)
  field('逢跌补仓', pctText(a.addDropPct), pctText(b.addDropPct))
  return out
}

/** 改动说明的展示文字：最多列 2 处，其余写“等 n 处”。 */
export function changeText(diff: string[]): string {
  if (!diff.length) return '没有改动'
  return diff.length <= 2 ? diff.join('；') : `${diff.slice(0, 2).join('；')} 等 ${diff.length} 处`
}

/** 新加一版：超过上限时丢掉最早的。 */
/** 下一个版本号：本条草稿里已有的最大版本号加 1。 */
export function nextSeq(list: DraftVersion[]): number {
  return list.reduce((m, v) => Math.max(m, v.seq), 0) + 1
}

export function pushVersion(list: DraftVersion[], v: DraftVersion): DraftVersion[] {
  const next = [...list, v]
  return next.length > MAX_VERSIONS ? next.slice(next.length - MAX_VERSIONS) : next
}

/** 从生成接口的返回建一版。base 是修改时的上一版（没有则为第一版）。 */
export function versionFromDraft(id: number, resp: StrategyDraftResp, base: DraftVersion | null, seq = 1): DraftVersion {
  const viaModel = resp.via === 'model' || resp.via === 'cache'
  return {
    id, seq, kind: resp.kind, spec: resp.spec, summary: resp.summary, via: resp.via,
    baseId: base?.id, baseSeq: base?.seq, generatedAt: resp.generatedAt, dataTo: resp.dataTo,
    ai: viaModel || !!base?.ai, model: viaModel ? resp.model : base?.model,
    change: base ? changeText(specDiff(base.spec, resp.spec)) : '生成',
    stage: resp.complete ? 'running' : 'incomplete',
    resp,
    name: resp.name || undefined,
  }
}

export function versionFromEdit(id: number, seq: number, base: DraftVersion, spec: DraftSpec, diff = specDiff(base.spec, spec)): DraftVersion {
  return {
    id, seq, baseId: base.id, baseSeq: base.seq, generatedAt: base.generatedAt, dataTo: base.dataTo,
    kind: base.kind, spec, summary: base.summary, via: 'edit', ai: base.ai, model: base.model,
    change: changeText(diff), stage: 'running', name: defaultDraftName(base),
  }
}

/**
 * v6.1 P2-2：默认名称只读服务端给的（“标的 + 主要条件”，不超过 14 个字）：体检返回的优先（手改规则片后跟着新规则走），
 * 其次是生成时的；都没有时退回“我的策略”。前端不再从白话说明截断。
 */
export function defaultDraftName(v: DraftVersion | undefined): string {
  if (!v) return ''
  return v.check?.name || v.name || '我的策略'
}

/** 服务端没给白话时按原因兜底（服务端目前总会给，这里只防旧版本或字段缺失）。 */
export const UNSUPPORTED_FALLBACK: Record<string, string> = {
  no_strategy: '这句话里没有可以回测的买卖规则。',
  multi_target: '暂不支持在多个标的之间切换：一条策略只买卖一个标的。',
}

export type DraftUnsupported = {
  text: string
  note: string
  /** 本地规则解析已经认出的部分（服务端白话）；没有时为空串。 */
  recognized: string
  /** 没认出的片段（有 recognized 时才给，凑成“已识别 / 没识别”两行）。 */
  ignored: string[]
}

/**
 * v6.1 P2-1：模型判定这句话转不成规则时，页面要显示的内容（服务端给的白话 + 模型的 AI 说明）；不是这种情况返回 null。
 * 这时不建版本、不画规则片、不回测；“再改一句”时保留当前版本。
 * v6.1 P2b：本地认出了一部分时一并给出，页面分“已识别 / 没识别”两行。
 */
export function draftUnsupported(resp: StrategyDraftResp | null | undefined): DraftUnsupported | null {
  if (!resp?.unsupported) return null
  const recognized = (resp.recognized ?? '').trim()
  return {
    text: resp.unsupportedText || UNSUPPORTED_FALLBACK[resp.unsupported] || UNSUPPORTED_FALLBACK.no_strategy,
    note: resp.note ?? '',
    recognized,
    ignored: recognized ? (resp.ignored ?? []).map((ig) => ig.text).filter(Boolean) : [],
  }
}

/** 保存请求：走过模型的标 AI 来源（origin 记下原话、模型名、生成日、数据截止日）；纯规则解析的不带 type，来源是“我的”。 */
export function saveBody(v: DraftVersion, name: string, text: string): StrategyDraftSaveBody {
  const origin: StrategyDraftSaveBody['origin'] = { text: [...text].slice(0, MAX_TEXT).join(''), generatedAt: v.generatedAt, dataTo: v.dataTo }
  if (v.ai) Object.assign(origin, { type: 'ai' as const, model: v.model })
  return { kind: v.kind, name: [...name.trim()].slice(0, MAX_NAME).join(''), spec: v.spec, origin }
}

/** 页面忙碌时的状态字（评审脚本靠“生成中 / 计算中 / 体检中”判断有没有算完，静态文案里不要出现这几个词）。 */
export function busyText(busy: 'generating' | 'refining' | null, current: DraftVersion | undefined, editPending: boolean): string {
  if (busy === 'generating') return '生成中…'
  if (busy === 'refining') return '生成中…（在当前版本上修改）'
  if (editPending || current?.stage === 'running') return '计算中…'
  if (current?.stage === 'checking') return '体检中…'
  return ''
}

/**
 * 读路由里的 text / kind / base（#/strategy/new?text=…&kind=rule|rotation&base=<key>）。
 * v6-W7：base 是编辑页“用一句话修改”带来的策略 key：以这条策略为 v1，在它上面再改一句。
 */
export function parseDraftQuery(query: string): { text: string; kind: DraftKind | null; base: string } {
  const q = new URLSearchParams(query)
  const kind = q.get('kind')
  return { text: (q.get('text') ?? '').slice(0, MAX_TEXT), kind: kind === 'rule' || kind === 'rotation' ? kind : null, base: (q.get('base') ?? '').trim().slice(0, 80) }
}

/**
 * v6-W7：“用一句话修改”载入后的保存状态。能改的（我的、AI）记下它的 key，v1 视为已保存，之后再存是给它加一版；
 * 内置的不记 key（保存成新策略）。savedAI 取这条策略自己的来源：AI 策略上再改一句（不管走没走模型）仍写回原来那条，
 * 不会多出一条副本；我的策略上走了模型的那一版由 saveRequest 另存为 AI 策略。
 */
export function baseSaveState(key: string, item: { editable: boolean; source: string }, v1: Pick<DraftVersion, 'seq'>): { savedKey: string | null; savedSeq: number | null; savedAI: boolean } {
  return item.editable ? { savedKey: key, savedSeq: v1.seq, savedAI: item.source === 'ai' } : { savedKey: null, savedSeq: null, savedAI: false }
}

/**
 * v6-W7：“用一句话修改”的起点（v1）：库里这条策略的当前版本，直接回测、体检；之后“再改一句”都在它上面改。
 * 来历链沿用这条策略：AI 来源的（含它的副本）仍算 AI（方案 4.7）。只有条件择时和轮动能这样改，其余返回 null。
 */
export function versionFromStrategy(id: number, item: { kind: string; spec?: unknown; summary: string; source: string; origin?: { model?: string; generatedAt?: string; dataTo?: string } | null }): DraftVersion | null {
  if ((item.kind !== 'rule' && item.kind !== 'rotation') || !item.spec || typeof item.spec !== 'object') return null
  if ((item.spec as { plugin?: string }).plugin) return null
  return {
    id, seq: 1, kind: item.kind, spec: item.spec as DraftSpec, summary: item.summary, via: 'edit', ai: item.source === 'ai', model: item.origin?.model,
    generatedAt: item.origin?.generatedAt, dataTo: item.origin?.dataTo,
    change: '已保存的版本', stage: 'running',
  }
}

/**
 * 保存请求：本条草稿第一次保存用 POST 新建，记下 key；之后再存同一条草稿用 PUT 到同一个 key，
 * 带新 spec、名称和这一版的“改了什么”作 note（W2 会在 spec 变了时留一版 strategy_version）。重新“生成”才算新草稿、清掉 key。
 */
export function saveRequest(v: DraftVersion, name: string, text: string, savedKey: string | null, savedAI = false):
  | { method: 'POST'; body: StrategyDraftSaveBody }
  | { method: 'PUT'; key: string; body: { name: string; spec: DraftSpec; note: string } } {
  const body = saveBody(v, name, text)
  if (!savedKey) return { method: 'POST', body }
  // v6-W7（方案 4.7、C3）：这一版走过模型、库里那条却不是 AI 来源时（例如“用一句话修改”一条我的策略），不能 PUT 进去——
  // PUT 不改来源，模型写的规则会挂在“我的”下面、绕过“AI 来源不能自动模拟”。改为新建一条 AI 来源的策略。
  if (v.ai && !savedAI) return { method: 'POST', body }
  return { method: 'PUT', key: savedKey, body: { name: body.name, spec: v.spec, note: `v${v.seq}：${v.change}`.slice(0, 200) } }
}

/** 保存按钮的文字：没存过“保存到策略库”；这一版已存“已保存到策略库”；存过别的版本“保存为新一版”。 */
export function saveLabel(savedKey: string | null, savedSeq: number | null, current: DraftVersion | undefined, savedAI = true): string {
  if (!savedKey) return '保存到策略库'
  // 走过模型的一版不能存进非 AI 来源的那条（saveRequest 会新建），按钮照实写。
  if (current?.ai && !savedAI && savedSeq !== current.seq) return '另存为一条 AI 策略'
  return current && savedSeq === current.seq ? '已保存到策略库' : '保存为新一版'
}

/** 解析不了（规则一条都没有）时规则编辑器默认折叠。 */
export function editorCollapsed(v: DraftVersion | undefined): boolean {
  if (!v || v.stage !== 'incomplete' || isRotation(v.spec)) return false
  const spec = v.spec as CustomSpec
  return spec.buyRules.length === 0 && spec.sellRules.length === 0
}

/** v7-W5：挑刺建议最多几条、每条最长多少字（服务端提示词要求最多 3 条、每条不超过 40 字，这里留余量）。 */
export const REVIEW_SUGGESTIONS_MAX = 3
export const REVIEW_SUGGESTION_MAX_CHARS = 80

/**
 * v7-W5：从 AI 挑刺回复里取“修改建议”一节的条目，每条做成一个“按这条改”按钮（等于把这句话填进“再改一句”并提交）。
 * 回复是不可信文本：只取这一节以“- ”“* ”“1. ”开头的行，去掉 Markdown 记号，纯文本显示；“暂无”、空行、过长的丢掉，最多 3 条。
 * 交给“再改一句”后仍走草稿接口（规则解析 → 模型 → 服务端校验），这里不解析数字也不改规则。
 */
export function reviewSuggestions(markdown: string): string[] {
  const lines = String(markdown ?? '').split(/\r?\n/)
  const start = lines.findIndex((l) => /^\s*#{1,6}\s*修改建议/.test(l))
  if (start < 0) return []
  const out: string[] = []
  for (const line of lines.slice(start + 1)) {
    if (/^\s*#{1,6}\s/.test(line)) break
    const m = line.match(/^\s*(?:[-*•]|\d+[.、)])\s+(.*)$/)
    if (!m) continue
    const text = m[1].replace(/\*\*|__|`/g, '').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\s+/g, ' ').trim().replace(/[。；;]+$/, '')
    if (!text || /^暂无/.test(text) || [...text].length > REVIEW_SUGGESTION_MAX_CHARS) continue
    if (!out.includes(text)) out.push(text)
    if (out.length >= REVIEW_SUGGESTIONS_MAX) break
  }
  return out
}
