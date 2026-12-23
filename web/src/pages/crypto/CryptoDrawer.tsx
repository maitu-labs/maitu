import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'
import { X } from 'lucide-react'
import { api, type AppConfig } from '../../api'
import { CryptoSettings } from '../../settings/CryptoSettings'
import { pageHref } from '../../navigationModel'
import { PROXY_SETTING_QUERY } from '../../predictSetupModel'
import { useToast, useToastHost } from '../../ui/Feedback'
import { FOCUSABLE_SELECTOR, cancelHandler, isBackdropEvent, openModal, trapFocusTarget } from '../../ui/modalModel'
import { ErrorState, LoadingState } from '../../ui/StateViews'
import { HelpTip } from '../../ui/HelpTip'

// v4 P15：加密与预测页右上角的“交易所与代理”抽屉（方案 7.8）。
//   - 上半部分挂 P7 抽出的 settings/CryptoSettings（默认交易所、永续合约）：改了即时生效、5 秒可撤销；
//   - 下半部分是同步间隔与“是否经海外出站代理”：属于网络 / 数据源参数，按决策 D5 显式保存（整份 PUT /api/config）。
// v5 W5：关注的交易对改在加密页左栏增删（搜索、★、拖动排序，写同一个 crypto.symbols），抽屉不再有交易对文本框，保存时也不碰它。
// 代理地址本身仍在系统设置“网络”里填写（这里只给链接，不显示地址）。

/** 系统设置里“加密默认交易所”那一行（与 settingHref('crypto.primary') 相同）。 */
const CRYPTO_SETTING_QUERY = { tab: 'data', item: 'crypto.primary' }

type Draft = { everyMin: number; cryptoProxy: boolean; pmProxy: boolean }

const draftOf = (c: AppConfig): Draft => ({
  everyMin: c.crypto?.everyMin || 15,
  cryptoProxy: !!c.crypto?.proxy,
  pmProxy: !!c.polymarket?.proxy,
})

