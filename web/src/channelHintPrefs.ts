// 渠道提示的“不再提示”：按“功能 → 关掉时的原因”记在这个浏览器里。原因变了（例如从没配置变成已停用）会重新出现。
// 设告警弹窗和规则表是同一个功能（alert），点一次两处都消失；别的标签页通过 storage 事件跟上。
import { readStorage, writeStorage, type StorageLike } from './safeStorage.ts'

export const HINT_DISMISS_KEY = 'mt-channel-hint-dismissed'
const HINT_SCOPE_KEY = 'mt-channel-hint-scope'
const listeners = new Set<() => void>()

function readMap(key: string, storage: 'local' | 'session' | StorageLike): Record<string, string> {
  try {
    const value: unknown = JSON.parse(readStorage(key, storage) ?? '{}')
    return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, string> : {}
  } catch {
    return {}
  }
}

export function hintDismissed(feature: string, reason: string, storage: 'local' | StorageLike = 'local'): boolean {
  return readMap(HINT_DISMISS_KEY, storage)[feature] === reason
}

export function dismissHint(feature: string, reason: string, storage: 'local' | StorageLike = 'local'): void {
  writeStorage(HINT_DISMISS_KEY, JSON.stringify({ ...readMap(HINT_DISMISS_KEY, storage), [feature]: reason }), storage)
  for (const listener of listeners) listener()
}

/** 恢复正常后忘掉“不再提示”：以后再坏是新情况，要重新提示。 */
export function clearHintDismissed(feature: string, storage: 'local' | StorageLike = 'local'): void {
  const { [feature]: reason, ...rest } = readMap(HINT_DISMISS_KEY, storage)
  if (reason === undefined) return
  writeStorage(HINT_DISMISS_KEY, JSON.stringify(rest), storage)
  for (const listener of listeners) listener()
}

export function subscribeHintDismissed(listener: () => void): () => void {
  const onStorage = (e: StorageEvent) => { if (e.key === HINT_DISMISS_KEY || e.key === null) listener() }
  listeners.add(listener)
  window.addEventListener('storage', onStorage)
  return () => { listeners.delete(listener); window.removeEventListener('storage', onStorage) }
}

/**
 * 同一个功能有很多条目时（多条策略都开着监控）只在一条上提示：这次打开浏览器后第一条显示提示的占住，其余不显示；
 * 原因变了重新占。存 sessionStorage，下次打开再从头来，不会因为那条策略删了就永远不提示。
 */
export function claimHintScope(feature: string, reason: string, scope: string, storage: 'session' | StorageLike = 'session'): boolean {
  const key = `${feature}:${reason}`
  const map = readMap(HINT_SCOPE_KEY, storage)
  if (map[key]) return map[key] === scope
  writeStorage(HINT_SCOPE_KEY, JSON.stringify({ ...map, [key]: scope }), storage)
  return true
}
