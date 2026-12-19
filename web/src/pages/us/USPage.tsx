// v5 美股一级入口（#/us）。W2 建壳，W4 换成和 A 股看盘同构的三栏（方案 5.5、6.3）。
// 先读美股证券状态（/api/securities/us/{code}）：插件在运行（state=ready）时显示三栏 USTerminal；
// 没运行时显示一行明确的空状态“美股插件未运行 · 去插件页”，不白屏、不铺规则说明。
// 布局高度：页面根元素从自身顶部撑到视口底部（与 A 股看盘页同一套算法），TerminalLayout 填满它，三栏位置在两页之间一致。
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, type USSecurityStatus } from '../../api'
import { lastUSCode } from '../watch/usTarget'
import { USTerminal } from './USTerminal'
import { USUnavailable } from './USUnavailable'
import { usReady } from './usPageModel'
import { usPageCode } from './usPageRoute'
import '../watch/watch.css' // 风险地图（RiskMapCard，A 股看盘的组件）用到的样式只在这份文件里；直接打开 #/us 时也要加载
import './us.css'

/** 看盘页根元素到视口底部的高度：顶部偏移 + main 的下内边距（16px），与 A 股看盘页一致。 */
function useTerminalHost() {
  const ref = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const set = () => el.style.setProperty('--term-host-top', `${Math.round(el.getBoundingClientRect().top + window.scrollY) + 16}px`)
    set()
    window.addEventListener('resize', set)
    return () => window.removeEventListener('resize', set)
  }, [])
  return ref
}

export function USView({ code }: { code: string }) {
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
  const host = useTerminalHost()
  // 站内切换代码时先留着上一只的三栏（新代码的状态回来后再换），不整页闪成“正在读取”。
  const ready = code !== '' && usReady(status) ? status : null
  const current = code !== '' && status?.code === code ? status : null
  return (
    <div ref={host} className="us-host" data-ux-block="us-page">
      {ready
        ? <USTerminal code={ready.code} initial={ready} />
        : <USUnavailable code={code} status={current} error={error} onRetry={() => setAttempt((n) => n + 1)} />}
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
  // data-ux-block=us-page：v5 自动检查的标记约定（docs/ux-review/README.md 第 6 节）。
  return <USView code={code} />
}
