// v5 美股一级入口（#/us）。W2 建壳，W4 换成和 A 股看盘同构的三栏（方案 5.5、6.3）。
// 同时取含报价的证券状态、分时和日 K。插件在运行（state=ready）时显示三栏 USTerminal；
// 没运行时显示一行明确的空状态“美股插件未运行 · 去插件页”，不白屏、不铺规则说明。
// 布局高度：页面根元素从自身顶部撑到视口底部（与 A 股看盘页同一套算法），TerminalLayout 填满它，三栏位置在两页之间一致。
import { useTerminalHost } from '../../ui/useTerminalHost'
import { USTerminal } from './USTerminal'
import { USUnavailable } from './USUnavailable'
import { USRoute, type USPageProps } from './USRoute'
import { pendingUSStatus, usReady } from './usPageModel'
import '../watch/watch.css' // 风险地图（RiskMapCard，A 股看盘的组件）用到的样式只在这份文件里；直接打开 #/us 时也要加载
import './us.css'

export default function USPage({ code, status, load, failure }: USPageProps) {
  const failed = failure?.code === code ? failure : null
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

export function USView({ code }: { code: string }) {
  return <USRoute Page={USPage} target={code} />
}
