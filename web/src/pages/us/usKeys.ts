// v7-W2（方案 D8）：美股页的 F5——分时（1 分）/ 5 分与日 K 之间切换，回到上次看的分钟周期（默认分时）。
// 其余按键（↑↓、PageUp / PageDown、[ ]）走 ui/terminalKeys.ts。node --test 见 usKeys.test.mjs。
import type { USPeriod } from './USCharts'

export function usTogglePeriod(current: USPeriod, lastIntraday: USPeriod | null | undefined): USPeriod {
  if (current !== '1d') return '1d'
  return lastIntraday === '5m' ? '5m' : '1m'
}
