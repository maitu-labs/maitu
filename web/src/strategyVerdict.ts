// v11-P1：一条策略或方案值不值得跟的结论（可以跟 / 只供参考 / 不建议 / 暂无结论）。规则只写在这一个文件里，页面上点结论看到的也是它。
// judgeBacktest 只认一组中性的字段，策略库、首页仓位依据、选股方案共用；strategyVerdict 把 GET /api/strategies 的一条策略换成这组字段。
// 只用接口已有的字段，缺的写“缺”，不估、不调用 AI。
// 规则偏保守：“可以跟”要每一条都满足，缺数据也算不满足。
// 本文件能被 node --test 直接导入（只用可擦除的类型语法）。
import type { StrategyCheckSummary, StrategyItem, StrategyPendingInfo } from './api/types'

export type VerdictLevel = 'follow' | 'reference' | 'avoid' | 'none'
/** 一条判断：ok 满足 / no 不满足 / missing 缺数据，判断不了（按不满足算）。 */
export type VerdictCheck = { id: string; label: string; state: 'ok' | 'no' | 'missing'; detail: string }
/** gap 是“差在哪”的短说法，策略库顶上汇总用；可以跟和暂无结论时为空。 */
export type Verdict = { level: VerdictLevel; label: string; text: string; gap: string; checks: VerdictCheck[] }

export const VERDICT_LABEL: Record<VerdictLevel, string> = { follow: '可以跟', reference: '只供参考', avoid: '不建议', none: '暂无结论' }
export const VERDICT_RANK: Record<VerdictLevel, number> = { follow: 0, reference: 1, none: 2, avoid: 3 }

/** 年化差不到 0.1 个百分点算“差不多”，和回测页的结论同一个界线（backtestConclusion.ts）。 */
export const TIE = 0.001
/** 少赚但稳很多：年化最多低 0.5 个百分点，而且最大回撤至少小三分之一，归“只供参考”。 */
export const STEADY_MAX_LAG = 0.005
export const STEADY_DD_CUT = 1 / 3
/** 回测至少 5 年、样本外至少 2 年，更短的只经历过一种行情。 */
export const MIN_YEARS = 5
export const MIN_OOS_YEARS = 2
/** 调仓至少 10 次，更少的结果多半是碰巧。 */
export const MIN_TRADES = 10

/** 点结论看到的规则，和下面的判断逐条对应。 */
export const VERDICT_RULES: readonly { level: VerdictLevel; text: string }[] = [
  { level: 'follow', text: `全部满足才写：全程年化比基准高；全程和样本外都赚钱；样本外不输基准；最大回撤不比基准大；调仓满 ${MIN_TRADES} 次；回测满 ${MIN_YEARS} 年、样本外满 ${MIN_OOS_YEARS} 年；体检全部通过；上线满 30 次后没有跑输；AI 生成的还要上线跑赢。缺数据也算不满足。` },
  { level: 'reference', text: '全程没有跑输基准，但有一条不满足或缺数据；或者年化只比基准低 0.5 个百分点以内，而最大回撤至少小三分之一。' },
  { level: 'avoid', text: '全程年化比基准低，也没有稳到上面那种程度。' },
  { level: 'none', text: '回测或体检还没算出来。' },
]
export const VERDICT_CAVEAT = '结论只看历史回测和上线记录，过去表现好不代表以后也好。'

const DAY_MS = 24 * 60 * 60 * 1000
const EPS = 1e-9

function finite(x: number | null | undefined): x is number {
  return x != null && Number.isFinite(x)
}
/** 去掉浮点尾差：0.050 − 0.049 按 0.001 算，正好踩在界线上时不受尾差影响。 */
function minus(a: number, b: number): number {
  return Math.round((a - b) * 1e9) / 1e9
}
function pct(x: number): string {
  const s = Math.abs(x * 100).toFixed(1)
  return Number(s) === 0 ? '0.0%' : `${x > 0 ? '+' : '−'}${s}%`
}
function points(x: number): string {
  return `${Math.abs(x * 100).toFixed(1)} 个百分点`
}
/** 拼接两段文字：汉字和数字、字母相邻时中间空一格。 */
function join(a: string, b: string): string {
  const mixed = (/[A-Za-z0-9]$/.test(a) && /^\p{Script=Han}/u.test(b)) || (/\p{Script=Han}$/u.test(a) && /^[A-Za-z0-9]/.test(b))
  return mixed ? `${a} ${b}` : a + b
}
function yearsBetween(from: string | undefined, to: string | undefined): number | null {
  const a = Date.parse(`${(from ?? '').slice(0, 10)}T00:00:00Z`)
  const b = Date.parse(`${(to ?? '').slice(0, 10)}T00:00:00Z`)
  return Number.isFinite(a) && Number.isFinite(b) && b >= a ? (b - a) / DAY_MS / 365.25 : null
}

