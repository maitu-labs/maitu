/** 卖出比例按钮：1/4、1/2 按整手向下取（宁可少卖），全部就是全部可卖数量（可以带零股）。 */
export function sellFraction(sellable: number, fraction: number, lot = 100): number {
  if (!(sellable > 0)) return 0
  if (fraction >= 1) return sellable
  const step = lot > 0 ? lot : 100
  return Math.floor((sellable * fraction) / step + 1e-9) * step
}
