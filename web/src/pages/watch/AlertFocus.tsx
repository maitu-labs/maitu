import { useEffect, useState } from 'react'
import { api, type PriceAlert, type PriceAlertLog } from '../../api'
import type { QuoteSnap } from '../../hooks/quoteStoreCore'
import { alertFocus } from './alertFocusModel'

/** 只在带记录号的链接上挂载。父组件以证券和记录号为 key，切股销毁旧内容。 */
export function AlertFocus({ kind, code, id, reload, rules, snap, connected, close }: {
  kind: string; code: string; id: number; reload: () => Promise<PriceAlert[] | undefined>
  rules?: PriceAlert[]; snap?: QuoteSnap; connected: boolean; close: () => void
}) {
  const [log, setLog] = useState<PriceAlertLog>()
  const [fresh, setFresh] = useState(false)
  const [note, setNote] = useState('正在核对告警…')
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    void reload().then((list) => { if (!signal.aborted && list) setFresh(true) })
    api.securityAlertLogs(kind, code, 1, signal, id).then((logs) => {
      if (signal.aborted) return
      const match = logs.find((l) => l.id === id && l.kind === kind && l.code === code)
      if (match) setLog(match)
      else setNote('这条记录已不可用')
    }, () => { if (!signal.aborted) setNote('暂时读不到这条告警') })
    return () => controller.abort()
  }, [kind, code, id, reload])
  const row = log && alertFocus(log, fresh ? rules : undefined, snap, connected, Date.now())
  return (
    <div className="w-alert-anchor">
      <aside className="w-alert-focus" aria-label="触发记录">
        {row ? <><time className="mono">{row.time}</time><span title={log?.message}>{row.text}</span>{row.state && <b>{row.state}</b>}</> : note}
        <button type="button" aria-label="关闭触发记录" onClick={close}>×</button>
      </aside>
    </div>
  )
}

