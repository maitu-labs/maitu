import { AlertTriangle } from 'lucide-react'
import type { DataBlocked } from '../../api'
import { useCoreSyncFix } from '../../useCoreSyncFix'

/**
 * V3：温度或仓位因数据不足给不出时，说明缺什么、影响什么、怎么补，并给出一键补齐
 * （只同步核心指标；本地历史不足的指标会从头拉取）。不再用“—”或按“合理”档的 50% 冒充结论。
 */
export function DataBlockedNotice({ items }: { items: { blocked: DataBlocked; affects: string }[] }) {
  const { busy, message, start } = useCoreSyncFix()
  if (items.length === 0) return null
  const fix = items[0].blocked.fix
  return (
    <div className="notice flex flex-wrap items-center gap-x-2.5 gap-y-1.5" role="status">
      <AlertTriangle className="h-4 w-4 shrink-0 text-[var(--warn)]" />
      <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
        {items.map(({ blocked, affects }) => (
          <li key={blocked.reason}>
            {blocked.reason}
            <span className="muted"> · 影响：{affects}</span>
          </li>
        ))}
      </ul>
      <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={busy} onClick={start}>
        {busy ? '正在开始…' : `${fix.label} →`}
      </button>
      {fix.estimate && <span className="muted text-xs">{fix.estimate}</span>}
      {message && <span className="muted text-xs" role="status">{message}</span>}
    </div>
  )
}
