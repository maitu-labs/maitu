// 方案 M1：看盘页的美股（us 类别）占位页。插件未接入时只说明“还没有安装美股插件”和美股规则，
// 不画图表、不显示任何价格（不出现一屏 0）；接入插件后（U2）这里换成真正的美股看盘。
import { useEffect, useState } from 'react'
import { api, type USSecurityStatus } from '../../api'
import { EmptyState, ErrorState, LoadingState } from '../../ui/StateViews'

export function USSecurityPage({ code }: { code: string }) {
  const [status, setStatus] = useState<USSecurityStatus | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    if (!code) return
    const ctrl = new AbortController()
    setStatus(null)
    setError(null)
    api.securityUS(code, ctrl.signal).then(setStatus, (e: unknown) => { if (!ctrl.signal.aborted) setError(e) })
    return () => ctrl.abort()
  }, [code, attempt])

  return (
    <div className="page">
      <section className="panel grid gap-4 p-5" data-ux-block="us-security" aria-label="美股">
        <header className="flex flex-wrap items-baseline gap-2">
          <h1 className="m-0 text-lg font-semibold">美股</h1>
          {code && <span className="mono text-[var(--ink-3)]">{code}</span>}
        </header>
        {!code && (
          <EmptyState title="这个美股代码不对" hint="美股代码是字母，例如 AAPL、NVDA、BRK.B。" action={{ label: '返回看盘', href: '#/watch' }} />
        )}
        {code && error != null && <ErrorState title="美股状态读取失败" error={error} onRetry={() => setAttempt((n) => n + 1)} />}
        {code && error == null && !status && <LoadingState label="正在读取美股状态…" />}
        {status && (
          <>
            <EmptyState
              title={status.title}
              hint={status.message}
              action={{ label: '去插件页', href: '#/system/plugins' }}
              secondary={{ label: '返回看盘', href: '#/watch' }}
            />
            <dl className="m-0 grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[max-content_1fr]">
              <dt className="text-[var(--ink-3)]">交易时段</dt>
              <dd className="m-0">{status.rules.session}</dd>
              <dt className="text-[var(--ink-3)]">今天（美东 {status.today.date}）</dt>
              <dd className="m-0">{todayText(status.today)}</dd>
              <dt className="text-[var(--ink-3)]">交易规则</dt>
              <dd className="m-0">
                {`${status.rules.lotSize} 股起买；${status.rules.priceLimit ? '有涨跌停' : '没有涨跌停'}；${status.rules.sameDaySell ? '当天买入当天可卖' : '当天买入次日才能卖'}；价格单位 ${status.rules.currency}`}
              </dd>
              {status.rules.notes?.length ? (
                <>
                  <dt className="text-[var(--ink-3)]">提醒</dt>
                  <dd className="m-0">
                    <ul className="m-0 grid gap-1 pl-4">
                      {status.rules.notes.map((n) => <li key={n}>{n}</li>)}
                    </ul>
                  </dd>
                </>
              ) : null}
            </dl>
          </>
        )}
      </section>
    </div>
  )
}

function todayText(t: USSecurityStatus['today']): string {
  if (!t.open) return `休市${t.reason ? `（${t.reason}）` : ''}`
  const range = t.openAt && t.closeAt ? `，北京时间 ${t.openAt.slice(5)} 开盘、${t.closeAt.slice(5)} 收盘` : ''
  return `${t.earlyClose ? `提前收盘${t.reason ? `（${t.reason}）` : ''}` : '开市'}${range}`
}
