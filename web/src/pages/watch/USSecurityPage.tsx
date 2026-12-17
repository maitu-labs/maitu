// 方案 M1 / U2：看盘页的美股（us 类别）入口。装了美股插件（state=ready）时换成美股看盘（USWatchView）；
// 没装时只说明“还没有安装美股插件”和美股规则，不画图表、不显示任何价格（不出现一屏 0）。
import { useEffect, useState } from 'react'
import { api, type USSecurityStatus } from '../../api'
import { EmptyState, ErrorState, LoadingState } from '../../ui/StateViews'
import { USWatchView } from './USWatchView'

export function USSecurityPage({ code }: { code: string }) {
  const [status, setStatus] = useState<USSecurityStatus | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    if (!code) return
    const ctrl = new AbortController()
    setError(null)
    api.securityUS(code, ctrl.signal).then(setStatus, (e: unknown) => { if (!ctrl.signal.aborted) setError(e) })
    return () => ctrl.abort()
  }, [code, attempt])
  // 站内切换代码（hashchange）时组件不重建：只认与当前代码一致的结果，避免上一只的状态残留在“代码不对”下面。
  const current = code !== '' && status?.code === code ? status : null
  // 已装插件：站内切换代码时先留着上一只（新代码的状态回来后再换），不整页闪成“正在读取”。
  const ready = code !== '' && status?.state === 'ready' ? status : null
  if (ready) return <USWatchView code={ready.code} initial={ready} />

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
        {code && error == null && !current && <LoadingState label="正在读取美股状态…" />}
        {current && (
          <>
            <EmptyState
              title={current.title}
              hint={current.message}
              action={{ label: '去插件页', href: '#/system/plugins' }}
              secondary={{ label: '返回看盘', href: '#/watch' }}
            />
            <dl className="m-0 grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[max-content_1fr]">
              <dt className="text-[var(--ink-3)]">交易时段</dt>
              <dd className="m-0">{current.rules.session}</dd>
              <dt className="text-[var(--ink-3)]">今天（美东 {current.today.date}）</dt>
              <dd className="m-0">{todayText(current.today)}</dd>
              <dt className="text-[var(--ink-3)]">交易规则</dt>
              <dd className="m-0">
                {`${current.rules.lotSize} 股起买；${current.rules.priceLimit ? '有涨跌停' : '没有涨跌停'}；${current.rules.sameDaySell ? '当天买入当天可卖' : '当天买入次日才能卖'}；价格单位 ${current.rules.currency}`}
              </dd>
              {current.rules.notes?.length ? (
                <>
                  <dt className="text-[var(--ink-3)]">提醒</dt>
                  <dd className="m-0">
                    <ul className="m-0 grid gap-1 pl-4">
                      {current.rules.notes.map((n) => <li key={n}>{n}</li>)}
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
  return `${t.earlyClose ? `美东 ${t.earlyClose} 提前收盘${t.reason ? `（${t.reason}）` : ''}` : '开市'}${range}`
}
