// 估值与温度计页（#/research/valuation）的纯函数：页内标签、地址参数解析与缺数据时的温度文案。
// v5 W9（方案 6.7）：原“估值与历史”页的图表并入“历史”标签。缺当天温度时的那句话与首页共用 temperature.ts 的 temperatureMissingLine（v7 H3）。

export const VALUATION_TABS = [
  { key: 'market', label: '估值雷达与市场广度' },
  { key: 'trend', label: '走势与信号' },
  { key: 'history', label: '历史' },
  { key: 'brief', label: '盘后投研简报' },
  { key: 'model', label: '算法推导' },
] as const

export type ValuationTab = (typeof VALUATION_TABS)[number]['key']

type Day = { date: string; tS: number | null }

/** 温度表盘与四维体检用哪一天：最新交易日算出来了用它，没算出来时用上一交易日（标明日期）；都没有时 null。 */
export function scoreDayFor<T extends Day>(last: T | undefined, prev: T | undefined): T | null {
  if (last?.tS != null) return last
  if (prev?.tS != null) return prev
  return null
}

/** 算法推导里温度算不出时的一行原因：“今日缺数据（缺全市场流通市值、融资买入额）”；后端没列缺项时用整句原因。 */
export function modelMissingReason(missing: readonly string[] | undefined, fallback: string): string {
  return missing?.length ? `今日缺数据（缺${missing.join('、')}）` : fallback
}

/** 从 hash 的查询串读页内标签、简报日期与修订号；未知标签回落到默认的“估值雷达与市场广度”。 */
export function readValuationRoute(hash: string): { tab: ValuationTab; date: string; revision: string } {
  const query = new URLSearchParams(hash.split('?')[1] ?? '')
  const date = query.get('date') ?? ''
  return {
    tab: VALUATION_TABS.find((item) => item.key === query.get('tab'))?.key ?? 'market',
    date: /^\d{4}-\d{2}-\d{2}$/.test(date) ? date : '',
    revision: query.get('revision') ?? '',
  }
}
