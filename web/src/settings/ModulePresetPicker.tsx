// WP-21：场景工作模式预设。新手引导第 1 步与「插件与模块」页模块区共用。
// 只展示与回调：真正保存由调用方决定（引导里改草稿、下一步时保存；插件页直接走 PUT /api/modules）。
import { useState } from 'react'
import { Undo2, WandSparkles } from 'lucide-react'
import {
  MODULE_PRESETS,
  applyModulePreset,
  matchModulePreset,
  modulePresetDiff,
  modulePresetPluginHints,
  sameModuleSwitches,
  withModuleDefaults,
  type ModuleDef,
  type ModulePreset,
  type ModulePresetDiff,
} from '../moduleCatalog'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e)) || '未知错误'

type Labeler = (def: ModuleDef) => string

function ModuleList({ title, items, label, tone }: { title: string; items: ModuleDef[]; label: Labeler; tone: 'on' | 'off' }) {
  return (
    <div className="min-w-0">
      <div className={`text-[11px] font-semibold ${tone === 'on' ? 'text-[var(--ok)]' : 'text-[var(--ink-3)]'}`}>
        {title}（{items.length}）
      </div>
      {items.length ? (
        <ul className="mt-1 mb-0 list-none space-y-0.5 p-0 text-xs text-[var(--ink)]">
          {items.map((def) => (
            <li key={def.key}>
              {tone === 'on' ? '＋ ' : '－ '}
              {label(def)}
            </li>
          ))}
        </ul>
      ) : (
        <div className="mt-1 text-xs text-[var(--ink-3)]">无</div>
      )}
    </div>
  )
}

export type ModulePresetPreviewProps = {
  preset: ModulePreset
  diff: ModulePresetDiff
  onConfirm: () => void
  onCancel: () => void
  busy?: boolean
  error?: string
  /** 确认按钮旁的补充说明，例如「点击下一步时保存」。 */
  note?: string
  label?: Labeler
}

/** 应用前的变更预览：列出将开启 / 将关闭的模块，确认后才生效。无变化时确认按钮不可用。 */
export function ModulePresetPreview({ preset, diff, onConfirm, onCancel, busy, error, note, label = (def) => def.label }: ModulePresetPreviewProps) {
  const changed = diff.turnOn.length + diff.turnOff.length
  const hints = modulePresetPluginHints(diff)
  return (
    <div role="region" aria-label={`预设「${preset.label}」变更预览`} className="space-y-3 rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-3">
      <div className="text-xs font-semibold text-[var(--ink)]">
        {changed ? `应用「${preset.label}」将调整 ${changed} 个模块：` : `当前设置已与「${preset.label}」一致，无需调整。`}
      </div>
      {changed > 0 && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <ModuleList title="将开启" items={diff.turnOn} label={label} tone="on" />
          <ModuleList title="将关闭" items={diff.turnOff} label={label} tone="off" />
        </div>
      )}
      {hints.length > 0 && (
        <ul className="m-0 list-none space-y-0.5 p-0 text-[11px] text-[var(--ink-3)]">
          {hints.map((hint) => <li key={hint}>{hint}</li>)}
        </ul>
      )}
      <p className="m-0 text-[11px] text-[var(--ink-3)]">
        只切换模块开关，不安装插件、不删除数据；应用后仍可逐项调整或撤销。{note}
      </p>
      {error && <p className="error m-0" role="alert">{error}</p>}
      <div className="flex flex-wrap items-center justify-end gap-2">
        <button type="button" className="btn btn-ghost text-xs" onClick={onCancel}>
          取消
        </button>
        <button type="button" className="btn btn-primary text-xs" disabled={busy || changed === 0} onClick={onConfirm}>
          {busy ? '正在应用…' : '确认应用'}
        </button>
      </div>
    </div>
  )
}

export type ModulePresetPickerProps = {
  /** 当前模块开关（可以是后端原始返回，内部按生效值比较）。 */
  modules: Record<string, boolean>
  /** 应用新的整套开关；抛错时留在预览里显示原因。撤销也通过它写回应用前的开关。 */
  onApply: (next: Record<string, boolean>) => Promise<void> | void
  note?: string
  label?: Labeler
  className?: string
}

/** 3 个场景预设按钮 + 应用前变更预览 + 撤销本次预设。 */
export function ModulePresetPicker({ modules, onApply, note, label, className = '' }: ModulePresetPickerProps) {
  const [selected, setSelected] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [undo, setUndo] = useState<{ label: string; previous: Record<string, boolean>; applied: Record<string, boolean> } | null>(null)

  const current = matchModulePreset(modules)
  const preset = MODULE_PRESETS.find((item) => item.key === selected) ?? null
  // 应用预设后又手动改过开关时不再提供撤销，避免把这些手动改动一并回退。
  const canUndo = !!undo && sameModuleSwitches(modules, undo.applied)

  const choose = (key: string) => {
    setError('')
    setSelected((prev) => (prev === key ? null : key))
  }

  const confirm = async () => {
    if (!preset) return
    const previous = withModuleDefaults(modules)
    setBusy(true)
    setError('')
    try {
      const applied = applyModulePreset(modules, preset)
      await onApply(applied)
      setUndo({ label: preset.label, previous, applied })
      setSelected(null)
    } catch (e) {
      setError(`应用预设失败：${errorText(e)}`)
    } finally {
      setBusy(false)
    }
  }

  const revert = async () => {
    if (!undo || !canUndo) return
    setBusy(true)
    setError('')
    try {
      await onApply(undo.previous)
      setUndo(null)
    } catch (e) {
      setError(`撤销失败：${errorText(e)}`)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className={`space-y-2.5 ${className}`}>
      <div className="flex flex-wrap items-center gap-2">
        <WandSparkles className="h-4 w-4 text-[var(--accent)]" />
        <strong className="text-xs font-semibold text-[var(--ink)]">场景预设</strong>
        <span className="text-[11px] text-[var(--ink-3)]">一键切换一组模块开关，应用前会列出变化</span>
      </div>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
        {MODULE_PRESETS.map((item) => {
          const on = selected === item.key
          return (
            <button
              key={item.key}
              type="button"
              aria-pressed={on}
              disabled={busy}
              onClick={() => choose(item.key)}
              className={`flex flex-col items-start gap-1 rounded-xl border p-3 text-left transition-colors ${
                on ? 'border-[var(--accent)] bg-[var(--accent-soft)]/50' : 'border-[var(--line)] bg-[var(--bg-subtle)] hover:border-[var(--line-strong)]'
              }`}
            >
              <span className="flex items-center gap-1.5 text-xs font-semibold text-[var(--ink)]">
                {item.label}
                {current?.key === item.key && <span className="tag tag-ok">当前</span>}
              </span>
              <span className="text-[11px] leading-snug text-[var(--ink-2)]">{item.desc}</span>
            </button>
          )
        })}
      </div>
      {preset && (
        <ModulePresetPreview
          preset={preset}
          diff={modulePresetDiff(modules, preset)}
          onConfirm={confirm}
          onCancel={() => choose(preset.key)}
          busy={busy}
          error={error}
          note={note}
          label={label}
        />
      )}
      {!preset && error && <p className="error m-0" role="alert">{error}</p>}
      {undo && canUndo && !preset && (
        <div role="status" className="flex flex-wrap items-center gap-2 text-xs text-[var(--ink-2)]">
          已应用「{undo.label}」。
          <button type="button" className="btn btn-ghost text-xs" disabled={busy} onClick={revert}>
            <Undo2 className="h-3.5 w-3.5" />
            撤销，恢复应用前的设置
          </button>
        </div>
      )}
    </div>
  )
}
