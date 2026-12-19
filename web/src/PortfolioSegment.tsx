import { useEffect, useState } from 'react'
import { api } from './api'
import { useUIModules } from './hooks/useUIModules'
import { pageHref } from './navigationModel'
import { portfolioSegments, type PortfolioSegmentKey } from './portfolioView'
import { Segmented } from './ui/Segmented'

/**
 * v5 W10（方案 5.1、D4）：持仓页页头左侧的 32px 分段“模拟盘 ｜ 目标组合”。目标组合在建了组合之后才出现；
 * 只剩一段时不渲染。portfolios 不传时自己读一次组合列表（模拟盘页），目标组合页直接传列表长度。
 */
export function PortfolioSegment({ current, portfolios }: { current: PortfolioSegmentKey; portfolios?: number }) {
  const { modules } = useUIModules()
  const [count, setCount] = useState<number | null>(portfolios ?? null)
  useEffect(() => {
    if (portfolios != null) { setCount(portfolios); return }
    let active = true
    api.portfolios().then((list) => { if (active) setCount(list.length) }, () => { if (active) setCount(0) })
    return () => { active = false }
  }, [portfolios])
  const options = portfolioSegments({
    current, portfolios: count ?? 0, simOn: modules?.sim !== false, portfolioOn: modules?.portfolio !== false,
  })
  if (options.length === 0) return null
  return (
    <Segmented<PortfolioSegmentKey> size="sm" aria-label="持仓分段" className="ml-2" value={current}
      options={options.map((o) => ({ value: o.key, label: o.label }))}
      onChange={(next) => { if (next !== current) location.hash = pageHref(next) }} />
  )
}

export default PortfolioSegment