/** 基准的白话：一直拿着沪深300 / 平均拿着池子里的几只。认不出的原样写。 */
export function benchText(item: Pick<StrategyItem, 'backtest' | 'target'>): string {
  const b = (item.backtest?.benchmark ?? '').trim()
  if (b === '标的买入持有') return join('一直拿着', item.target?.name || '标的')
  if (b === '标的池等权买入持有') return '平均拿着池子里的几只'
  const hold = /^(.+?)\s*买入持有$/.exec(b)
  if (hold) return join('一直拿着', hold[1])
  return b || '基准'
}

const CHECK_PLAIN: Record<string, string> = {
  trades: '交易次数太少', oos: '样本外不够好', perturb: '参数稍微一改结果就变差', cost: '交易成本高一点就跑不赢', sanity: '规则设置有不合常理的地方',
}

/** 判断要用的字段。比率都是小数；没有的留空，会按“缺数据”处理，不要填 0。 */
export type VerdictInput = {
  cagr: number
  benchCagr: number
  /** 基准的白话，例如“一直拿着沪深300”。 */
  bench: string
  from?: string
  to?: string
  /** 样本外从哪天开始。 */
  split?: string
  oosCagr?: number | null
  oosBenchCagr?: number | null
  maxDD?: number | null
  benchMaxDD?: number | null
  trades?: number | null
  check?: StrategyCheckSummary
  /** 体检正在后台算：先不给结论。 */
  checkPending?: boolean
  live?: { matured?: number; minSamples?: number; verdict?: string } | null
  /** AI 看着这段历史写的规则。 */
  ai?: boolean
}

export type VerdictFacts = Pick<StrategyItem, 'kind' | 'source' | 'target' | 'backtest' | 'check' | 'live' | 'pending'> & StrategyPendingInfo

function make(level: VerdictLevel, text: string, gap: string, checks: VerdictCheck[]): Verdict {
  return { level, label: VERDICT_LABEL[level], text, gap, checks }
}

/** 策略库里一条策略的结论。 */
export function strategyVerdict(item: VerdictFacts): Verdict {
  const bt = item.backtest
  if (!bt) return make('none', item.pending ? (item.pendingNote || '回测正在后台计算') : '还没有回测', '', [])
  if (!bt.available) return make('none', bt.reason || '历史数据补齐后可回测', '', [])
  if (!finite(bt.cagr) || !finite(bt.benchCagr)) return make('none', '回测缺年化或基准年化', '', [])

  // 体检和回测摘要要出自同一个数据日期，否则两边的数字不能放在一起比。
  const raw = item.check
  const check = raw?.status && raw.status !== 'none' && (!raw.dataTo || !bt.dataTo || raw.dataTo === bt.dataTo) ? raw : null
  return judgeBacktest({
    cagr: bt.cagr, benchCagr: bt.benchCagr, bench: benchText(item), from: bt.from, to: bt.to, split: bt.split || check?.backtest?.split,
    oosCagr: bt.oosCagr ?? check?.backtest?.oosCagr, oosBenchCagr: bt.oosBenchCagr ?? check?.backtest?.oosBenchCagr,
    maxDD: bt.maxDD, benchMaxDD: check?.backtest?.benchMaxDD, trades: bt.trades, check,
    // 多因子的体检要在后台再跑两次回测：排队期间先不给结论，算完再说。
    checkPending: !check && item.kind === 'multifactor' && !!item.pending, live: item.live, ai: item.source === 'ai',
  })
}

