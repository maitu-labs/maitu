// 右上角轻提示的纵向位置（v8 G7 P2-10）。纯函数，测试见 feedbackPlacement.test.mjs。

/** 平时的位置：顶栏下面。 */
export const TOAST_TOP_PX = 64
/** 提示通常的高度范围：待修复横幅在这个范围以下时碰不到，不用让。 */
const TOAST_REACH_PX = 160
const GAP_PX = 8

/** 页面上有待修复横幅、又会被轻提示盖住（右端的“修复全部”“详情”）时，挪到横幅下面；没有横幅、横幅已滚出去时在原位。 */
export function toastTop(banner: { top: number; bottom: number } | null | undefined): number {
  if (!banner || banner.bottom <= TOAST_TOP_PX || banner.top >= TOAST_TOP_PX + TOAST_REACH_PX) return TOAST_TOP_PX
  return Math.round(banner.bottom) + GAP_PX
}
