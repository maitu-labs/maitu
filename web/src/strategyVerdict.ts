// v11-P1：一条策略或方案值不值得跟的结论（可以跟 / 只供参考 / 不建议 / 暂无结论）。规则只写在这一个文件里，页面上点结论看到的也是它。
// judgeBacktest 只认一组中性的字段，策略库、首页仓位依据、选股方案共用；strategyVerdict 把 GET /api/strategies 的一条策略换成这组字段。
// 只用接口已有的字段，不估、不调用 AI。数据没有的写“还没接上 / 还没算”，说清是我们没做，不能让人读成策略有毛病或页面坏了。
// 规则偏保守：“可以跟”要每一条都满足，缺数据也算不满足。
// 本文件能被 node --test 直接导入（只用可擦除的类型语法）。
import type { StrategyCheckSummary, StrategyItem, StrategyPendingInfo } from './api/types'
import { liveSamples } from './strategyLive.ts'
import { isStrategyUpdating, STRATEGY_UPDATING } from './strategyStatus.ts'

export type VerdictLevel = 'follow' | 'reference' | 'avoid' | 'none'
/** 一条判断：ok 满足 / no 不满足 / missing 我们的数据还没接上，判断不了（按不满足算）。 */
export type VerdictCheck = { id: string; label: string; state: 'ok' | 'no' | 'missing'; detail: string }
/** gap 是“差在哪”的短说法，策略库顶上汇总用；可以跟和暂无结论时为空。todo 表示差的是我们没接上的数据，不是策略不达标。 */
export type Verdict = { level: VerdictLevel; label: string; text: string; gap: string; todo: boolean; checks: VerdictCheck[] }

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
  { level: 'follow', text: `全部满足才写：全程年化比基准高；全程赚钱，没用来定规则的那几年（例如 2021 年以来）也赚钱、也不输基准；最大回撤不比基准大；调仓满 ${MIN_TRADES} 次；回测满 ${MIN_YEARS} 年，其中那几年满 ${MIN_OOS_YEARS} 年；体检全部通过；上线可比满 30 次后没有跑输；AI 生成的还要上线跑赢。数据还没接上的，先不算满足。` },
  { level: 'reference', text: '全程没有跑输基准，但有一条不满足，或数据还没接上；或者年化只比基准低 0.5 个百分点以内，而最大回撤至少小三分之一。' },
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
/** 和结论共用同一舍入精度和跑赢门槛。 */
export function annualExcess(cagr: number, benchCagr: number): number {
  return minus(cagr, benchCagr)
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

/** 样本外的白话，按实际分界写：2021 年以来 / 2023 年 6 月以来；不知道分界时说明是哪一段。 */
function sinceText(split: string | undefined): string {
  const m = /^(\d{4})-(\d{2})/.exec(split ?? '')
  if (!m) return '没用来定规则的那几年'
  return m[2] === '01' ? `${m[1]} 年以来` : `${m[1]} 年 ${Number(m[2])} 月以来`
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
  trades: '交易次数太少', oos: '没用来定规则的那几年不够好', perturb: '参数稍微一改结果就变差', cost: '交易成本高一点就跑不赢', sanity: '规则设置有不合常理的地方',
}

/** 判断要用的字段。比率都是小数；没有的留空，会按“还没接上”处理，不要填 0。 */
export type VerdictInput = Pick<StrategyItem, 'pending'> & StrategyPendingInfo & {
  cagr: number
  benchCagr: number
  /** 基准的白话，例如“一直拿着沪深300”。 */
  bench: string
  /** 哪一类策略，例如“大盘择时”；写“……还没接上”时用。 */
  kindLabel?: string
  /** 选股方案将正负 0.1 个百分点两个端点也算作持平。 */
  inclusiveTie?: boolean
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
  live?: { matured?: number; excessN?: number; minSamples?: number; verdict?: string; note?: string } | null
  /** AI 看着这段历史写的规则。 */
  ai?: boolean
}

export type VerdictFacts = Pick<StrategyItem, 'kind' | 'source' | 'target' | 'backtest' | 'check' | 'live' | 'pending' | 'presetId'> & Partial<Pick<StrategyItem, 'kindLabel'>> & StrategyPendingInfo

type Gap = { rank: number; text: string; gap: string; todo: boolean }

function make(level: VerdictLevel, text: string, gap: string, checks: VerdictCheck[], todo = false): Verdict {
  return { level, label: VERDICT_LABEL[level], text, gap, todo, checks }
}

/** 策略库里一条策略的结论。 */
export function strategyVerdict(item: VerdictFacts): Verdict {
  if (item.pending && item.pendingNote === '数据有更正，正在重算') return make('none', item.pendingNote, '', [])
  if (isStrategyUpdating(item)) return make('none', STRATEGY_UPDATING, '', [])
  const bt = item.backtest
  if (!bt) return make('none', item.pending ? (item.pendingNote || '回测正在后台计算') : '还没有回测', '', [])
  if (!bt.available) return make('none', bt.reason || '历史数据补齐后可回测', '', [])
  if (!finite(bt.cagr) || !finite(bt.benchCagr)) return make('none', '回测的年化还没算出来', '', [])

  // 体检和回测摘要要出自同一个数据日期，否则两边的数字不能放在一起比。
  const raw = item.check
  const check = raw?.status && raw.status !== 'none' && (!raw.dataTo || !bt.dataTo || raw.dataTo === bt.dataTo) ? raw : null
  return judgeBacktest({
    inclusiveTie: item.kind === 'multifactor' && !!item.presetId,
    cagr: bt.cagr, benchCagr: bt.benchCagr, bench: benchText(item), kindLabel: item.kindLabel, from: bt.from, to: bt.to, split: bt.split || check?.backtest?.split,
    oosCagr: bt.oosCagr ?? check?.backtest?.oosCagr, oosBenchCagr: bt.oosBenchCagr ?? check?.backtest?.oosBenchCagr,
    maxDD: bt.maxDD, benchMaxDD: bt.benchMaxDD ?? check?.backtest?.benchMaxDD, trades: bt.trades, check,
    // 多因子的体检要在后台再跑两次回测：排队期间先不给结论，算完再说。
    checkPending: !check && item.kind === 'multifactor' && !!item.pending, live: item.live, ai: item.source === 'ai',
  })
}

/** 按一次回测（加体检、上线）下结论。纯函数：同样的输入永远得到同样的结论。 */
export function judgeBacktest(bt: VerdictInput): Verdict {
  if (isStrategyUpdating(bt)) return make('none', STRATEGY_UPDATING, '', [])
  const { bench, split, live } = bt
  const check = bt.check ?? null
  const waiting = !check && !!bt.checkPending
  const delta = annualExcess(bt.cagr, bt.benchCagr)
  const diff = bt.inclusiveTie && Math.abs(delta) <= TIE ? 0 : delta
  const oos = bt.oosCagr
  const oosBench = bt.oosBenchCagr
  const since = sinceText(split)
  const kind = bt.kindLabel || '这类策略'
  const dd = finite(bt.maxDD) ? Math.abs(bt.maxDD) : null
  const benchDD = finite(bt.benchMaxDD) ? Math.abs(bt.benchMaxDD) : null

  const checks: VerdictCheck[] = []
  /** 不满足的理由。结论只写最要紧的一条（rank 越小越要紧），整句不超过 2 个数字，其余数字在 detail 里。 */
  const gaps: Gap[] = []
  const add = (id: string, label: string, state: VerdictCheck['state'], detail: string, gap?: Omit<Gap, 'todo'>) => {
    checks.push({ id, label, state, detail })
    if (state !== 'ok' && gap) gaps.push({ ...gap, todo: state === 'missing' })
  }

  add('full', '全程年化比基准高', diff >= TIE ? 'ok' : 'no', `策略 ${pct(bt.cagr)}，基准 ${pct(bt.benchCagr)}（${bench}）`)

  const lost = bt.cagr <= 0
  const earnLabel = `${join('全程和', since)}都赚钱`
  const oosTodo = { rank: 6, text: `${since}的表现还没单独算`, gap: `${since}的表现还没单独算` }
  const lostGap = { rank: 4, text: '全程没赚钱', gap: '全程没赚钱' }
  if (!finite(oos)) add('earn', earnLabel, lost ? 'no' : 'missing', `全程 ${pct(bt.cagr)}，${since}还没单独算`, lost ? lostGap : oosTodo)
  else add('earn', earnLabel, !lost && oos > 0 ? 'ok' : 'no', `全程 ${pct(bt.cagr)}，${since} ${pct(oos)}`, lost ? lostGap : { rank: 4, text: `${since}没赚钱`, gap: `${since}没赚钱` })

  if (!finite(oos) || !finite(oosBench)) add('oos', `${since}不输基准`, 'missing', '这一段还没单独算', oosTodo)
  else add('oos', `${since}不输基准`, oos >= oosBench ? 'ok' : 'no', `策略 ${pct(oos)}，基准 ${pct(oosBench)}`, { rank: 2, text: `${since}跑输基准`, gap: `${since}跑输基准` })

  // 大盘择时直接用同次回测的买入持有线，其他策略沿用同日体检。
  const ddTodo = dd == null ? '最大回撤还没算出来' : check ? '基准回撤还没算出来' : '回撤对比要等体检做完'
  if (dd == null || benchDD == null) add('dd', '最大回撤不比基准大', 'missing', dd == null ? ddTodo : `策略 ${pct(-dd)}；${ddTodo}`, { rank: dd == null || check ? 9 : 10.5, text: ddTodo, gap: ddTodo })
  else add('dd', '最大回撤不比基准大', dd <= benchDD ? 'ok' : 'no', `策略 ${pct(-dd)}，基准 ${pct(-benchDD)}`, { rank: 3, text: `最大回撤大 ${points(dd - benchDD)}`, gap: '回撤比基准大' })

  const full = yearsBetween(bt.from, bt.to)
  const out = yearsBetween(split, bt.to)
  const lengthLabel = `回测满 ${MIN_YEARS} 年、${join(since, `满 ${MIN_OOS_YEARS} 年`)}`
  if (full == null || out == null) add('length', lengthLabel, 'missing', '回测的起止日期还没接上', { rank: 8, text: '回测的起止日期还没接上', gap: '回测的起止日期还没接上' })
  else add('length', lengthLabel, full >= MIN_YEARS && out >= MIN_OOS_YEARS ? 'ok' : 'no', `回测 ${full.toFixed(1)} 年，${since} ${out.toFixed(1)} 年`, { rank: 7, text: full < MIN_YEARS ? `回测只有 ${full.toFixed(1)} 年` : `${since}才 ${out.toFixed(1)} 年，太短`, gap: '回测太短' })

  if (!finite(bt.trades)) add('trades', `调仓满 ${MIN_TRADES} 次`, 'missing', '调仓次数还没接上', { rank: 8, text: '调仓次数还没接上', gap: '调仓次数还没接上' })
  else add('trades', `调仓满 ${MIN_TRADES} 次`, bt.trades >= MIN_TRADES ? 'ok' : 'no', `调仓 ${bt.trades} 次`, { rank: 3.5, text: `只调仓 ${bt.trades} 次，样本太少`, gap: '调仓次数太少' })

  if (!check) add('check', '体检全部通过', 'missing', waiting ? '体检正在计算' : '还没做体检', { rank: 10, text: '还没做体检', gap: '还没做体检' })
  else if (check.status === 'unsupported') add('check', '体检全部通过', 'missing', check.reason || `${kind}暂不支持体检`, { rank: 10, text: `${kind}暂不支持体检`, gap: `${kind}暂不支持体检` })
  else if (check.status === 'pass') add('check', '体检全部通过', 'ok', '通过')
  else {
    const failed = check.status === 'fail'
    // 服务端的原话里有“样本外”，换成同一个说法。
    const headline = (check.headline ?? '').trim().replace(/^样本外：/, '').replaceAll('样本外', since)
    const why = CHECK_PLAIN[check.items?.find((it) => it.status === check.status)?.id ?? '']
    const head = failed ? '体检没通过' : '体检有疑点'
    add('check', '体检全部通过', 'no', headline || head, { rank: failed ? 5 : 8.5, text: why ? `${head}：${why}` : head, gap: head })
  }

  const { need, progress, matured, verdict: settled } = liveSamples(live)
  const result = settled === 'lose' ? '跑输基准' : settled === 'win' ? '跑赢基准' : settled === 'tie' ? '与基准持平' : '还少，先不计'
  add('live', `上线${live?.excessN == null ? '' : '可比'}满 ${need} 次后没有跑输`, settled === 'lose' ? 'no' : 'ok',
    live?.note || (live?.excessN != null ? `上线${progress}，${result}`
      : settled ? `上线 ${matured} 次，${result}` : `上线样本 ${Math.min(matured, need)}/${need}，还少，先不计`),
    { rank: 1, text: '上线以来跑输基准', gap: '上线跑输基准' })

  // AI 写规则时已经看过这段历史，样本外不算没见过的数据；上线满次数且跑赢才算过关。
  if (bt.ai) {
    const won = live?.excessN != null && settled === 'win'
    add('ai', 'AI 生成的要上线跑赢', won ? 'ok' : 'no', won ? '上线已经跑赢基准' : 'AI 写规则时看过这段历史，回测好看不算数',
      { rank: 11, text: 'AI 写规则时看过这段历史，要等上线成绩', gap: 'AI 生成、还没有上线成绩' })
  }

  const ddCut = dd != null && benchDD != null ? minus(benchDD, dd) : null
  const lags = diff <= -TIE
  const near = lags && !lost && -diff <= STEADY_MAX_LAG + EPS
  const steady = near && ddCut != null && benchDD != null && benchDD > 0 && ddCut >= benchDD * STEADY_DD_CUT - EPS
  if (lags && !steady) {
    // 差得不多但回撤还没得比时写明：不能当成“稳很多”，也不能让人以为已经比过。
    const tail = near && ddCut == null ? `；${ddTodo}，说不准是不是更稳` : ddCut != null && ddCut >= 0.01 ? `，最大回撤小 ${points(ddCut)}` : ''
    return make('avoid', `年化${join(`比${bench}`, `低 ${points(diff)}`)}${tail}`, '年化比基准低', checks)
  }
  if (waiting) return make('none', '体检还在算，算完给结论', '', checks)
  // 策略自己的短板永远排在“数据还没接上”前面，免得把真问题说成我们没做完。
  const first = gaps.sort((a, b) => Number(a.todo) - Number(b.todo) || a.rank - b.rank)[0]
  // 少赚但稳很多：好话后面必须接上最要紧的一条坏处，还有别的就注明条数（逐条在点开的说明里）。
  if (steady) {
    const more = new Set(gaps.filter((g) => g.todo === first?.todo).map((g) => g.gap)).size - 1
    const bad = first ? `，${join('但', first.gap)}${more > 0 ? `，另有 ${more} 条不满足` : ''}` : ''
    return make('reference', `少赚 ${points(diff)}，最大回撤小 ${points(ddCut)}${bad}`, '年化比基准低', checks)
  }
  const head = diff < TIE ? `年化${join(`和${bench}`, bt.inclusiveTie ? '持平' : '差不多')}` : `年化${join(`比${bench}`, `高 ${points(diff)}`)}`
  if (check?.status === 'unsupported' && gaps.length === 1 && ddCut != null && ddCut >= 0.01) {
    return make('reference', `最大回撤${join(`比${bench}`, `小 ${points(ddCut)}`)}，${first.gap}`, first.gap, checks, true)
  }
  if (checks.every((c) => c.state === 'ok')) return make('follow', `${head}，${ddCut != null && ddCut >= 0.01 ? `最大回撤小 ${points(ddCut)}` : '最大回撤差不多'}`, '', checks)
  return make('reference', first ? `${head}，${join(first.todo ? '不过' : '但', first.text)}` : head, first?.gap ?? '和基准差不多', checks, first?.todo)
}

/**
 * 策略库第一屏的一句：没有一条“可以跟”时说清差在哪，免得以为页面坏了。
 * 有“可以跟”的、或一条结论都还没有（都在算）时返回空串。
 */
export function noFollowText(verdicts: readonly Verdict[]): string {
  if (verdicts.some((v) => v.level === 'follow') || !verdicts.some((v) => v.gap)) return ''
  const count = new Map<string, number>()
  for (const v of verdicts) if (v.gap && !v.todo) count.set(v.gap, (count.get(v.gap) ?? 0) + 1)
  const short = [...count].sort((a, b) => b[1] - a[1]).map(([gap, n]) => `${gap}的 ${n} 条`).join('，')
  const todo = verdicts.filter((v) => v.gap && v.todo)
  return `现在没有哪条达到“可以跟”${short ? `，差在：${short}` : ''}。${todo.length ? `还有 ${todo.length} 条是我们的数据没接全，不是策略的问题：${[...new Set(todo.map((v) => v.gap))].join('、')}。` : ''}`
}
