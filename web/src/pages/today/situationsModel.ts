// T2 首页“今天哪些股票有情况”的纯函数（单测覆盖）。数据来自 /api/home/situations；
// reason / anomaly / boardText 是第三方文本，这里只拼进纯文本，由 React 转义渲染。
import type { Situations, SituationItem, StockSituations } from '../../api/types'
import type { KlineMarker } from '../../kline/kline'
import { moneyText } from './todayModel.ts'

/** 是否用新卡片替换原来的“盘中异动”：接口可用且至少有一行。 */
export function situationsReady(d: Situations | null | undefined): d is Situations {
  return !!d && d.available && (d.items ?? []).length > 0
}

/** 第一行结论：“涨停 56 · 炸板 12 · 跌停 3 · 最高 5 板”；摘要里缺省的项（没有这类数据）不写，不用 0 冒充。 */
export function situationsConclusion(d: Situations): string {
  const s = d.summary ?? {}
  const parts: string[] = []
  if (s.limitUp != null) parts.push(`涨停 ${s.limitUp}`)
  if (s.limitBreak != null) parts.push(`炸板 ${s.limitBreak}`)
  if (s.limitDown != null) parts.push(`跌停 ${s.limitDown}`)
  if (s.maxBoard != null && s.maxBoard > 1) parts.push(`最高 ${s.maxBoard} 板`)
  if (s.unusual) parts.push(`另有异动 ${s.unusual} 只`)
  const head = d.today ? '' : `${(d.day ?? '').slice(5)} 收盘：`
  return head + parts.join(' · ')
}

/** 封板率与晋级率一行：“封板率 75% · 晋级率 二板 35% · 三板 20%”；数据源没给的项不写，全都没有时为空串。 */
export function situationsRates(d: Situations): string {
  const s = d.summary ?? {}
  const pct = (x: number) => `${Math.round(x * 100)}%`
  const parts: string[] = []
  if (s.sealRate != null) parts.push(`封板率 ${pct(s.sealRate)}`)
  const promo = ([['二板', s.promotion2], ['三板', s.promotion3], ['四板', s.promotion4], ['五板+', s.promotion5Plus]] as const)
    .filter(([, v]) => v != null).map(([k, v]) => `${k} ${pct(v as number)}`)
  if (promo.length) parts.push(`晋级率 ${promo.join(' · ')}`)
  return parts.join('；')
}

/** 封单：“封单 1 亿（峰值 4 亿）”；只有峰值时“封单峰值 4 亿”；都没有时为空串。 */
export function sealText(it: SituationItem): string {
  const now = it.sealAmount != null && it.sealAmount > 0 ? it.sealAmount : null
  const peak = it.maxSealAmount != null && it.maxSealAmount > 0 ? it.maxSealAmount : null
  if (now != null && peak != null && peak > now * 1.05) return `封单 ${moneyText(now)}（峰值 ${moneyText(peak)}）`
  if (now != null) return `封单 ${moneyText(now)}`
  if (peak != null) return `封单峰值 ${moneyText(peak)}`
  return ''
}

/** 第二行（行内）：几天几板 · 封单 1.2 亿（峰值 3 亿） · 原因。只有实际给出的项才写。 */
export function situationDetail(it: SituationItem): string {
  const parts: string[] = []
  if (it.boardText) parts.push(it.boardText)
  const seal = sealText(it)
  if (seal) parts.push(seal)
  const why = it.reason || it.anomaly || it.unusual
  if (why) parts.push(why)
  return parts.join(' · ')
}

/** 悬停全文：原因、异动原因、通达信异动各一行。 */
export function situationTitle(it: SituationItem): string {
  return [it.reason && `原因：${it.reason}`, it.anomaly && it.anomaly !== it.reason && `异动原因：${it.anomaly}`, it.unusual && `盘中异动：${it.unusual}`]
    .filter(Boolean).join('\n')
}

/**
 * 行的悬停（v7-W7，T3 核实第 15 节 P2 第 5 项）：先写几天几板与封单，再逐行写原因、异动原因、盘中异动，每段原文只出现一次。
 * 以前是 situationTitle 加 situationDetail：明细行末尾又带一遍原因（没有涨停原因时是异动原因全文），同一段话写了两遍。
 */
