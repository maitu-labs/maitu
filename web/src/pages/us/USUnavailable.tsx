// v5 W4：美股页的整页状态（插件没运行、代码不对、读取失败、读取中）。
// 风险项（方案 8.3 W4）：美股插件没运行时 #/us 显示明确的空状态“美股插件未运行 · 去插件页”，不能白屏，也不铺规则说明。
import { useState } from 'react'
import { useNow } from '../../hooks/quoteStore'
import { quoteWaitText } from './usInitial'
import type { USSecurityStatus } from '../../api'
import { EmptyState, ErrorState, LoadingState } from '../../ui/StateViews'

export function USQuoteWait({ fullPage = false }: { fullPage?: boolean }) {
  const now = useNow(1000)
  const [start] = useState(now)
  const text = quoteWaitText(now - start)
  if (fullPage) return <LoadingState inline={!!text} label={text || '正在读取美股状态…'} />
  return text || '正在取报价…'
}

export function USStatusRetry({ onRetry }: { onRetry: () => void }) {
  return (
    <span className="us-status" data-tone="warn" role="status">
      美股状态读取失败
      <button type="button" className="us-link-btn" onClick={onRetry}>重试</button>
    </span>
  )
}

export function USUnavailable({ code, status, error, onRetry }: { code: string; status: USSecurityStatus | null; error: unknown; onRetry?: () => void }) {
  let body
  if (!code) {
    body = <EmptyState title="这个美股代码不对" hint="美股代码是字母，例如 AAPL、NVDA、BRK.B。" action={{ label: '打开纳指100ETF QQQ', href: '#/us?code=QQQ' }} />
  } else if (error != null) {
    body = <ErrorState title="美股状态读取失败" error={error} onRetry={onRetry} />
  } else if (!status) {
    body = <USQuoteWait key={code} fullPage />
  } else {
    // plugin_missing 和其他非 ready 状态：标题按方案写死“未运行”，原因用接口给的一句。
    body = (
      <EmptyState title="美股插件未运行" hint={status.message || status.title}
        action={{ label: '去插件页', href: '#/system/plugins' }} secondary={{ label: '回 A 股看盘', href: '#/watch' }} />
    )
  }
  return <section className="panel us-unavailable" data-ux-block="us-unavailable" aria-label="美股">{body}</section>
}
