// DataTable 列显示偏好的纯逻辑（无 DOM 依赖，storage 读取可注入），行为测试见 dataTableColumns.test.mjs。
// 偏好以「隐藏列」存于 `${storageKey}:hidden`，这样之后新增的列默认可见；
// 旧版「可见列」偏好 `${storageKey}:columns` 读一次后迁移为隐藏列并删除。

export type StorageGetItem = (key: string) => string | null

// localStorage 在调用时才访问（放在 try 内），隐私模式等访问即抛错的环境按无偏好处理。
const browserGetItem: StorageGetItem = (key) => localStorage.getItem(key)

export function hiddenColumnsKey(storageKey: string): string {
  return `${storageKey}:hidden`
}

export function legacyColumnsKey(storageKey: string): string {
  return `${storageKey}:columns`
}

export function readHiddenColumns(storageKey: string, getItem: StorageGetItem = browserGetItem): Set<string> {
  try {
    const hidden = JSON.parse(getItem(hiddenColumnsKey(storageKey)) || 'null')
    if (Array.isArray(hidden)) return new Set(hidden)
  } catch { /* optional */ }
  return new Set<string>()
}

export function readLegacyVisibleColumns(storageKey: string, getItem: StorageGetItem = browserGetItem): string[] | undefined {
  try {
    const visible = JSON.parse(getItem(legacyColumnsKey(storageKey)) || 'null')
    return Array.isArray(visible) ? visible : undefined
  } catch { /* optional */
    return undefined
  }
}

/** 旧「可见列」偏好迁移：不在旧可见列表里的列并入隐藏集合。 */
export function withLegacyHidden(current: ReadonlySet<string>, columnKeys: readonly string[], legacyVisible: readonly string[]): Set<string> {
  const missing = columnKeys.filter((key) => !legacyVisible.includes(key))
  return new Set([...current, ...missing])
}

/** 实际展示的列：去掉隐藏列；全部被隐藏时保留第一列，表格不会变成空壳。 */
export function displayColumns<C extends { key: string; alwaysVisible?: boolean }>(columns: readonly C[], hidden: ReadonlySet<string>): readonly C[] {
  const active = columns.filter((column) => column.alwaysVisible || !hidden.has(column.key))
  return active.length > 0 ? active : columns.slice(0, 1)
}
