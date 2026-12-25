// 告警铃铛的状态合并纯逻辑（无 DOM / 网络依赖），行为测试见 priceAlertsModel.test.mjs。
import type { AlertWatchStatus, CompositeAlert, PriceAlertLog } from './api'
import type { ConfirmOptions } from './ui/Feedback'

/**
 * 初次加载的监控状态快照：已经收到过 SSE 暂停/恢复事件的主题以事件为准（快照可能比事件旧），
 * 快照只补齐其余主题。seenTopics 在调用时读取，调用方随后用 mergeWatchSnapshot 合并。
 */
export function watchSnapshot(items: AlertWatchStatus[], seenTopics: ReadonlySet<string>): Record<string, AlertWatchStatus> {
  return Object.fromEntries(items.filter((item) => !seenTopics.has(item.topic)).map((item) => [item.topic, item]))
}

/** 快照与当前状态合并：当前状态（SSE 推送）覆盖快照。 */
export function mergeWatchSnapshot(snapshot: Record<string, AlertWatchStatus>, current: Record<string, AlertWatchStatus>): Record<string, AlertWatchStatus> {
  return { ...snapshot, ...current }
}

/**
 * 重连后补拉的触发日志里，找出断线空窗内漏推的条目：id 须同时大于补拉发起时的基线
 * 与当前已见的最大 id（补拉期间 SSE 可能已推送），按 id 升序返回。
 */
export function missedAlertLogs(items: PriceAlertLog[], baseline: number, lastSeenId: number): PriceAlertLog[] {
  return items.filter((item) => item.id > baseline && item.id > lastSeenId).sort((a, b) => a.id - b.id)
}

export async function deleteCompositeRule(
  rule: Pick<CompositeAlert, 'id' | 'name'>,
  confirm: (options: ConfirmOptions) => Promise<boolean>,
  remove: (id: number) => Promise<unknown>,
) {
  const ok = await confirm({
    title: '删除复合告警',
    message: `确认删除「${rule.name}」及其全部条件？删除后不可恢复。`,
    confirmText: '删除告警',
    danger: true,
  })
  if (!ok) return false
  await remove(rule.id)
  return true
}