export function CryptoDrawer({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const dialogRef = useRef<HTMLDialogElement>(null)
  const mounted = useRef(false)
  const titleId = useId()
  const registerToastHost = useToastHost()
  const toast = useToast()
  const [config, setConfig] = useState<AppConfig | null>(null)
  const [proxySet, setProxySet] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [draft, setDraft] = useState<Draft | null>(null)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    mounted.current = true
    const cleanup = openModal(dialog, document.activeElement)
    const unregister = registerToastHost(dialog)
    return () => { mounted.current = false; unregister(); cleanup() }
  }, [registerToastHost])

  useEffect(() => {
    let alive = true
    api.appConfig().then((r) => {
      if (!alive) return
      setConfig(r.config)
      setProxySet(!!r.config.httpProxy)
      setDraft(draftOf(r.config))
    }, (e) => { if (alive) setLoadError(e instanceof Error ? e.message : String(e)) })
    return () => { alive = false }
  }, [])

  const onKeyDown = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.key !== 'Tab') return
    const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter((el) => el.getClientRects().length > 0)
    const target = trapFocusTarget(items, document.activeElement, event.shiftKey)
    if (!target) return
    event.preventDefault()
    target.focus()
  }

  const dirty = !!config && !!draft && JSON.stringify(draftOf(config)) !== JSON.stringify(draft)
  const save = async () => {
    if (!draft) return
    setSaving(true)
    setSaveError('')
    try {
      const latest = (await api.appConfig()).config // 以库内最新配置为底，抽屉上半部分刚改过的即时设置不会被覆盖
      await api.saveAppConfig({
        ...latest,
        crypto: { ...latest.crypto, everyMin: draft.everyMin, proxy: draft.cryptoProxy },
        polymarket: { ...latest.polymarket, proxy: draft.pmProxy },
      })
      const next = { ...latest, crypto: { ...latest.crypto, everyMin: draft.everyMin, proxy: draft.cryptoProxy }, polymarket: { ...latest.polymarket, proxy: draft.pmProxy } }
      setConfig(next)
      setDraft(draftOf(next))
      toast.success('同步间隔与代理已保存，立即生效')
      onSaved()
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : String(e))
    } finally {
      setSaving(false)
    }
  }

  return (
    <dialog
      ref={dialogRef}
      aria-modal="true"
      aria-labelledby={titleId}
      data-ux-block="crypto-drawer"
      className="mt-modal fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-dvh w-full max-w-[480px] overflow-hidden border-l border-[var(--line-strong)] bg-[var(--panel)] p-0 text-[var(--ink)] shadow-2xl backdrop:bg-black/45"
      onCancel={cancelHandler(onClose)}
      onClose={(event) => { if (mounted.current && !event.currentTarget.open) onClose() }}
      onMouseDown={(event) => { if (isBackdropEvent(event)) onClose() }}
      onKeyDown={onKeyDown}
    >
      <div className="flex h-full flex-col">
        <div className="flex shrink-0 items-start justify-between gap-3 border-b border-[var(--line)] bg-[var(--bg-subtle)] px-5 py-3.5">
          <div className="min-w-0">
            <h2 id={titleId} className="m-0 flex items-center gap-1.5 text-sm font-semibold">交易所与代理 <HelpTip helpKey="crypto-drawer" label="交易所与代理" /></h2>
          </div>
          <button type="button" className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-[var(--ink-3)] hover:bg-[var(--panel-2)] hover:text-[var(--ink)]" aria-label="关闭交易所与代理" onClick={onClose}>
            <X className="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4">
          {loadError ? <ErrorState title="读取设置失败" error={loadError} /> : !config || !draft ? <LoadingState inline label="正在读取设置" /> : <>
            <CryptoSettings config={config} onConfig={(c) => { setConfig(c); onSaved() }} title="交易所与永续合约" />

            <section className="space-y-3" aria-label="同步间隔与代理">
              <div>
                <h3 className="m-0 text-sm font-semibold">同步间隔与代理</h3>
                <p className="mt-0.5 mb-0 text-xs text-[var(--ink-2)]">改完点“保存”才生效；交易对在左栏增删。</p>
              </div>
              <label className="field">
                <span>自动同步间隔（分钟）</span>
                <input type="number" min={1} value={draft.everyMin} onChange={(e) => setDraft({ ...draft, everyMin: e.target.valueAsNumber || 15 })} />
              </label>
              <div className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-3 py-2.5 text-xs">
                <div className="mb-2 text-[var(--ink-2)]">
                  海外出站代理：{proxySet ? '已在设置里填写' : '还没填写'} · <a href={pageHref('settings', PROXY_SETTING_QUERY)} onClick={onClose}>去设置 · 网络{proxySet ? '（可测速）' : '填写'} →</a>
                </div>
                <label className="field-check">
                  <input type="checkbox" checked={draft.cryptoProxy} onChange={(e) => setDraft({ ...draft, cryptoProxy: e.target.checked })} />
                  <span>加密行情经海外出站代理访问交易所（境内服务器连不上币安时打开）</span>
                </label>
                <label className="field-check mt-1.5">
                  <input type="checkbox" checked={draft.pmProxy} onChange={(e) => setDraft({ ...draft, pmProxy: e.target.checked })} />
                  <span>Polymarket 经海外出站代理访问（境外接口，境内服务器通常需要）</span>
                </label>
                {!proxySet && (draft.cryptoProxy || draft.pmProxy) && <p className="mt-2 mb-0 text-[var(--warn)]">还没填代理地址：打开后仍是直连，先去“网络”填写。</p>}
              </div>
              {saveError && <ErrorState error={saveError} />}
              <div className="flex items-center justify-end gap-2">
                <button type="button" className="btn btn-primary" disabled={saving || !dirty} onClick={() => { void save() }}>{saving ? '保存中…' : '保存'}</button>
              </div>
            </section>
            <p className="m-0 text-xs text-[var(--ink-3)]">这些设置在 <a href={pageHref('settings', CRYPTO_SETTING_QUERY)} onClick={onClose}>系统设置 · 数据与同步</a> 里也能改。</p>
          </>}
        </div>
      </div>
    </dialog>
  )
}
