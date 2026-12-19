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

/**
 * 看盘页根元素到视口底部的高度：顶部偏移 + main 的下内边距（取实际值，没有时按 16px），与 A 股看盘页一致。
 * 上方的内容（顶栏、横幅、通知条）变高变矮或出现消失时顶部偏移会变，所以这些元素尺寸变化时都重算一次，不只在挂载和窗口缩放时算。
 */
function useTerminalHost() {
  const ref = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const set = () => {
      const pad = el.parentElement ? parseFloat(getComputedStyle(el.parentElement).paddingBottom) : NaN
      const top = Math.round(el.getBoundingClientRect().top + window.scrollY + (Number.isFinite(pad) ? pad : 16))
      if (el.style.getPropertyValue('--term-host-top') !== `${top}px`) el.style.setProperty('--term-host-top', `${top}px`)
    }
    set()
    // 盯住页面上方的元素（顶栏等，即各级祖先之前的兄弟元素）和 body：顶栏首屏常常先高后矮（实测先 88px 再 48px），
    // 这时 main 的尺寸不变、只是位置上移，只看 body 或窗口尺寸捕捉不到。
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(set)
    observer?.observe(document.body)
    for (let node: Element | null = el; node && node !== document.body; node = node.parentElement) {
      for (let sib = node.previousElementSibling; sib; sib = sib.previousElementSibling) observer?.observe(sib)
    }
    window.addEventListener('resize', set)
    return () => { observer?.disconnect(); window.removeEventListener('resize', set) }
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
