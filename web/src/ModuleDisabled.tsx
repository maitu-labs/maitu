import { useState } from 'react'
import { PowerOff } from 'lucide-react'
import { api } from './api'
import { MODULE_DEFS } from './moduleCatalog'
import { pageHref } from './navigationModel'
import { ErrorState } from './ui/StateViews'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e)) || '未知错误'

/** V3 / V7：深链或一级导航打开已关闭的模块时就地说明并提供一键启用；启用后原地渲染目标页（保留地址里的参数）。 */
export function ModuleDisabled({ moduleKey, pageLabel, onEnabled }: { moduleKey: string; pageLabel: string; onEnabled: (modules: Record<string, boolean>) => void }) {
  const def = MODULE_DEFS.find((item) => item.key === moduleKey)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const enable = async () => {
    setBusy(true)
    setError('')
    try {
      const saved = await api.saveUIModules({ [moduleKey]: true })
      onEnabled(saved)
      window.dispatchEvent(new CustomEvent('mt-modules-changed', { detail: saved }))
    } catch (e) {
      setError(`启用失败：${errorText(e)}`)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="page">
      <section className="panel flex flex-col items-center gap-3 px-6 py-14 text-center" aria-label="功能未启用">
        <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-[var(--bg-subtle)] text-[var(--ink-2)]">
          <PowerOff className="h-5 w-5" />
        </span>
        <h1 className="m-0 text-base font-semibold">「{pageLabel}」所在的功能未启用</h1>
        <p className="m-0 max-w-[520px] text-sm text-[var(--ink-2)]">
          {def ? `${def.label}：${def.desc}` : '该功能模块当前处于关闭状态。'}
          {' '}启用后就能用「{pageLabel}」。以后想关，到<a className="text-[var(--accent)]" href={pageHref('settings', { tab: 'modules' })}>「系统设置 → 功能模块」</a>关掉{def ? `「${def.label}」` : '它'}。
        </p>
        {def?.pluginHint && <p className="muted m-0 text-xs">{def.pluginHint}</p>}
        <div className="flex flex-wrap items-center justify-center gap-2">
          <button type="button" className="btn btn-primary" disabled={busy} onClick={enable}>
            {busy ? '正在启用…' : `启用${def?.label ?? '该功能'}`}
          </button>
          <a className="btn btn-ghost no-underline" href="#/today">返回今日</a>
        </div>
        {error && <ErrorState error={error} className="m-0" />}
      </section>
    </div>
  )
}
