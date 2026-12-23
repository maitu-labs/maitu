// 选股样本池是否太小（方案 11.4 / V5）：全市场个股约 5000 只，本地只回填了几只时，
// “没有符合条件的证券”是缺数据，而不是筛选条件太严。只看场内基金时样本本来就少，不判。
export const SCREENER_MIN_POOL = 1000

export function screenerPoolTooThin(universe: number, fundOnly: boolean): boolean {
  return !fundOnly && universe > 0 && universe < SCREENER_MIN_POOL
}

// 结果表为空时显示什么：查询还没返回（含首次进入页面、点方案后）是“正在筛选”，查询失败是“没筛出来”，
// 只有拿到结果且确实为空才说“没有符合条件”。
export type ScreenerEmptyKind = 'loading' | 'failed' | 'empty'

export function screenerEmptyKind(busy: boolean, hasData: boolean, error: string): ScreenerEmptyKind {
  if (busy || (!hasData && !error)) return 'loading'
  return hasData ? 'empty' : 'failed'
}
