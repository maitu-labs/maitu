// 信号表现（v6-W3，方案 4.6、6.4）的文案逻辑：纯函数，可在 Node 里直接测试。
// 规则：回测和上线永不同格，各写各的结论；不再合成“值得信 / 待观察 / 不建议参考”分档；
// 上线样本不足时写“积累中”和首批到期日，不用 0 或“—”冒充比率。数字全部取自接口，这里只做格式化。
import type { SignalGroup, SignalOverview, SignalRow } from '../../api/types'
import type { ScreenerFilter, ScreenerSession } from '../../screenerFilters'
import { entryCoverage, liveSamples } from '../../strategyLive.ts'
import { pageHref } from '../../navigationModel.ts'

function pct(value: number, digits = 1, signed = true): string {
  const v = value * 100
  const s = Math.abs(v).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${signed ? (v > 0 ? '+' : '−') : v < 0 ? '−' : ''}${s}%`
}

function group(n: number): string {
  return n.toLocaleString('zh-CN')
}

/** 2026-12-10 → 12-10；和 now 不在同一年时写全日期。 */
export function shortDate(date: string | undefined, now: Date = new Date()): string {
  if (!date) return ''
  return date.slice(0, 4) === String(now.getFullYear()) ? date.slice(5) : date
}

function span(from?: string, to?: string): string {
  if (!from || !to) return ''
  const a = from.slice(0, 4)
  const b = to.slice(0, 4)
  return a === b ? a : `${a}–${b}`
}

export const GROUP_LABEL: Record<SignalGroup, string> = { market: '大盘', strategy: '我的策略', screener: '选股方案', event: '个股事件' }
const GROUP_ORDER: SignalGroup[] = ['market', 'strategy', 'screener', 'event']

/** 一格：显示值、色调、悬停口径（L1）。 */
export type SignalCell = { text: string; tip: string; sub?: string; tone?: 'up' | 'down' | 'warn' | 'muted' }

// ---------- 回测段 ----------

/** 回测样本：“n 次 / n 交易日 / n 期”，悬停写样本怎么数和区间。没有回测时返回 null（整段合成一句 backtestEmptyText）。 */
export function backtestSamplesCell(row: SignalRow): SignalCell | null {
  const bt = row.backtest
  if (!bt.available) return null
  const years = span(bt.from, bt.to)
  const tip = [`回测：${bt.sampleOf ?? '样本数'}`, bt.from && bt.to ? `区间 ${bt.from} ~ ${bt.to}` : '', bt.approx ? '近似回测：用最接近这个方案的单因子打分选股' : '']
    .filter(Boolean).join('\n')
  const text = `${group(bt.n)} ${bt.unit ?? ''}`.trim()
  if (bt.updating && bt.to) return { text: `${text} · 正在更新`, sub: `截至 ${bt.to}`, tip }
  return { text, sub: bt.approx ? `近似回测 ${years}`.trim() : years, tip }
}

export function backtestHitCell(row: SignalRow): SignalCell | null {
  const bt = row.backtest
  if (!bt.available) return null
  if (bt.hitRate == null) return { text: '不适用', tone: 'muted', tip: '回测：这类信号不算命中率（看的是整体收益，不是方向）' }
  return { text: pct(bt.hitRate, 0, false), tip: `回测：${bt.hitOf ?? '方向对了的比例'}` }
}

export function backtestExcessCell(row: SignalRow): SignalCell | null {
  const bt = row.backtest
  if (!bt.available) return null
  if (bt.avgExcess == null) return { text: '算不出', tone: 'muted', tip: `回测：${bt.excessOf ?? '平均超额'}` }
  return { text: `${pct(bt.avgExcess)}${bt.annual ? '/年' : ''}`, tone: bt.avgExcess < 0 ? 'down' : 'up', tip: `回测：${bt.excessOf ?? '平均超额'}` }
}

/** 回测结论：“跑赢 / 跑输 + 基准”。 */
export function backtestVerdictCell(row: SignalRow): SignalCell | null {
  const bt = row.backtest
  if (!bt.available) return null
  const base = bt.baseline ?? '基准'
  if (bt.verdict === 'none') return { text: '算不出', tone: 'muted', tip: '回测：超额算不出，给不了结论' }
  if (bt.verdict === 'tie') return { text: `与${base}持平`, tone: 'muted', tip: '年化差距在 ±0.1 个百分点以内，含边界' }
  const win = bt.verdict === 'win'
  return { text: `${win ? '跑赢' : '跑输'}${base}`, tone: win ? undefined : 'warn', tip: row.kind === 'screener' ? '年化差距超过 ±0.1 个百分点才算跑赢或跑输' : `回测：平均超额${win ? '不低于' : '低于'} 0，对比「${base}」` }
}

/** 没有回测时，回测段合成的一句（原因在悬停里）。 */
export function backtestEmptyText(row: SignalRow): string {
  return row.backtest.note || '没有回测'
}

// ---------- 上线段 ----------

/** 仓位、择时两行按当前参数版本统计（方案 4.6 第 3 条）：上线一段的悬停一直带这句，积累中和有结论时都一样。 */
function versionLine(row: SignalRow, now: Date): string {
  return row.live.versioned && row.live.since ? `按当前参数版本统计，自 ${shortDate(row.live.since, now)} 起。` : ''
}

function strategySampleTip(row: SignalRow, now: Date): string {
  const lv = row.live
  const lines = [`上线：已记录 ${group(lv.recorded)} 次，${liveSamples(lv).progress}。可比满 ${lv.minSamples} 次才给超额结论。`]
  if (lv.hitN && lv.hits != null) lines.push(`命中 ${lv.hits}/${lv.hitN}${lv.hitRate == null ? '' : `（${pct(lv.hitRate, 0, false)}）`}。${lv.hitOf ?? ''}`)
  if (lv.excessOf) lines.push(lv.excessOf)
  if (lv.maxDD != null) lines.push(`${lv.maxDDOf ?? '期间最大回撤'} ${pct(lv.maxDD)}`)
  lines.push('信号收益不等于账户成交损益，观察期可能重叠。', versionLine(row, now))
  return lines.filter(Boolean).join('\n')
}

export function collectingTip(row: SignalRow, horizon: number, now: Date = new Date()): string {
  const lv = row.live
  if (lv.note) return `上线：已记录 ${group(lv.recorded)} 次。${lv.note}`
  if (lv.excessN != null && lv.matured > 0) return strategySampleTip(row, now)
  const lines: string[] = []
  if (lv.recorded === 0) lines.push('上线：还没有记录，收盘后开始自动记录。')
  else {
    const progress = lv.matured ? `其中 ${group(lv.matured)} 次已满 ${horizon} 个交易日` : `还没有满 ${horizon} 个交易日的记录`
    lines.push(`上线：已记录 ${group(lv.recorded)} 次，${progress}。平均超额和命中率各自满 ${lv.minSamples} 次才展示。`)
  }
  if (row.kind === 'unusual') lines.push('有方向的异动按方向计算相对沪深300 的超额。')
  if (lv.firstDue && lv.matured === 0) lines.push(`首批约 ${shortDate(lv.firstDue, now)} 到期。`)
  const version = versionLine(row, now)
  if (version) lines.push(version)
  return lines.join('\n')
}

/** 事件次数和覆盖日数分开显示，入场日不参与门槛判断。 */
export function liveRecordCell(row: SignalRow, horizon: number, now: Date = new Date()): SignalCell {
  const lv = row.live
  const sub = row.group === 'event' ? entryCoverage(lv.entryDays) || undefined
    : lv.estimated ? `其中 ${group(lv.estimated)} 次按等权估算`
    : lv.observed > 0 ? `另有观察事件 ${group(lv.observed)} 次，不计入` : undefined
  if (lv.verdict === 'none') return { text: '未跟踪', tone: 'muted', tip: '上线：这条还没有开始记录', sub }
  const { split, progress } = liveSamples(lv)
  const due = lv.matured >= lv.minSamples ? `${group(lv.matured)} 次` : `${group(lv.matured)}/${lv.minSamples}`
  const text = !lv.matured ? (lv.recorded ? `已记录 ${group(lv.recorded)} 次` : '暂无记录')
    : split ? progress : `记录 ${group(lv.recorded)} · 到期 ${due}`
  return { text, tip: collectingTip(row, horizon, now), sub }
}

/** 上线是否已有结论（满 minSamples 个到期样本且和基准可比）。没有结论时平均超额和结论合成一格。 */
export function liveSettled(row: SignalRow): boolean {
  const { verdict } = liveSamples(row.live)
  return verdict === 'win' || verdict === 'lose' || verdict === 'tie'
}

/**
 * 没有结论时的合并格：积累中写首批到期日或还差几个到期样本；样本够了但没有可比的超额（择时的随机买入基线暂不可用）写“算不出”。
 */
export function liveCollectingCell(row: SignalRow, horizon: number, now: Date = new Date()): SignalCell {
  const lv = row.live
  if (lv.verdict === 'none') return { text: '未跟踪', tone: 'muted', tip: '上线：这条还没有开始记录' }
  if (lv.note) return { text: lv.note, tone: 'muted', tip: collectingTip(row, horizon, now) }
  if (lv.verdict === 'unknown') {
    if (lv.avgExcess === 0 && liveSamples(lv).verdict === 'unknown') {
      return { text: '平均超额 0.0%', tone: 'muted', tip: liveExcessCell(row, now).tip }
    }
    const tip = [`上线：${lv.excessOf ?? '平均超额'}`, `已有 ${group(lv.matured)} 个到期样本，但和回测同一个基准暂时拿不到（回测还不可用），先不下结论。`, versionLine(row, now)]
    return { text: '算不出', tone: 'muted', sub: '基准暂不可用', tip: tip.filter(Boolean).join('\n') }
  }
  let sub: string | undefined
  if (lv.recorded === 0) sub = '收盘后开始记录'
  else if (lv.matured === 0 && lv.firstDue) sub = `首批约 ${shortDate(lv.firstDue, now)} 到期`
  else if (lv.excessN != null && lv.excessN < lv.minSamples) sub = `还差 ${group(lv.minSamples - lv.excessN)} 次可比记录`
  else if (lv.matured < lv.minSamples) sub = `还差 ${group(lv.minSamples - lv.matured)} 个到期样本`
  return { text: lv.matured ? '积累中' : '上线记录积累中', tone: 'muted', sub, tip: collectingTip(row, horizon, now) }
}

export function liveExcessCell(row: SignalRow, now: Date = new Date()): SignalCell {
  const lv = row.live
  if (lv.avgExcess == null) return { text: '算不出', tone: 'muted', tip: [`上线：${lv.excessOf ?? '平均超额'}`, versionLine(row, now)].filter(Boolean).join('\n') }
  if (lv.excessN != null) return { text: pct(lv.avgExcess), tone: lv.avgExcess < 0 ? 'down' : lv.avgExcess > 0 ? 'up' : 'muted', tip: strategySampleTip(row, now) }
  const lines = [`上线：${lv.excessOf ?? '平均超额'}`, `${group(lv.matured)} 个到期样本`]
  if (lv.hitRate != null) lines.push(`命中率 ${pct(lv.hitRate, 0, false)}（${lv.hitOf ?? '方向对了的比例'}）`)
  if (lv.maxDD != null) lines.push(`${lv.maxDDOf ?? '期间最大回撤'} ${pct(lv.maxDD)}`)
  const version = versionLine(row, now)
  if (version) lines.push(version)
  return { text: pct(lv.avgExcess), tone: lv.avgExcess < 0 ? 'down' : 'up', tip: lines.join('\n') }
}

export function liveVerdictCell(row: SignalRow, now: Date = new Date()): SignalCell {
  if (row.live.verdict === 'tie') return { text: '持平', tone: 'muted', tip: `上线平均超额为零。${row.live.excessOf ?? ''}` }
  const win = row.live.verdict === 'win'
  if (row.live.excessN != null) return { text: win ? '跑赢' : '跑输', tone: win ? undefined : 'warn', tip: strategySampleTip(row, now) }
  const tip = [`上线：满 ${row.live.minSamples} 个到期样本后，平均超额${win ? '不低于' : '低于'} 0`, versionLine(row, now)].filter(Boolean).join('\n')
  return { text: win ? '跑赢' : '跑输', tone: win ? undefined : 'warn', tip }
}

/** 窄屏沿用桌面判定，优先显示方案年化差或本期限已到期的平均超额。 */
export function signalEvidence(row: SignalRow, horizon: number, now = new Date()) {
  const { backtest: bt, live: lv } = row
  const sample = backtestSamplesCell(row)
  const backtest = !sample ? (row.group === 'event' ? '没有历史回放' : backtestEmptyText(row))
    : [sample.text, bt.updating || bt.approx ? sample.sub : '',
      bt.avgExcess == null ? '超额算不出' : bt.annual ? `年化超额 ${pct(bt.avgExcess).replace('%', ' 点')}` : `平均超额 ${pct(bt.avgExcess)}`,
    ].filter(Boolean).join(' · ')
  const record = liveRecordCell(row, horizon, now)
  const settled = liveSettled(row)
  const result = settled ? liveExcessCell(row, now) : liveCollectingCell(row, horizon, now)
  const { split, progress } = liveSamples(lv)
  const count = !lv.matured ? '' : split ? progress
    : lv.matured >= lv.minSamples ? `到期 ${group(lv.matured)} 次` : `已记录 ${group(lv.recorded)} 次 · 到期 ${group(lv.matured)}/${lv.minSamples}`
  const waiting = !lv.matured && lv.verdict === 'collecting' && !lv.note
  const live = [waiting && '记录积累中', `${horizon} 日`, count, row.group === 'event' && record.sub,
    !waiting && !settled && (lv.verdict !== 'collecting' || lv.note) && result.text,
  ].filter(Boolean).join(' · ')
  const performance = settled ? `平均超额 ${result.text} · ${liveVerdictCell(row, now).text}` : ''
  const backtestDetail = sample && [
    bt.from && bt.to && `${bt.from} 至 ${bt.to}`, backtestVerdictCell(row)?.text,
    bt.hitRate != null && `命中率 ${backtestHitCell(row)?.text}`, bt.maxDD != null && `${bt.maxDDOf || '最大回撤'} ${pct(bt.maxDD)}`,
    bt.excessOf,
  ].filter(Boolean).join(' · ')
  const liveDetail = lv.note ? record.tip
    : [row.group !== 'event' && record.sub, record.tip, result.tip !== record.tip && result.tip].filter(Boolean).join('\n')
  return { backtest, live, performance, backtestDetail, liveDetail, warn: settled && lv.verdict === 'lose' }
}

// ---------- 页面文案 ----------

/** 页顶一句：本机从哪天开始记录、所选期限的第一批样本约哪天到期。 */
export function headlineText(data: SignalOverview, now: Date = new Date()): string {
  if (!data.liveSince) return '本机还没有上线记录，收盘后开始自动记录；在那之前只有回测可看。'
  const since = `本机从 ${shortDate(data.liveSince, now)} 开始记录。`
  if (!data.anyMatured && data.firstDue) return `${since}${data.horizon} 日口径的第一批样本约 ${shortDate(data.firstDue, now)} 到期，在那之前只有回测可看。`
  if (!data.anyMatured) return `${since}还没有满 ${data.horizon} 个交易日的样本，在那之前只有回测可看。`
  if (data.rows.some(row => row.live.excessN != null)) return `${since}满 ${data.minSamples} 次才给上线结论，我的策略看可比次数，其他信号看到期次数。`
  return `${since}上线一组满 ${data.minSamples} 个到期样本才给结论，之前写“积累中”。`
}

/** 页面第一屏两个问题之一的答案。evidence 标明数字来自回测还是上线，tip 是悬停里的口径（接口给的原话）；没有数字时都不写。 */
export type LiveAnswer = { text: string; sub: string; tip?: string; evidence?: 'backtest' | 'live'; tone?: 'warn' }

/**
 * v11-P1：第一屏只回答首页仓位建议的两件事：上线以来对了几次、错了几次；和一直拿着沪深300 比多赚还是少赚。
 * 到期不满 minSamples 次时不下结论，写“样本还少，先看回测”，第二问改写回测的差距并标明是回测。
 * 中性仓位不参与方向判断。收益差看到期次数，对错只看有方向的次数。
 */
export function liveAnswers(data: SignalOverview, now: Date = new Date()): { hit: LiveAnswer; money: LiveAnswer } | null {
  const row = data.rows.find((item) => item.kind === 'position')
  if (!row) return null
  const lv = row.live
  const enough = lv.matured >= lv.minSamples
  const progress = lv.matured ? `满 ${data.horizon} 个交易日的有 ${group(lv.matured)} 次，满 ${lv.minSamples} 次才下结论` : '上线记录积累中'
  const due = lv.matured === 0 && lv.firstDue ? `，首批约 ${shortDate(lv.firstDue, now)} 到期` : ''
  let hit: LiveAnswer
  if (lv.recorded === 0) hit = { text: '还没有上线记录', sub: '收盘后开始自动记录' }
  else if (!enough) hit = { text: '样本还少，先看回测', sub: `${progress}${due}`, tip: collectingTip(row, data.horizon, now), evidence: 'live' }
  else if (lv.hitN == null || lv.hits == null) hit = { text: '正在重算', sub: '等待上线记录更新' }
  else if (lv.hitN < lv.minSamples) hit = { text: '样本还少，先看回测', sub: `有方向的建议共 ${group(lv.hitN)} 次，满 ${lv.minSamples} 次才下结论`, tip: lv.hitOf, evidence: 'live' }
  else hit = { text: `对 ${group(lv.hits)} 次、错 ${group(lv.hitN - lv.hits)} 次`, sub: `上线 ${group(lv.matured)} 次到期，其中 ${group(lv.hitN)} 次有方向`, tip: `上线：${lv.hitOf ?? '仓位等于 50% 时不计入对错'}`, evidence: 'live' }

  if (enough) {
    if (lv.avgExcess == null) return { hit, money: { text: '算不出', sub: '上线缺和沪深300 的收益差' } }
    const gap = Math.abs(lv.avgExcess * 100).toFixed(1)
    const text = Number(gap) === 0 ? '差不多' : `平均每次${lv.avgExcess > 0 ? '多赚' : '少赚'} ${gap} 个百分点`
    return { hit, money: { text, sub: `上线 ${group(lv.matured)} 次到期，每次看 ${data.horizon} 个交易日`, tip: `上线：${lv.excessOf ?? '平均超额'}`, evidence: 'live', tone: lv.avgExcess < 0 && Number(gap) > 0 ? 'warn' : undefined } }
  }
  const bt = row.backtest
  if (!bt.available || bt.avgExcess == null) return { hit, money: { text: '还不知道', sub: `上线样本还少；${bt.note ?? '暂时没有回测'}` } }
  // 首页换成别的规则时，回测对比的可能是“只看估值”：那回答不了“和拿着沪深300 比”，照实写没比过。
  if (bt.baseline !== '买入持有') return { hit, money: { text: '还不知道', sub: `上线样本还少；回测只和“${bt.baseline ?? '基准'}”比过` } }
  const gap = Math.abs(bt.avgExcess * 100).toFixed(1)
  const text = Number(gap) === 0 ? '回测里差不多' : `回测里每年${bt.avgExcess > 0 ? '多赚' : '少赚'} ${gap} 个百分点`
  return { hit, money: { text, sub: `${[span(bt.from, bt.to), '回测'].filter(Boolean).join(' ')}，不是上线成绩`, tip: `回测：${bt.excessOf ?? '年化收益差'}`, evidence: 'backtest', tone: bt.avgExcess < 0 && Number(gap) > 0 ? 'warn' : undefined } }
}

/** 沉底顺序（方案 4.6）：上线跑输最靠下，其次回测跑输，其余在前。 */
function sinkRank(row: SignalRow): number {
  if (row.live.verdict === 'lose' && (row.live.excessN == null || liveSettled(row))) return 2
  if (row.backtest.verdict === 'lose') return 1
  return 0
}

/** 按组排列；大盘组保持后端顺序（仓位在前、择时在后），其余组按“上线跑输 → 回测跑输 → 其余”沉底，同档保持后端顺序。 */
export function sortRows(rows: SignalRow[]): SignalRow[] {
  return GROUP_ORDER.flatMap((key) => {
    const items = rows.filter((row) => row.group === key)
    if (key === 'market') return items
    return items.map((row, i) => ({ row, i })).sort((a, b) => sinkRank(a.row) - sinkRank(b.row) || a.i - b.i).map((x) => x.row)
  })
}

/** 推送格：可配置的行给开关；总开关关着时开关旁写明（不替用户打开总开关）。开关管的是整类择时推送：正式底部、顶部信号和进入观察 / 警戒区都算，估值档切换不受影响。 */
export function pushHint(row: SignalRow): string {
  if (!row.push.configurable) return ''
  if (!row.push.master) return '信号推送总开关没开（系统设置 → 推送），这里开着也不会推'
  return row.push.enabled
    ? '收盘后出现正式底部、顶部信号或进入观察 / 警戒区时推送，正式信号末尾附一行回测与上线表现；关掉后这些都不推送，估值档切换不受影响'
    : '正式底部、顶部信号和进入观察 / 警戒区都不推送；估值档切换不受影响'
}

/** 正式信号为 0 时的白话原因（择时信号明细用）。 */
export function zeroSignalReason(degradedDays: number): string {
  if (degradedDays > 0) {
    return `一次正式信号都没有，主要因为有 ${degradedDays.toLocaleString('zh-CN')} 个交易日缺数据（例如市场广度未回填）：缺数据的日子状态机不武装、不触发。补齐数据后会自动重算。`
  }
  return '历史上还没有触发过正式信号：这套规则设计上每年只有 1–3 次，冷清的年份可能一次都没有。'
}

// ---------- v7-W3：行可点（方案 2.1） ----------

/** 一行名称的去处：preset 有值时先把选股页的会话换成这个方案（选股页按会话恢复并选中它），再跳过去。 */
export type SignalRowLink = { href: string; preset?: string }

/** 今日候选指向内置方案。相同 subject 的其他信号不能代替它。 */
export function presetSignalRow(rows: SignalRow[], preset: string): SignalRow | undefined {
  return preset ? rows.find(row => row.group === 'screener' && row.subject === preset) : undefined
}

/**
 * 我的策略 → 策略编辑页；选股方案 → 选股页并选中该方案；仓位建议、择时信号 → 估值与温度计（两者的来源页）。
 * 个股事件类信号（告警、异动、资讯）没有单一去处，不做链接。
 */
export function signalRowLink(row: Pick<SignalRow, 'kind' | 'subject' | 'group'>): SignalRowLink | null {
  if (row.group === 'strategy' && row.subject) return { href: pageHref('strategy-edit', { key: row.subject }) }
  if (row.group === 'screener' && row.subject) return { href: pageHref('screener'), preset: row.subject }
  if (row.kind === 'position' || row.kind === 'timing') return { href: pageHref('valuation') }
  return null
}

/** 选股页会话换成某个内置方案：和选股页点方案卡一样，从默认条件出发叠加方案的条件，截面日期和 TopN 保留。 */
export function sessionWithPreset(session: ScreenerSession, init: ScreenerFilter, preset: { id: string; patch: Partial<ScreenerFilter> }): ScreenerSession {
  return { filter: { ...init, asOf: session.filter.asOf, ...preset.patch }, preset: preset.id, topN: session.topN }
}
