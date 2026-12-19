import { breadcrumbGroup, pageHref, subnavPages } from '../navigationModel'
import { useNavModules } from './TopNav'

/**
 * P9-B2 / V7：一级导航下的二级导航（页头分段控件，例如“信号战绩 | 策略回测”）。子页列表与模块开关过滤均来自 navigationModel。
 * v5 W2（方案 5.1、7.2 第 8 项）：只有一页的工作区不渲染（subnavPages 返回空），看盘等页面多出一行高度。
 * Polymarket 数据源未配置时不列 Polymarket（v4 P5，useNavModules）。
 */
export function WorkspaceSubnav({ path, modules, className = '' }: { path: string; modules: Record<string, boolean>; className?: string }) {
  const pages = subnavPages(path, useNavModules(modules))
  if (pages.length === 0) return null
  return (
    <nav className={`workspace-subnav ${className}`} aria-label={`${breadcrumbGroup(path)}子页面`} data-subnav="">
      {pages.map((page) => {
        const on = page.path === path
        return (
          <a key={page.path} href={pageHref(page.path)} className={on ? 'on' : ''} aria-current={on ? 'page' : undefined}>
            {page.label}
          </a>
        )
      })}
    </nav>
  )
}
