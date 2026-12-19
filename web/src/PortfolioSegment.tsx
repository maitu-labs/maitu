import { useEffect, useState } from 'react'
import { api } from './api'
import { useUIModules } from './hooks/useUIModules'
import { pageHref } from './navigationModel'
import { portfolioSegments, portfolioTabQuery, type PortfolioSegment as SegmentKey } from './pages/portfolio/portfolioModel'
import { Segmented } from './ui/Segmented'

/**
 * v6 W5（方案 6.5、D9）：持仓页页头的一层分段“持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合”。前三段是 #/portfolio?tab=…，
 * 目标组合仍走 #/portfolio/plans，且在建了组合之后才出现。只剩一段时不渲染。
 * current 兼容 v5 的写法：'sim' 等于“持仓”，'portfolio' 等于“目标组合”（目标组合页 Portfolio.tsx 这样传）。
 * portfolios 不传时自己读一次组合列表（模拟盘页），目标组合页直接传列表长度。
 */
export function PortfolioSegment({ current, portfolios }: { current: SegmentKey | 'sim' | 'portfolio'; portfolios?: number }) {
  const { modules } = useUIModules()
  const [count, setCount] = useState<number | null>(portfolios ?? null)
  useEffect(() => {
    if (portfolios != null) { setCount(portfolios); return }
    let active = true
    api.portfolios().then((list) => { if (active) setCount(list.length) }, () => { if (active) setCount(0) })
    return () => { active = false }
  }, [portfolios])
  const value: SegmentKey = current === 'sim' ? 'holdings' : current === 'portfolio' ? 'plans' : current
  const options = portfolioSegments({
    current: value, portfolios: count ?? 0, simOn: modules?.sim !== false, portfolioOn: modules?.portfolio !== false,
  })
  if (options.length === 0) return null
  return (
    <span className="ml-2 inline-flex" data-ux-block="portfolio-tabs">
      <Segmented<SegmentKey> size="sm" aria-label="持仓分段" value={value}
        options={options.map((o) => ({ value: o.key, label: o.label }))}
        onChange={(next) => { if (next !== value) location.hash = next === 'plans' ? pageHref('portfolio') : pageHref('sim', portfolioTabQuery(next)) }} />
    </span>
  )
}

export default PortfolioSegment