/** 按一次回测（加体检、上线）下结论。纯函数：同样的输入永远得到同样的结论。 */
export function judgeBacktest(bt: VerdictInput): Verdict {
  const { bench, split, live } = bt
  const check = bt.check ?? null
  const waiting = !check && !!bt.checkPending
  const diff = minus(bt.cagr, bt.benchCagr)
  const oos = bt.oosCagr
  const oosBench = bt.oosBenchCagr
  const since = split ? `${split.slice(0, 4)} 年以来` : '样本外'
  const dd = finite(bt.maxDD) ? Math.abs(bt.maxDD) : null
  const benchDD = finite(bt.benchMaxDD) ? Math.abs(bt.benchMaxDD) : null

  const checks: VerdictCheck[] = []
  /** 不满足的理由。结论只写最要紧的一条：rank 越小越要紧。 */
  const gaps: { rank: number; text: string; gap: string }[] = []
  const add = (id: string, label: string, state: VerdictCheck['state'], detail: string, gap?: { rank: number; text: string; gap: string }) => {
    checks.push({ id, label, state, detail })
    if (state !== 'ok' && gap) gaps.push(gap)
  }

  add('full', '全程年化比基准高', diff >= TIE ? 'ok' : 'no', `策略 ${pct(bt.cagr)}，基准 ${pct(bt.benchCagr)}（${bench}）`)

  const lost = bt.cagr <= 0
  if (!finite(oos)) add('earn', '全程和样本外都赚钱', lost ? 'no' : 'missing', `全程 ${pct(bt.cagr)}，缺样本外年化`, lost ? { rank: 4, text: '全程没赚钱', gap: '全程没赚钱' } : { rank: 6, text: '缺样本外的数字', gap: '缺样本外的数字' })
  else add('earn', '全程和样本外都赚钱', !lost && oos > 0 ? 'ok' : 'no', `全程 ${pct(bt.cagr)}，${since} ${pct(oos)}`, lost ? { rank: 4, text: '全程没赚钱', gap: '全程没赚钱' } : { rank: 4, text: `${since}没赚钱（${pct(oos)}）`, gap: '样本外没赚钱' })

  if (!finite(oos) || !finite(oosBench)) add('oos', '样本外不输基准', 'missing', '缺样本外的数字', { rank: 6, text: '缺样本外的数字', gap: '缺样本外的数字' })
  else add('oos', '样本外不输基准', oos >= oosBench ? 'ok' : 'no', `${since}策略 ${pct(oos)}，基准 ${pct(oosBench)}`, { rank: 2, text: `${since}跑输基准 ${points(oos - oosBench)}`, gap: '样本外跑输基准' })

  if (dd == null || benchDD == null) add('dd', '最大回撤不比基准大', 'missing', dd == null ? '缺最大回撤' : `策略 ${pct(-dd)}，缺基准的回撤`, { rank: 9, text: '缺基准的回撤，比不了风险', gap: '缺基准的回撤' })
  else add('dd', '最大回撤不比基准大', dd <= benchDD ? 'ok' : 'no', `策略 ${pct(-dd)}，基准 ${pct(-benchDD)}`, { rank: 3, text: `最大回撤大 ${points(dd - benchDD)}`, gap: '回撤比基准大' })

  const full = yearsBetween(bt.from, bt.to)
  const out = yearsBetween(split, bt.to)
  const lengthLabel = `回测满 ${MIN_YEARS} 年、样本外满 ${MIN_OOS_YEARS} 年`
  if (full == null || out == null) add('length', lengthLabel, 'missing', '缺回测区间或样本外起点', { rank: 8, text: '缺回测区间', gap: '缺回测区间' })
  else add('length', lengthLabel, full >= MIN_YEARS && out >= MIN_OOS_YEARS ? 'ok' : 'no', `回测 ${full.toFixed(1)} 年，样本外 ${out.toFixed(1)} 年`, { rank: 7, text: full < MIN_YEARS ? `回测只有 ${full.toFixed(1)} 年` : `样本外只有 ${out.toFixed(1)} 年`, gap: '回测太短' })

  if (!finite(bt.trades)) add('trades', `调仓满 ${MIN_TRADES} 次`, 'missing', '缺调仓次数', { rank: 8, text: '缺调仓次数', gap: '缺调仓次数' })
  else add('trades', `调仓满 ${MIN_TRADES} 次`, bt.trades >= MIN_TRADES ? 'ok' : 'no', `调仓 ${bt.trades} 次`, { rank: 3.5, text: `只调仓 ${bt.trades} 次，样本太少`, gap: '调仓次数太少' })

  if (!check) add('check', '体检全部通过', 'missing', waiting ? '体检正在计算' : '还没有体检', { rank: 10, text: '还没有体检', gap: '没有体检' })
  else if (check.status === 'unsupported') add('check', '体检全部通过', 'missing', check.reason || '这类策略没有体检', { rank: 10, text: '这类策略没有体检', gap: '没有体检' })
  else if (check.status === 'pass') add('check', '体检全部通过', 'ok', '通过')
  else {
    const failed = check.status === 'fail'
    const headline = (check.headline ?? '').trim()
    const why = CHECK_PLAIN[check.items?.find((it) => it.status === check.status)?.id ?? ''] || headline
    const head = failed ? '体检没通过' : '体检有疑点'
    add('check', '体检全部通过', 'no', headline || head, { rank: failed ? 5 : 8.5, text: why ? `${head}：${why}` : head, gap: head })
  }

  const need = live?.minSamples || 30
  const matured = live?.matured ?? 0
  const settled = matured >= need ? live?.verdict : undefined
  add('live', `上线满 ${need} 次后没有跑输`, settled === 'lose' ? 'no' : 'ok',
    settled === 'lose' ? `上线 ${matured} 次，跑输基准` : settled === 'win' ? `上线 ${matured} 次，跑赢基准` : `上线样本 ${Math.min(matured, need)}/${need}，还少，先不计`,
    { rank: 1, text: '上线以来跑输基准', gap: '上线跑输基准' })

  // AI 写规则时已经看过这段历史，样本外不算没见过的数据；上线满次数且跑赢才算过关。
  if (bt.ai) {
    add('ai', 'AI 生成的要上线跑赢', settled === 'win' ? 'ok' : 'no', settled === 'win' ? '上线已经跑赢基准' : 'AI 写规则时看过这段历史，回测好看不算数',
      { rank: 11, text: 'AI 写规则时看过这段历史，要等上线成绩', gap: 'AI 生成、还没有上线成绩' })
  }

  const ddCut = dd != null && benchDD != null ? minus(benchDD, dd) : null
  if (diff <= -TIE) {
    const steady = !lost && -diff <= STEADY_MAX_LAG + EPS && ddCut != null && benchDD != null && benchDD > 0 && ddCut >= benchDD * STEADY_DD_CUT - EPS
    if (steady) return make('reference', `少赚 ${points(diff)}，最大回撤小 ${points(ddCut)}`, '年化比基准低', checks)
    // 差得不多但缺基准回撤时写明：不能当成“稳很多”，也不能让人以为已经比过。
    const tail = ddCut == null && -diff <= STEADY_MAX_LAG + EPS ? '，缺基准的回撤，算不出是不是更稳' : ddCut != null && ddCut >= 0.01 ? `，最大回撤小 ${points(ddCut)}` : ''
    return make('avoid', `年化${join(`比${bench}`, `低 ${points(diff)}`)}${tail}`, '年化比基准低', checks)
  }
  if (waiting) return make('none', '体检还在算，算完给结论', '', checks)
  const head = diff < TIE ? `年化${join(`和${bench}`, '差不多')}` : `年化${join(`比${bench}`, `高 ${points(diff)}`)}`
  if (checks.every((c) => c.state === 'ok')) return make('follow', `${head}，${ddCut != null && ddCut >= 0.01 ? `最大回撤小 ${points(ddCut)}` : '最大回撤差不多'}`, '', checks)
  const first = gaps.sort((a, b) => a.rank - b.rank)[0]
  return make('reference', first ? `${head}，${join('但', first.text)}` : head, first?.gap ?? '和基准差不多', checks)
}

/**
 * 策略库第一屏的一句：没有一条“可以跟”时说清差在哪，免得以为页面坏了。
 * 有“可以跟”的、或一条结论都还没有（都在算）时返回空串。
 */
export function noFollowText(verdicts: readonly Verdict[]): string {
  if (verdicts.some((v) => v.level === 'follow') || !verdicts.some((v) => v.gap)) return ''
  const count = new Map<string, number>()
  for (const v of verdicts) if (v.gap) count.set(v.gap, (count.get(v.gap) ?? 0) + 1)
  const parts = [...count].sort((a, b) => b[1] - a[1]).map(([gap, n]) => `${n} 条${gap}`)
  return `现在没有哪条达到“可以跟”，差在：${parts.join('，')}。`
}
