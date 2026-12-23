// v4 P7：不走 PATCH /api/config 的设置项（机器人推送开关、功能模块、数据维护、AI 启用、本机界面偏好）的“即时生效 + 5 秒撤销”。
// 与 hooks/useConfigPatch 同一套口径（决策 D5）：成功提示“已开启 · 撤销”，撤销 = 用旧值再写一次，撤销失败明确提示；
// 写入失败返回 false，调用方把控件回滚到旧值。纯函数（toast 由调用方注入），可在 Node 里测试。
import { changeMessage, UNDO_WINDOW_MS } from '../ui/controlsModel.ts'
import { readStorage, writeStorage, type StorageArea, type StorageLike } from '../safeStorage.ts'

export type InstantToast = {
  success: (message: string, options?: { durationMs?: number; action?: { label: string; onClick: () => void } }) => void
  info: (message: string) => void
  error: (message: string) => void
}

export type InstantChange<T> = {
  /** 设置项名称（提示里用），例如“每日收盘简报”。 */
  label: string
  value: T
  previous: T
  /** 非布尔值的显示文字，例如“仅手动”。 */
  valueText?: string
  /** 写入新值（失败时抛错，错误信息直接给用户看）。 */
  apply: (value: T) => Promise<void>
  /** 撤销时写回的值；列表类设置按“当时的最新值”计算，默认 previous。 */
  undoValue?: () => T
  /** 撤销写入，默认与 apply 相同。 */
  revert?: (value: T) => Promise<void>
  /** 撤销成功后（例如刷新页面状态）。 */
  onUndone?: () => void
  /** 自定义成功提示（默认“已开启：…” / “…已改为 …”）。 */
  message?: string
}

export const errorText = (error: unknown): string => (error instanceof Error ? error.message : String(error))

/** 写入并给出带“撤销”的提示；返回是否写入成功。 */
export async function applyInstant<T>(change: InstantChange<T>, toast: InstantToast): Promise<boolean> {
  try {
    await change.apply(change.value)
  } catch (error) {
    toast.error(`没有保存：${errorText(error)}`)
    return false
  }
  const undo = async () => {
    const back = change.undoValue ? change.undoValue() : change.previous
    try {
      await (change.revert ?? change.apply)(back)
      change.onUndone?.()
      toast.info(`已撤销：${change.label}`)
    } catch (error) {
      toast.error(`撤销没有成功（${errorText(error)}），请手动改回“${change.label}”`)
    }
  }
  toast.success(change.message ?? changeMessage(change.label, change.value, change.valueText), {
    durationMs: UNDO_WINDOW_MS,
    action: { label: '撤销', onClick: () => { void undo() } },
  })
  return true
}

// ---- v5 W10（D2c）：设置页顶部常驻的“改了就生效”提示，改成第一次修改时弹一次 ----

export const FIRST_CHANGE_KEY = 'mt-settings-first-change-hint'
export const FIRST_CHANGE_TEXT = '设置改了就生效，提示里 5 秒内可以撤销；只有网络、AI 密钥和登录口令要点“保存”。'

/** 这个浏览器里第一次改设置时调用 show 一次并记住；以后不再弹。返回这次是否弹了。 */
export function firstChangeHint(show: (text: string) => void, storage: StorageArea | StorageLike = 'local'): boolean {
  if (readStorage(FIRST_CHANGE_KEY, storage) === '1') return false
  writeStorage(FIRST_CHANGE_KEY, '1', storage)
  show(FIRST_CHANGE_TEXT)
  return true
}