export function situationHover(it: SituationItem): string {
  const head = [it.boardText, sealText(it)].filter(Boolean).join(' · ')
  return [head, situationTitle(it)].filter(Boolean).join('\n')
}

export const SITUATION_TAG_CLASS: Record<string, string> = { up: 'tag-up', down: 'tag-down', break: 'tag-warn', unusual: 'tag-info' }

const COLLAPSED_QUOTA: Record<string, number> = { up: 4, down: 2, break: 1, unusual: 1 }

/** 收起时显示哪几行：自选和持仓先，再按类别配额（涨停 4、跌停 2、炸板 1、异动 1），不够再按原顺序补；保持原顺序。 */
export function collapsedSituations(items: SituationItem[], n: number): SituationItem[] {
  if (items.length <= n) return items
  const picked = new Set<number>()
  items.forEach((it, i) => { if (it.mine && picked.size < n) picked.add(i) })
  const used: Record<string, number> = {}
  items.forEach((it, i) => {
    if (picked.size >= n || picked.has(i) || (used[it.kind] ?? 0) >= (COLLAPSED_QUOTA[it.kind] ?? 0)) return
    used[it.kind] = (used[it.kind] ?? 0) + 1
    picked.add(i)
  })
  items.forEach((_, i) => { if (picked.size < n) picked.add(i) })
  return items.filter((_, i) => picked.has(i))
}

/** “我的”筛选。 */
export function filterSituations(items: SituationItem[], mineOnly: boolean): SituationItem[] {
  return mineOnly ? items.filter((it) => it.mine) : items
}

// ---- 看盘页：个股近 30 天的涨跌停与异动原因 ----

export type StockSituationLine = { date: string; label: string; text: string }

/** 按日期倒序合并池子与异动原因：“12-16 涨停 3天2板” + 原因（第三方文本）。同一天的池子与异动原因各一行。 */
export function stockSituationLines(d: StockSituations | null | undefined): StockSituationLine[] {
  if (!d?.available) return []
  const out: StockSituationLine[] = []
  for (const p of d.pools) out.push({ date: p.date, label: [p.text, p.boardText].filter(Boolean).join(' '), text: p.reason ?? '' })
  for (const a of d.anomalies) out.push({ date: a.date, label: ['异动', a.time?.slice(0, 5), a.tag].filter(Boolean).join(' '), text: a.reason })
  return out.sort((x, y) => (x.date === y.date ? 0 : x.date < y.date ? 1 : -1))
}

/** K 线标记：每天一个（涨停 / 跌停 / 炸板优先，其次异动）。原因全文放 detail：只有 ECharts K 线的提示框会显示（转义渲染），LWC K 线只画 text。 */
export function stockSituationMarkers(d: StockSituations | null | undefined): KlineMarker[] {
  const byDate = new Map<string, { text: string; details: string[] }>()
  for (const line of stockSituationLines(d)) {
    const cur = byDate.get(line.date) ?? { text: '', details: [] }
    const head = line.label.split(' ')[0]
    if (!cur.text || (cur.text === '异动' && head !== '异动')) cur.text = head
    if (cur.details.length < 4) cur.details.push(`${line.label}${line.text ? `：${line.text}` : ''}`)
    byDate.set(line.date, cur)
  }
  return [...byDate].map(([date, v]) => ({ date, side: 'sell' as const, text: v.text, detail: `${date} ${v.details.join('；')}` }))
}

/**
 * “展开”按钮的字（v7 W1，S25 盘中复评）：接口只给前 N 只（items）时说清楚是前 N 只、一共多少只，不写“展开全部 N 只”
 * （12-21 盘中按钮写“展开全部 55 只”，当天其实有 182 只有情况）。“我的”只看自己的股票，后端把它们排在前面，写“全部”。
 */
export function situationsMoreLabel(shown: number, listed: number, total: number | undefined, mineOnly: boolean): string {
  if (!mineOnly && total != null && total > listed) return `展开前 ${shown} 只（共 ${total} 只）`
  return `展开全部 ${shown} 只`
}
