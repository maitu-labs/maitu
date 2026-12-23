import { useCallback, useState } from 'react'
import { Globe2, Power, RefreshCw } from 'lucide-react'
import { api, type PMSetupState, type PMState } from '../../api'
import { useConfigPatch } from '../../hooks/useConfigPatch'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { PM_PROXY_HINT, PROXY_SETTING_QUERY, pmEnableValue, pmSetupView, pmUndoValue, type PMSyncProblem } from '../../predictSetupModel'
import { pageHref } from '../../navigationModel'
import { useToast } from '../../ui/Feedback'
import { HelpTip } from '../../ui/HelpTip'
import { PREDICT_SOURCE_EVENT } from '../../ui/TopNav'

// v4 P15：Polymarket 未启用时的“一键启用”卡片，以及首次同步连不上境外接口时的说明（方案 2.3、7.8）。
// 启用走 PATCH /api/config（即时生效、5 秒可撤销），热重建后立即触发一轮同步；导航收到 PREDICT_SOURCE_EVENT 后重新判断入口。
// 代理开关属于“网络”，按决策 D5 显式保存（整份 PUT /api/config，与加密页“交易所与代理”同一做法）。

const notifySourceChanged = () => window.dispatchEvent(new Event(PREDICT_SOURCE_EVENT))

/** 触发一轮同步；正在同步（409）或刚启用时后台已自动开始的情况都不算失败。 */
async function kickSync() {
  try { await api.syncPM() } catch { /* 已在同步，或刚启用后台已自动开始 */ }
}

export function PredictSetup({ state, onChanged }: { state: PMSetupState; onChanged: () => void }) {
  const view = pmSetupView(state)
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const applied = useCallback(() => { notifySourceChanged(); onChanged() }, [onChanged])
  const apply = useConfigPatch(applied)
  // 配置刚写入、运行时还在重建：几秒后自动再查一次。
  useVisibilityPoll(onChanged, view.kind === 'pending' ? 3000 : null)

  const enable = async () => {
    setBusy(true)
    try {
      const cfg = await api.appConfig().then((r) => r.config, () => null)
      const value = pmEnableValue(state, cfg?.polymarket?.series)
      const ok = await apply({ path: 'polymarket', value, previous: pmUndoValue(state), label: 'Polymarket 数据源', valueText: '内置公共行情（只读）' })
      if (ok) await kickSync()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
      onChanged()
    }
  }

  return (
    <section className="panel flex flex-col items-center gap-4 px-6 py-14 text-center" data-ux-block="predict-setup" aria-label="启用 Polymarket">
      <div className="flex items-center gap-1.5 text-sm font-semibold text-[var(--ink)]">
        {view.title}
        <HelpTip helpKey="predict-setup" label="启用 Polymarket" />
      </div>
      <p className="m-0 max-w-lg text-xs leading-relaxed text-[var(--ink-2)]">{view.detail}</p>
      {(view.kind === 'enable' || view.kind === 'fix-source') && (
        <>
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => { void enable() }}>
            {busy ? <RefreshCw className="h-3.5 w-3.5 animate-spin" /> : <Power className="h-3.5 w-3.5" />}
            {busy ? '正在启用…' : view.action}
          </button>
          <p className="m-0 max-w-lg text-[11px] leading-relaxed text-[var(--ink-3)]">
            {PM_PROXY_HINT}
            {state.proxySet ? '你已经填了海外出站代理；启用后如果连不上，这里会提示改走代理。' : <>启用后如果连不上，这里会提示；也可以先去 <a href={pageHref('settings', PROXY_SETTING_QUERY)}>设置 · 网络</a> 填好代理。</>}
          </p>
        </>
      )}
      {view.kind === 'proxy' && <a href={pageHref('settings', PROXY_SETTING_QUERY)} className="btn btn-primary no-underline">去设置 · 网络 →</a>}
      {view.kind === 'pending' && <RefreshCw className="h-4 w-4 animate-spin text-[var(--ink-3)]" aria-label="正在启动" />}
    </section>
  )
}

type ConfiguredPM = Extract<PMState, { configured: true }>

/** 首次同步连不上（本地还没有事件）：说清是网络问题与下一步；原始日志折叠在“技术细节”里。 */
export function PredictSyncProblem({ problem, state, onChanged }: { problem: PMSyncProblem; state: ConfiguredPM; onChanged: () => void }) {
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const routeViaProxy = async () => {
    setBusy(true)
    try {
      const r = await api.appConfig()
      await api.saveAppConfig({ ...r.config, polymarket: { ...r.config.polymarket, proxy: true } })
      toast.success('已保存：Polymarket 经海外出站代理访问，正在重新同步')
      await kickSync()
    } catch (e) {
      toast.error(`没有保存：${e instanceof Error ? e.message : String(e)}`)
    } finally {
      setBusy(false)
      onChanged()
    }
  }
  return (
    <section className="panel border-[var(--warn)] p-4" role="status" data-ux-block="predict-sync-problem" aria-label="Polymarket 同步问题">
      <div className="flex flex-wrap items-center gap-2 text-sm font-semibold text-[var(--ink)]">
        <Globe2 className="h-4 w-4 text-[var(--warn)]" />
        {problem.title}
        <HelpTip helpKey="predict-sync-problem" label="Polymarket 同步问题" />
      </div>
      <p className="mt-1.5 mb-3 text-xs leading-relaxed text-[var(--ink-2)]">{problem.detail}</p>
      <div className="flex flex-wrap items-center gap-2">
        {problem.kind === 'proxy-on'
          ? <button type="button" className="btn btn-primary" disabled={busy} onClick={() => { void routeViaProxy() }}>{busy ? '保存中…' : '经代理访问 Polymarket（保存）'}</button>
          : <a href={pageHref('settings', PROXY_SETTING_QUERY)} className="btn btn-primary no-underline">去设置 · 网络 →</a>}
        <button type="button" className="btn" disabled={busy} onClick={() => { void kickSync().then(onChanged) }}>
          <RefreshCw className="h-3.5 w-3.5" />
          再试一次
        </button>
      </div>
      {state.status.log.length > 0 && (
        <details className="mt-3 text-xs text-[var(--ink-3)]">
          <summary className="cursor-pointer">技术细节（同步日志）</summary>
          <pre className="log mt-2">{state.status.log.join('\n')}</pre>
        </details>
      )}
    </section>
  )
}
