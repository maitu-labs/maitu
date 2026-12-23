// v4 P3 交互组件的纯函数（Switch / Segmented / FilePicker / HelpTip / ? 键 / 即时生效设置），可在 Node 里测试。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法，不 import 任何 TSX）。

// ---- Segmented：方向键在可用选项间循环移动 ----

/** 从 current 出发按 delta（±1）找下一个可用选项的下标；Home / End 用 delta = 'first' / 'last'。全部不可用时返回 -1。 */
export function nextEnabledIndex(disabled: boolean[], current: number, delta: 1 | -1 | 'first' | 'last'): number {
  const n = disabled.length
  if (n === 0 || disabled.every(Boolean)) return -1
  if (delta === 'first') return disabled.findIndex((d) => !d)
  if (delta === 'last') return n - 1 - [...disabled].reverse().findIndex((d) => !d)
  let i = current < 0 ? (delta === 1 ? -1 : 0) : current
  for (let step = 0; step < n; step++) {
    i = (i + delta + n) % n
    if (!disabled[i]) return i
  }
  return -1
}

/** 方向键 → 移动量；其他键返回 null。 */
export function segKeyDelta(key: string): 1 | -1 | 'first' | 'last' | null {
  switch (key) {
    case 'ArrowRight': case 'ArrowDown': return 1
    case 'ArrowLeft': case 'ArrowUp': return -1
    case 'Home': return 'first'
    case 'End': return 'last'
    default: return null
  }
}

/** 单选组的 Tab 停留点：选中项；没有选中项时第一个可用项（roving tabindex）。 */
export function segTabStop(values: string[], disabled: boolean[], value: string | null | undefined): number {
  const at = values.indexOf(value ?? '')
  if (at >= 0 && !disabled[at]) return at
  return disabled.findIndex((d) => !d)
}

// ---- FilePicker：中文文件名摘要与类型校验 ----

