// 站内要说一句、又不是资讯的提示（目前只有“没推送到…”）：和资讯弹出放在同一摞悬浮条里（NotificationCenter），
// 位置跟着用户选的“弹出位置”，并让开首页市场概况、现价、五档这些关键数字，不占文档流。

/** text 一行放不下时省略，全文在悬停里；href 是点进去的站内地址，action 是右侧的链接文字。 */
export type BarNotice = { text: string; href: string; action: string }

/** 停留时间：比资讯的 3 秒长，要读完并决定点不点；悬停、标签页在后台时暂停。 */
export const BAR_NOTICE_MS = 12_000

type Listener = (notice: BarNotice) => void
let listener: Listener | null = null

/** NotificationCenter 挂载时登记；返回注销函数。 */
export function onBarNotice(next: Listener): () => void {
  listener = next
  return () => { if (listener === next) listener = null }
}

/** 显示一条；没有地方显示时返回 false，由调用方换成右上角的轻提示。 */
export function showBarNotice(notice: BarNotice): boolean {
  if (!listener) return false
  listener(notice)
  return true
}
