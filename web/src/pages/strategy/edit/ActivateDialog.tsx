import { useEffect, useState } from 'react'
import { strategyApi } from '../../../api/endpoints'
import type { StrategyImpact } from '../../../api/types'
import { Modal } from '../../../ui/Modal'
import { useToast } from '../../../ui/Feedback'

/**
 * v6-W6（方案 6.2，D4）：“设为首页在用”的确认框。影响清单逐条取自 POST /api/strategies/{key}/activate（不带 confirm），
 * 前端不写死条目；确认后才带 confirm=true 生效。名称列表放在同一行里，不嵌套列表（每条影响是一个 li）。
 */
export function ActivateDialog({ strategyKey, name, onClose, onDone }: {
  strategyKey: string
  name: string
  onClose: () => void
  onDone: () => void
}) {
  const [impacts, setImpacts] = useState<StrategyImpact[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  useEffect(() => {
    let alive = true
    strategyApi.activate(strategyKey).then(
      (r) => { if (alive) setImpacts(r.impacts ?? []) },
      (e: Error) => { if (alive) setError(e.message) },
    )
    return () => { alive = false }
  }, [strategyKey])

  const confirm = async () => {
    setBusy(true)
    setError('')
    try {
      const r = await strategyApi.activate(strategyKey, true)
      toast.success(r.activated ? `「${name}」已设为首页在用，首页与信号已按它重算` : `「${name}」本来就是首页在用`)
      onDone()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setBusy(false)
    }
  }

  return (
    <Modal title={`把「${name}」设为首页在用`} onClose={onClose} size="lg">
      {/* 清单和确认按钮放在同一个 activate-impacts 块里（评审脚本在块内找“确认”按钮）。 */}
      <div className="grid gap-4" data-ux-block="activate-impacts">
        {error && <p className="error m-0" role="alert">{error}</p>}
        {!impacts && !error && <p className="m-0 text-sm text-[var(--ink-2)]" aria-live="polite">正在读取影响清单…</p>}
        {impacts && (
          <ol className="m-0 grid list-decimal gap-2 pl-5 text-sm">
            {impacts.map((it) => (
              <li key={it.id}>
                {it.text}
                {it.items && it.items.length > 0 && <span className="text-[var(--ink-2)]">：{it.items.join('、')}</span>}
              </li>
            ))}
          </ol>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn" onClick={onClose} disabled={busy}>取消</button>
          <button type="button" className="btn btn-primary" onClick={() => void confirm()} disabled={busy || !impacts}>{busy ? '正在重算…' : '确认设为首页在用'}</button>
        </div>
      </div>
    </Modal>
  )
}
