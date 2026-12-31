import type { ReactNode } from 'react'
import type { SignalRow } from '../../api/types'
import { signalEvidence } from './trackOverviewModel'

/** 名称和跳转仍在原表第一格。窄屏第二格用两行摘要替代七列指标。 */
export function SignalEvidence({ row, horizon, push }: { row: SignalRow; horizon: number; push?: ReactNode }) {
  const view = signalEvidence(row, horizon)
  return (
    <div className="track-evidence">
      <div data-evidence="backtest"><span>回测</span><span>{view.backtest}</span></div>
      <div data-evidence="live">
        <span>上线</span>
        <span>{view.live}
          {view.performance && <span className={view.warn ? 'text-[var(--warn)]' : ''}>
            {row.group === 'event' ? <br /> : ' · '}{view.performance}
          </span>}
        </span>
      </div>
      <details>
        <summary>更多指标</summary>
        {view.backtestDetail && <p data-evidence="backtest">回测 · {view.backtestDetail}</p>}
        <p data-evidence="live">{view.liveDetail}</p>
      </details>
      {push}
    </div>
  )
}
