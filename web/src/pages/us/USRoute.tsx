// 路由一挂载就请求报价和两张图，不等看盘脚本加载。切股和离开仍由同一个 effect 取消请求。
import { Suspense, useEffect, useState, type ComponentType } from 'react'
import { api, type USSecurityStatus, type USStatus } from '../../api'
import { queryCache } from '../../hooks/useQuery'
import { US_STATUS_KEY } from '../../hooks/useUSMarket'
import { readStorage } from '../../safeStorage'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { fmtUSPrice } from '../../fmt'
import { PERIOD_KEY, openUSSymbol, type USLoad, type USLoadFailure } from './usInitial'
import { lastUSCode, usPageCode } from './usPageRoute'

export type USPageProps = {
  code: string
  status: USSecurityStatus | null
  load: USLoad | null
  failure: USLoadFailure | null
}

export function USRoute({ Page, target }: { Page: ComponentType<USPageProps>; target?: string }) {
  const [routeCode, setCode] = useState(() => target ?? usPageCode(location.hash, lastUSCode))
  useEffect(() => {
    if (target !== undefined) return
    const on = () => setCode(usPageCode(location.hash, lastUSCode))
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [target])
  const code = target ?? routeCode
  const [status, setStatus] = useState<USSecurityStatus | null>(null)
  const [load, setLoad] = useState<USLoad | null>(null)
  const [failure, setFailure] = useState<USLoadFailure | null>(null)
  useEffect(() => {
    if (!code) return
    // 直达页面时顶栏可能还没读完启动数据。报价立即发，图表复用顶栏的插件状态判断。
    const installed = queryCache.get<USStatus>(US_STATUS_KEY).data?.installed ??
      queryCache.fetch(US_STATUS_KEY, () => api.usStatus()).then(s => s.installed, () => false)
    return openUSSymbol(code, {
      period: () => readStorage(PERIOD_KEY),
      prefetchCharts: installed,
      onLoad: setLoad,
      onStatus: setStatus,
      onFailure: setFailure,
    })
  }, [code])
  // 时段说明（今天开不开市、是否交易中）只在接口里：页面一直开着，跨过开盘、收盘和换日也要更新。
  // 用 /api/us/status：只读本地日历，不向行情源取数。取不到就沿用上一次的。
  useVisibilityPoll(({ active }) => api.usStatus().then((s) => {
    if (active() && s.today) setStatus((cur) => (cur?.code === code ? { ...cur, today: s.today!, nextSpecialDay: s.nextSpecialDay, nextOpenDay: s.nextOpenDay } : cur))
  }, () => {}), status?.code === code ? 5 * 60_000 : null, { key: code })
  const quote = status?.quote
  const preview = quote?.symbol === code && quote.price > 0
    ? <span className="mono">{code} ${fmtUSPrice(quote.price)} · 正在加载图表…</span>
    : '正在读取美股状态…'
  return (
    <Suspense fallback={<div className="p-3" role="status">{preview}</div>}>
      <Page code={code} status={status} load={load} failure={failure} />
    </Suspense>
  )
}
