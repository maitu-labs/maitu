import { lazy, Suspense, useEffect, useState } from 'react'
import { PanelFallback } from './predictShared'
import { resolveHash } from '../../navigationModel'
import { api } from '../../api'
import { WorkspaceSegment } from '../../ui/WorkspaceSegment'

// P9-B4：Predict 子页面按需懒加载，进入 Polymarket 首页时不再一并下载事件详情 / 模拟盘账户页。
const Home = lazy(() => import('./PredictHome'))
const EventDetail = lazy(() => import('./PredictEventDetail'))
const AccountPage = lazy(() => import('./PMSim').then((m) => ({ default: m.AccountPage })))

// V7：路由是 #/markets/predict/<slug>（旧 #/predict/<slug>、#/research/predict/<slug> 仍可用），子路径由 resolveHash 统一解析。
const predictRest = () => { const r = resolveHash(location.hash); return r.page === 'predict' ? r.rest : [] }
const slugFromHash = () => predictRest()[0] ?? ''

export default function Predict() {
  const [slug, setSlug] = useState(slugFromHash)
  // v4 P15：事件详情与模拟账户的接口在数据源未配置时返回 400；深链先确认已配置，未配置时落到首页的“一键启用”。
  const [configured, setConfigured] = useState<boolean | null>(null)
  useEffect(() => { const on = () => setSlug(slugFromHash()); window.addEventListener('hashchange', on); return () => window.removeEventListener('hashchange', on) }, [])
  useEffect(() => {
    if (!slug) return
    let alive = true
    api.pm().then((s) => { if (alive) setConfigured(s.configured) }, () => { if (alive) setConfigured(true) }) // 查询失败时照常打开，由子页显示错误
    return () => { alive = false }
  }, [slug])
  const rest = predictRest()
  const acctId = rest[0] === 'acct' && /^\d+$/.test(rest[1] ?? '') ? Number(rest[1]) : 0
  if (slug && configured === null) return <PanelFallback />
  const deep = slug && configured
  // v5 W11b：“加密行情 ｜ Polymarket”分段由页面自己画（外壳不再渲染加密工作区的二级导航），位置和原来的二级导航一样在页面最上面。
  return (
    <>
      <WorkspaceSegment path="predict" className="mb-3" />
      <Suspense fallback={<PanelFallback />}>
        {deep && slug === 'acct' && acctId ? <AccountPage id={acctId} /> : deep ? <EventDetail key={slug} slug={slug} /> : <Home />}
      </Suspense>
    </>
  )
}
