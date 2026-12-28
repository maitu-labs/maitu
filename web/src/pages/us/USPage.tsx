// v5 美股一级入口（#/us）。W2 建壳，W4 换成和 A 股看盘同构的三栏（方案 5.5、6.3）。
// 同时取含报价的证券状态、分时和日 K。插件在运行（state=ready）时显示三栏 USTerminal；
// 没运行时显示一行明确的空状态“美股插件未运行 · 去插件页”，不白屏、不铺规则说明。
// 布局高度：页面根元素从自身顶部撑到视口底部（与 A 股看盘页同一套算法），TerminalLayout 填满它，三栏位置在两页之间一致。
import { useEffect, useState } from 'react'
import { api, type USSecurityStatus, type USStatus } from '../../api'
import { queryCache } from '../../hooks/useQuery'
import { US_STATUS_KEY } from '../../hooks/useUSMarket'
import { readStorage } from '../../safeStorage'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { useTerminalHost } from '../../ui/useTerminalHost'
import { lastUSCode } from '../watch/usTarget'
import { USTerminal } from './USTerminal'
import { USUnavailable } from './USUnavailable'
import { PERIOD_KEY, openUSSymbol, type USLoad, type USLoadFailure } from './usInitial'
import { pendingUSStatus, usReady } from './usPageModel'
import { usPageCode } from './usPageRoute'
import '../watch/watch.css' // 风险地图（RiskMapCard，A 股看盘的组件）用到的样式只在这份文件里；直接打开 #/us 时也要加载
import './us.css'

export function USView({ code }: { code: string }) {
  const [status, setStatus] = useState<USSecurityStatus | null>(null)
  const [load, setLoad] = useState<USLoad | null>(null)
  const [failure, setFailure] = useState<USLoadFailure | null>(null)
  const failed = failure?.code === code ? failure : null
  useEffect(() => {
    if (!code) return
    // 顶栏已确认插件缺失或停用时只读证券状态。直达页面时无需等待顶栏的请求。
    const installed = queryCache.get<USStatus>(US_STATUS_KEY).data?.installed
    return openUSSymbol(code, {
      period: () => readStorage(PERIOD_KEY),
      prefetchCharts: installed !== false,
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
  const host = useTerminalHost()
  // 站内切换代码时三栏不卸载（不整页闪成“正在读取”），但立刻换成新代码：状态没回来之前用 pendingUSStatus，不显示上一只的内容。
  const ready = code !== '' && status && usReady(status) ? (status.code === code ? status : pendingUSStatus(status, code, failed?.error)) : null
  const current = code !== '' && status?.code === code ? status : null
  return (
    <div ref={host} className="us-host" data-ux-block="us-page">
      {ready
        ? <USTerminal code={ready.code} initial={ready} load={load?.code === code ? load : null} onRetry={failed?.retry} />
        : <USUnavailable code={code} status={current} error={failed?.error} onRetry={failed?.retry} />}
    </div>
  )
}

export default function USPage() {
  const [code, setCode] = useState(() => usPageCode(location.hash, lastUSCode))
  useEffect(() => {
    const on = () => setCode(usPageCode(location.hash, lastUSCode))
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  // data-ux-block=us-page：v5 自动检查的标记约定（tools/ux-review/README.md 第 6 节）。
  return <USView code={code} />
}
