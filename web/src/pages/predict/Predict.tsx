import { lazy, Suspense, useEffect, useState } from 'react'
import { PanelFallback } from './predictShared'
import { predictRoute } from './predictRoute'
import { api } from '../../api'
import { WorkspaceSegment } from '../../ui/WorkspaceSegment'

// P9-B4：Predict 子页面按需懒加载，进入 Polymarket 首页时不再一并下载事件详情 / 模拟盘账户页。
const Home = lazy(() => import('./PredictHome'))
const EventDetail = lazy(() => import('./PredictEventDetail'))
const AccountPage = lazy(() => import('./PMSim').then((m) => ({ default: m.AccountPage })))

// V7：路由是 #/markets/predict/<slug>（旧 #/predict/<slug>、#/research/predict/<slug> 仍可用），子路径由 resolveHash 统一解析。
const currentRoute = () => predictRoute(location.hash)

export default function Predict() {
  const [{ slug, accountId }, setRoute] = useState(currentRoute)
  // 只有市场详情依赖行情，模拟账户可离线查看本地账本。
  const [configured, setConfigured] = useState<boolean | null>(null)
  useEffect(() => { const on = () => setRoute(currentRoute()); window.addEventListener('hashchange', on); return () => window.removeEventListener('hashchange', on) }, [])
  useEffect(() => {
    if (!slug || slug === 'acct') return
    let alive = true
    api.pm().then((s) => { if (alive) setConfigured(s.configured) }, () => { if (alive) setConfigured(true) }) // 查询失败时照常打开，由子页显示错误
    return () => { alive = false }
  }, [slug])
  if (slug && slug !== 'acct' && configured === null) return <PanelFallback />
  const deep = slug && slug !== 'acct' && configured
  // v5 W11b：“加密行情 ｜ Polymarket”分段由页面自己画（外壳不再渲染加密工作区的二级导航），位置和原来的二级导航一样在页面最上面。
  return (
    <>
      <WorkspaceSegment path="predict" className="mb-3" />
      <Suspense fallback={<PanelFallback />}>
        {accountId ? <AccountPage key={accountId} id={accountId} /> : deep ? <EventDetail key={slug} slug={slug} /> : <Home />}
      </Suspense>
    </>
  )
}
