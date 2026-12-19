import { Info } from 'lucide-react'
import type { StrategyCheckItem, StrategyCheckResult } from '../api/types'
import { HoverTip } from './Term'
import './strategyCheck.css'

// v6-W4b（方案 4.7、6.3）：策略体检卡。只负责展示：接口当次返回的结果（草稿页）和库里存的 item.check（W7 挂到编辑页）都能直接传进来。
// 每项写状态、一个数字、一句话原因（谨慎 / 未通过）和完整说明；判定原文放在 ⓘ 里。体检结论全部来自服务端，这里不算任何东西。

export const CHECK_STATUS_LABEL: Record<string, string> = { pass: '通过', caution: '谨慎', fail: '未通过', unsupported: '不做体检', none: '未体检' }

function valueText(it: StrategyCheckItem): string {
  if (it.value == null || !Number.isFinite(it.value)) return ''
  if (it.unit === 'pp') return `${it.value > 0 ? '+' : ''}${it.value.toFixed(1)} 个百分点`
  if (it.unit === '%') return `${it.value.toFixed(1)}%`
  return `${it.value} ${it.unit}`.trim()
}

/** 每行只写一句：谨慎、未通过用一句话原因，通过（或没有原因）用说明本身；完整说明和判定口径放进 ⓘ。 */
export function lineText(it: StrategyCheckItem): string {
  return it.status !== 'pass' && it.reason ? it.reason : it.detail
}

/** 体检卡。check 为 null 表示还没体检；loading 时显示“体检中…”。 */
export default function StrategyCheckCard({ check, loading = false, error = '', onRetry }: {
  check: StrategyCheckResult | null | undefined
  loading?: boolean
  error?: string
  onRetry?: () => void
}) {
  const status = check?.status ?? 'none'
  return (
    <section className="panel p-3 strategy-check" data-ux-block="strategy-check" data-check={status} aria-label="策略体检" aria-busy={loading || undefined}>
      <header className="strategy-check-head">
        <strong>体检</strong>
        {check && <span className={`check-chip check-${status}`}>{CHECK_STATUS_LABEL[status] ?? status}</span>}
        {check?.headline && <span className="strategy-check-headline">{check.headline}</span>}
        {loading && <span className="text-sm text-[var(--ink-2)]" role="status">体检中…</span>}
      </header>
      {error && (
        <p className="m-0 text-sm text-[var(--warn)]" role="alert">
          体检没有算出来：{error}
          {onRetry && <button type="button" className="btn ml-2" onClick={onRetry}>重试</button>}
        </p>
      )}
      {!check && !loading && !error && <p className="m-0 text-sm text-[var(--ink-2)]">回测算完后自动体检。</p>}
      {check?.status === 'unsupported' && <p className="m-0 text-sm text-[var(--ink-2)]">{check.reason}</p>}
      {check && check.items.length > 0 && (
        <ol className="strategy-check-items">
          {check.items.map((it, i) => (
            <li key={it.id} data-check-item={it.id} data-status={it.status} className={`check-row check-row-${it.status}`}>
              <span className="check-row-label">{'①②③④⑤⑥'[i] ?? ''} {it.label}</span>
              <span className={`check-chip check-${it.status}`}>{CHECK_STATUS_LABEL[it.status] ?? it.status}</span>
              <span className="check-row-value mono">{valueText(it)}</span>
              <span className="check-row-detail">{lineText(it)}</span>
              <HoverTip className="check-row-tip" tip={(
                <span className="check-tip">
                  {lineText(it) !== it.detail && <span className="check-tip-detail">{it.detail}</span>}
                  <span className="check-tip-rule">判定口径：{it.threshold}</span>
                </span>
              )}>
                <Info size={13} aria-label={`${it.label}的说明与判定口径`} />
              </HoverTip>
            </li>
          ))}
        </ol>
      )}
      {check && check.hints.length > 0 && (
        <ul className="strategy-check-hints">
          {check.hints.map((h) => <li key={h.id}>{h.text}</li>)}
        </ul>
      )}
    </section>
  )
}