export function fileSizeText(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

/** 已选文件的一行摘要：未选时返回占位文字；一个文件写“名称（大小）”；多个写“N 个文件，共 X”。 */
export function fileSummary(files: { name: string; size: number }[] | null | undefined, placeholder = '未选择文件'): string {
  if (!files || files.length === 0) return placeholder
  if (files.length === 1) return `${files[0].name}（${fileSizeText(files[0].size)}）`
  return `${files.length} 个文件，共 ${fileSizeText(files.reduce((sum, f) => sum + f.size, 0))}`
}

/** 按 input[accept] 的写法校验文件：支持 .json 扩展名、image/* 通配与精确 MIME；accept 为空时都接受。 */
export function acceptsFile(file: { name: string; type?: string }, accept: string | undefined): boolean {
  const rules = (accept ?? '').split(',').map((s) => s.trim().toLowerCase()).filter(Boolean)
  if (rules.length === 0) return true
  const name = file.name.toLowerCase()
  const type = (file.type ?? '').toLowerCase()
  return rules.some((rule) => {
    if (rule.startsWith('.')) return name.endsWith(rule)
    if (rule.endsWith('/*')) return type.startsWith(rule.slice(0, -1))
    return type === rule
  })
}

/** 被拒文件的中文原因。 */
export function rejectReason(file: { name: string; size: number; type?: string }, accept?: string, maxBytes?: number): string | null {
  if (!acceptsFile(file, accept)) return `不支持“${file.name}”：只能选 ${(accept ?? '').split(',').map((s) => s.trim()).filter(Boolean).join('、')} 文件`
  if (maxBytes != null && file.size > maxBytes) return `“${file.name}”太大（${fileSizeText(file.size)}），上限 ${fileSizeText(maxBytes)}`
  return null
}

// ---- HelpTip：浮层定位 ----

export type Rect = { top: number; left: number; bottom: number; right: number; width: number; height: number }

/**
 * 浮层放在按钮下方、与按钮右对齐；下方放不下时翻到上方；左右夹在视口 margin 以内。
 * 返回 fixed 定位的 top / left（像素）。
 */
export function placePopover(anchor: Rect, pop: { width: number; height: number }, viewport: { width: number; height: number }, gap = 6, margin = 16): { top: number; left: number; side: 'below' | 'above' } {
  const maxLeft = Math.max(margin, viewport.width - margin - pop.width)
  const left = Math.min(Math.max(anchor.right - pop.width, margin), maxLeft)
  const below = anchor.bottom + gap
  if (below + pop.height <= viewport.height - margin || anchor.top - gap - pop.height < margin) {
    return { top: Math.max(margin, Math.min(below, viewport.height - margin - pop.height)), left, side: 'below' }
  }
  return { top: anchor.top - gap - pop.height, left, side: 'above' }
}

// ---- ? 键：打开帮助中心（onboarding/OnboardingTopbar） ----

export type HotkeyEvent = { key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean; isComposing?: boolean; defaultPrevented?: boolean; editable: boolean; dialogOpen: boolean }

/** ? 打开快捷键与帮助面板：输入框里、组合键、输入法组字中、已有弹窗时都不响应。 */
export function isHelpHotkey(e: HotkeyEvent): boolean {
  if (e.key !== '?' || e.ctrlKey || e.metaKey || e.altKey || e.isComposing || e.defaultPrevented) return false
  return !e.editable && !e.dialogOpen
}

// ---- 即时生效设置：JSON Merge Patch ----

/** “news.notify.perMinute” + 4 → {news:{notify:{perMinute:4}}}（PATCH /api/config 的请求体）。 */
export function mergePatchFor(path: string, value: unknown): Record<string, unknown> {
  const keys = path.split('.').filter(Boolean)
  if (keys.length === 0) throw new Error('设置项路径不能为空')
  if (value === null || value === undefined) throw new Error('即时生效的设置不支持清空（null）')
  const root: Record<string, unknown> = {}
  let node = root
  keys.forEach((key, i) => {
    if (i === keys.length - 1) node[key] = value
    else node = (node[key] = {}) as Record<string, unknown>
  })
  return root
}

/** 按点分路径读配置里的值，读不到返回 undefined。 */
export function readPath(obj: unknown, path: string): unknown {
  let node = obj
  for (const key of path.split('.').filter(Boolean)) {
    if (node == null || typeof node !== 'object') return undefined
    node = (node as Record<string, unknown>)[key]
  }
  return node
}

/** 即时生效后的提示文字：布尔写“已开启 / 已关闭”，其他写“已改为 …”。 */
export function changeMessage(label: string, value: unknown, valueText?: string): string {
  if (typeof value === 'boolean') return `${value ? '已开启' : '已关闭'}：${label}`
  return `${label}已改为 ${valueText ?? (Array.isArray(value) ? `${value.length} 项` : String(value))}`
}

/** 撤销窗口（毫秒），方案 7.10 / 决策 D5：5 秒。 */
export const UNDO_WINDOW_MS = 5000

/**
 * 列表类设置的开关（例如资讯源）：on 为 true 时加入（保持原顺序、不重复），false 时移除。
 * 撤销时用“当时的最新列表”再调一次（useConfigPatch 的 undoValue），只恢复这一项。
 */
export function toggleInList<T>(list: readonly T[] | null | undefined, item: T, on: boolean): T[] {
  const base = (list ?? []).filter((x) => x !== item)
  return on ? [...base, item] : base
}

// v4 P18（复评 P2-12）：设置页的时间与日期框不用浏览器原生 time/date（会随浏览器语言显示成“05:30 PM”“01/01/2005”），
// 统一 24 小时制 HH:MM 与 YYYY-MM-DD。下面两个函数把手输的写法规整成标准格式；写法不对返回 null（不保存，框标红）。

/** “9:5”“0930”“17.30”“17：30” → “09:05”“09:30”“17:30”；空串原样返回；不合法返回 null。 */
export function normalizeHHMM(raw: string): string | null {
  const s = raw.trim().replace(/[：.．]/g, ':')
  if (s === '') return ''
  let h: number, m: number
  const colon = /^(\d{1,2}):(\d{1,2})$/.exec(s)
  const digits = /^(\d{3,4})$/.exec(s)
  if (colon) { h = Number(colon[1]); m = Number(colon[2]) }
  else if (digits) { h = Number(s.slice(0, s.length - 2)); m = Number(s.slice(-2)) }
  else if (/^\d{1,2}$/.test(s)) { h = Number(s); m = 0 }
  else return null
  if (h > 23 || m > 59) return null
  return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`
}

/** “2005/1/1”“2005.1.1”“20050101”“2005年1月1日” → “2005-01-01”；空串原样返回；不是真实日期返回 null。 */
export function normalizeYMD(raw: string): string | null {
  const s = raw.trim().replace(/[年月/.．]/g, '-').replace(/日$/, '')
  if (s === '') return ''
  const parts = /^(\d{4})-(\d{1,2})-(\d{1,2})$/.exec(s) ?? /^(\d{4})(\d{2})(\d{2})$/.exec(s)
  if (!parts) return null
  const [y, m, d] = [Number(parts[1]), Number(parts[2]), Number(parts[3])]
  const date = new Date(Date.UTC(y, m - 1, d))
  if (date.getUTCFullYear() !== y || date.getUTCMonth() !== m - 1 || date.getUTCDate() !== d) return null
  return `${parts[1]}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`
}
