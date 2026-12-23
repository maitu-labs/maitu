// Q-LINK 纯逻辑：K 线可见日期区间 → 估值图 dataZoom 索引；十字光标日期 → 估值图索引。
// 日期数组按升序（YYYY-MM-DD 字符串可直接比较）。

export type ValuationZoom = { startValue: number; endValue: number }
export type ValuationFollowAction = { type: 'hideTip' } | { type: 'updateAxisPointer'; currTrigger: 'leave' }

// valuationZoomRange 返回估值图的 startValue/endValue（索引）。
// 区间超出估值图范围时裁剪到边界；完全不重叠（含落在交易日空隙）时返回 null，调用方保持原缩放。
export function valuationZoomRange(visible: { from: string; to: string } | null, dates: string[]): ValuationZoom | null {
  if (!visible || !Array.isArray(dates) || dates.length === 0) return null
  const { from, to } = visible
  if (typeof from !== 'string' || typeof to !== 'string' || from > to) return null
  // 第一个 >= from 的索引
  let lo = 0
  let hi = dates.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (dates[mid] < from) lo = mid + 1
    else hi = mid
  }
  const start = lo
  // 最后一个 <= to 的索引
  lo = 0
  hi = dates.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (dates[mid] <= to) lo = mid + 1
    else hi = mid
  }
  const end = lo - 1
  if (start > end) return null
  return { startValue: start, endValue: end }
}

// valuationCrosshairIndex 取 <= date 的最后一个交易日（RL2：周/月 K 线日期是周/月末，
// 可能落在非交易日）；早于首个交易日或入参无效返回 null，调用方隐藏提示。
export function valuationCrosshairIndex(date: string | null, dates: string[]): number | null {
  if (!date || !Array.isArray(dates) || dates.length === 0) return null
  let lo = 0
  let hi = dates.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (dates[mid] <= date) lo = mid + 1
    else hi = mid
  }
  return lo > 0 ? lo - 1 : null
}

// isDailyOrHigher 判定「日线及以上」：日/周/月线参与估值联动，分时与分钟线不参与。
export function isDailyOrHigher(interval: string): boolean {
  return interval === '1d' || interval === '1w' || interval === '1M'
}

// planValuationFollow 决定跟随开关/option 重建时估值图的动作：
// 仅在 true→false 转换时复位全量区间（RL3）；开启时按最近可见区间重新对齐；关闭期间保持用户独立缩放。
export function planValuationFollow(prevEnabled: boolean, enabled: boolean): 'reset' | 'align' | 'none' {
  if (prevEnabled && !enabled) return 'reset'
  if (enabled) return 'align'
  return 'none'
}

// RM2：关闭跟随（true→false）时除复位缩放外，还要清掉估值图上残留的提示框与轴指针，
// 否则复位后提示框仍显示复位前的旧值。返回应执行的 dispatchAction 列表（空数组表示无附加动作）。
export function valuationFollowPlan(prevEnabled: boolean, enabled: boolean): { action: 'reset' | 'align' | 'none'; actions: ValuationFollowAction[] } {
  const action = planValuationFollow(prevEnabled, enabled)
  const actions: ValuationFollowAction[] = action === 'reset' ? [{ type: 'hideTip' }, { type: 'updateAxisPointer', currTrigger: 'leave' }] : []
  return { action, actions }
}
