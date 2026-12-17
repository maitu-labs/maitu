// T2 首页“今天哪些股票有情况”的纯函数（单测覆盖）。数据来自 /api/home/situations；
// reason / anomaly / boardText 是第三方文本，这里只拼进纯文本，由 React 转义渲染。
import type { Situations, SituationItem } from '../../api/types'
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

/** 第二行（行内）：几天几板 · 封单 1.2 亿 · 原因。只有实际给出的项才写。 */
export function situationDetail(it: SituationItem): string {
  const parts: string[] = []
  if (it.boardText) parts.push(it.boardText)
  if (it.sealAmount != null && it.sealAmount > 0) parts.push(`封单 ${moneyText(it.sealAmount)}`)
  const why = it.reason || it.anomaly || it.unusual
  if (why) parts.push(why)
  return parts.join(' · ')
}

/** 悬停全文：原因、异动原因、通达信异动各一行。 */
export function situationTitle(it: SituationItem): string {
  return [it.reason && `原因：${it.reason}`, it.anomaly && it.anomaly !== it.reason && `异动原因：${it.anomaly}`, it.unusual && `盘中异动：${it.unusual}`]
    .filter(Boolean).join('\n')
}

export const SITUATION_TAG_CLASS: Record<string, string> = { up: 'tag-up', down: 'tag-down', break: 'tag-warn', unusual: 'tag-info' }

/** “我的”筛选。 */
export function filterSituations(items: SituationItem[], mineOnly: boolean): SituationItem[] {
  return mineOnly ? items.filter((it) => it.mine) : items
}
