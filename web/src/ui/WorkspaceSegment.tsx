import { useUIModules } from '../hooks/useUIModules'
import { pageHref, segmentPages } from '../navigationModel'
import { Segmented } from './Segmented'
import { useNavModules } from './TopNav'

/**
 * v5 W11b：页内的工作区分段（方案 5.1：有多个子页的工作区用 32px 分段控件切换），替代外壳那一整行二级导航。
 * 现在给加密工作区用：加密页放在左栏顶部，Polymarket 页放在页头，“加密行情 ｜ Polymarket”。
 * 子页列表与顶栏同口径（模块开关、Polymarket 数据源未配置时不列）；只剩一页时不渲染。
 */
export function WorkspaceSegment({ path, className }: { path: string; className?: string }) {
  const { modules } = useUIModules()
  const nav = useNavModules(modules ?? {})
  const pages = modules ? segmentPages(path, nav) : []
  if (pages.length === 0) return null
  return (
    <div className={className} data-ux-block="workspace-segment">
      <Segmented<string> size="sm" aria-label="加密子页面" value={path}
        options={pages.map((page) => ({ value: page.path, label: page.label }))}
        onChange={(next) => { if (next !== path) location.hash = pageHref(next) }} />
    </div>
  )
}
