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

// 每次改条件都会生成新对象。渲染时就校验引用，防抖和请求期间都不能把旧行套上新标签。
export function currentResult<T extends { filters: object }>(result: T | null, filters: object): T | null {
  return result?.filters === filters ? result : null
}

export function priceDigits(kind: 'stock' | 'fund'): number {
  return kind === 'fund' ? 3 : 2
}

/**
 * 结果标题里“命中多少只”那一段。新装预备期间条件用到了还没有的数据（lacking 非空）时不出名单，
 * 这时不写“命中 0 只”（会被读成没有符合条件的），改写还差什么。
 */
export function screenerHitText(total: number, lacking?: string): string {
  return lacking ? '：还差完整的历史日线，暂时不出名单' : ` 命中 ${total.toLocaleString()} 只`
}
