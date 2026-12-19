// v5 W2：美股一级入口（#/us）的页面壳。只负责从地址取代码，内容沿用看盘页的美股视图（USSecurityPage → USWatchView）：
// 装了美股插件时是美股看盘；没装时由 USSecurityPage 说明缺什么并给出“去插件页”。页面本身的改版归 W4。
import { useEffect, useState } from 'react'
import { USSecurityPage } from '../watch/USSecurityPage'
import { lastUSCode } from '../watch/usTarget'
import { usPageCode } from './usPageRoute'

export default function USPage() {
  const [code, setCode] = useState(() => usPageCode(location.hash, lastUSCode))
  useEffect(() => {
    const on = () => setCode(usPageCode(location.hash, lastUSCode))
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  // data-ux-block=us-page：v5 自动检查的标记约定（docs/ux-review/README.md 第 6 节）。
  return <div data-ux-block="us-page"><USSecurityPage code={code} /></div>
}
