import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronDown, Copy, CircleHelp, Database, ListChecks, LogOut, Puzzle, Rows3, Settings as SettingsIcon, SlidersHorizontal } from 'lucide-react'
import { api, type DataHealth } from '../api'
import { versionApi } from '../api/endpoints'
import type { VersionInfo } from '../api/types'
import { useUSMarket } from '../hooks/useUSMarket'
import { QUERY_KEYS, useQuery } from '../hooks/useQuery'
import { activeWorkspaceKey, navModules, pageHref, topNavItems, topNavSections, type TopNavItem } from '../navigationModel'
import { groupDomains } from '../dataHealthModel'
import { setDensity, useDensity } from '../density'
import { DENSITY_LABEL } from '../densityMode'
import { hasUnreadWhatsNew } from '../help/whatsNew'
import { onboardingProgress } from '../onboarding/onboardingModel'
import { OPEN_HELP_EVENT, OPEN_ONBOARDING_EVENT, useOnboarding } from '../onboarding/useOnboarding'
import { safeHref } from './markdownModel'
import { SOURCE_REPO, feedbackHref, sourceHref, versionText } from '../sourceLink'
import { useToast } from './Feedback'
import { Modal } from './Modal'
import { fetchDataHealth } from './HealthDot'
import { systemMenuProgress } from '../topBarModel'
import './shell.css'

/**
 * v4 P5：Polymarket 数据源配置变化（例如 P15 的页面内“一键启用”写入 polymarket.source 之后）时广播这个事件，
 * 导航会重新查一次数据源是否可用。
 */
export const PREDICT_SOURCE_EVENT = 'mt-predict-source-changed'

// 会话内缓存：顶栏、子页胶囊与命令面板共用一次 GET /api/pm（未配置时后端直接返回 configured: false）。
let predictReadyCache: boolean | undefined
let predictReadyInflight: Promise<boolean> | null = null

function loadPredictReady(): Promise<boolean> {
  predictReadyInflight ??= api.pm().then(
    // v4 P15：内置数据源可用（未启用时页面内一键启用）也算可用，Polymarket 子页不再因为没启用而从导航里消失。
    (state) => { const ready = state.configured || state.available === true; predictReadyCache = ready; return ready },
    () => false, // 查询失败不缓存，下次挂载再查；这次先按不可用处理
  ).finally(() => { predictReadyInflight = null })
  return predictReadyInflight
}

/** Polymarket 数据源是否已配置；模块关闭时不请求，返回 undefined。 */
function usePredictReady(enabled: boolean): boolean | undefined {
  const [ready, setReady] = useState(predictReadyCache)
  useEffect(() => {
    if (!enabled) return
    let alive = true
    const refresh = (force: boolean) => {
      if (force) predictReadyCache = undefined
      if (predictReadyCache !== undefined) { setReady(predictReadyCache); return }
      void loadPredictReady().then((next) => { if (alive) setReady(next) })
    }
    refresh(false)
    const onChanged = () => refresh(true)
    window.addEventListener(PREDICT_SOURCE_EVENT, onChanged)
    return () => { alive = false; window.removeEventListener(PREDICT_SOURCE_EVENT, onChanged) }
  }, [enabled])
  return enabled ? ready : undefined
}

/**
 * 导航用的模块开关：Polymarket 数据源未配置时只在导航里隐藏 Polymarket 子页；
 * v5 W2：美股插件可用时才有“美股”入口（与看盘页标签栏同一个判断，hooks/useUSMarket）。
 * signedIn=false（App 在登录前也会调用）：两个状态都要登录才能读，不发请求。
 */
export function useNavModules(modules: Record<string, boolean>, signedIn = true): Record<string, boolean> {
  const { installed: usInstalled } = useUSMarket(signedIn)
  return navModules(modules, usePredictReady(signedIn && modules.predict === true), usInstalled)
}

/** 关闭弹出菜单：Escape、点击菜单外部。 */
export function useDismiss(open: boolean, close: () => void, box: React.RefObject<HTMLElement | null>) {
  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') close() }
    const onPointer = (event: PointerEvent) => { if (!box.current?.contains(event.target as Node)) close() }
    window.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onPointer)
    return () => { window.removeEventListener('keydown', onKey); document.removeEventListener('pointerdown', onPointer) }
  }, [open, close, box])
}

function MenuLinks({ item, path, onPick }: { item: TopNavItem; path: string; onPick: () => void }) {
  return (
    <>
      {item.items.map((page) => (
        <a key={page.path} role="menuitem" href={pageHref(page.path)} onClick={onPick} aria-current={page.path === path ? 'page' : undefined}
          className={`topbar-menu-item ${page.path === path ? 'on' : ''}`}>
          {page.label}
        </a>
      ))}
    </>
  )
}

/** 顶栏下拉菜单（研究 ▾）：研究区各页，已按模块开关过滤；只剩两页时顶栏直接点进去，不用这个菜单（navigationModel.topNavItems）。 */
function NavMenu({ item, path, active }: { item: TopNavItem; path: string; active: boolean }) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  useDismiss(open, () => setOpen(false), box)
  useEffect(() => { setOpen(false) }, [path])
  return (
    <div ref={box} className="relative">
      <button type="button" className={`topnav-link ${active ? 'on' : ''}`} aria-haspopup="menu" aria-expanded={open}
        aria-current={active ? 'page' : undefined} onClick={() => setOpen((value) => !value)}>
        {item.label}<ChevronDown className="h-3.5 w-3.5" aria-hidden />
      </button>
      {open && (
        <div role="menu" aria-label={item.label} className="topbar-pop left-0 w-48 p-1">
          <MenuLinks item={item} path={path} onPick={() => setOpen(false)} />
        </div>
      )}
    </div>
  )
}

const SYSTEM_ICONS: Record<string, ReactNode> = {
  data: <Database className="h-3.5 w-3.5" aria-hidden />,
  plugins: <Puzzle className="h-3.5 w-3.5" aria-hidden />,
  settings: <SlidersHorizontal className="h-3.5 w-3.5" aria-hidden />,
}

/**
 * v5 W2（方案 5.2）系统菜单 ⚙：顶部上手进度条（全部完成后隐藏），下面依次是快捷键与帮助（?）、密度、数据健康（带异常数）、插件、系统设置、退出。
 * 原来顶栏的“上手 n/m”和 ? 按钮收进这里；清单与帮助面板仍由 OnboardingTopbar 常驻挂载（? 热键、⌘K 与设置页都靠它打开）。
 */
export function SystemMenu({ path, modules, onLogout }: { path: string; modules: Record<string, boolean>; onLogout: () => void }) {
  const item = topNavItems(modules).find((nav) => nav.key === 'system')!
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  useDismiss(open, () => setOpen(false), box)
  useEffect(() => { setOpen(false) }, [path])
  const active = activeWorkspaceKey(path) === 'system'
  const { data: onboarding } = useOnboarding(true)
  const progress = systemMenuProgress(onboarding, onboardingProgress(onboarding))
  const unreadNews = onboarding ? hasUnreadWhatsNew(onboarding.whatsNewSeen) : false
  const density = useDensity()
  // 数据健康与状态胶囊共用一份缓存（QUERY_KEYS.dataHealth），这里只读异常数。
  const health = useQuery<DataHealth>(QUERY_KEYS.dataHealth, fetchDataHealth, { staleMs: 60_000 }).data
  const problems = groupDomains(health?.domains).problems.length
  // v6.1 P2-9：菜单底部一行版本号（打开菜单时才取，1 小时内不重取），右侧是这个版本的源码链接（AGPL-3.0 第 13 条）和“反馈问题”。
  const build = useQuery<VersionInfo>(open ? 'app-version' : null, () => versionApi.get(), { staleMs: 3_600_000 }).data
  const [update, setUpdate] = useState('')
  useEffect(() => {
    if (!open) return
    let active = true
    void versionApi.check().then(tag => { if (active) setUpdate(tag) })
    return () => { active = false }
  }, [open])
  const [copying, setCopying] = useState(false)
  const [manualCopy, setManualCopy] = useState('')
  const toast = useToast()

  async function copyDiagnostics() {
    setCopying(true)
    try {
      const { text } = await versionApi.diagnostics()
      try {
        await navigator.clipboard.writeText(text)
        toast.success('诊断信息已复制，可粘贴到问题反馈中')
      } catch {
        setOpen(false)
        setManualCopy(text)
      }
    } catch {
      toast.warn('没能生成诊断信息，请稍后再试')
    } finally {
      setCopying(false)
    }
  }

  const fire = (event: string) => { setOpen(false); window.dispatchEvent(new CustomEvent(event)) }
  return (
    <div ref={box} className="relative">
      <button type="button" className={`topbar-btn w-8 justify-center px-0 ${active ? 'on' : ''}`} aria-haspopup="menu" aria-expanded={open}
        aria-label={`系统菜单：上手清单、快捷键与帮助、密度、数据健康、插件、系统设置、退出${unreadNews ? '（有没看过的新功能）' : ''}`}
        title="系统菜单" data-ux-block="system-menu" onClick={() => { setUpdate(''); setOpen((value) => !value) }}>
        <SettingsIcon className="h-4 w-4" aria-hidden />
        {unreadNews && <span className="onb-dot" aria-hidden />}
      </button>
      {open && (
        <div role="menu" aria-label="系统菜单" className="topbar-pop sys-menu">
          {progress && (
            <button type="button" role="menuitem" className="sys-menu-progress block w-full text-left" data-ux-block="onboarding-chip"
              aria-label={`上手清单：已完成 ${progress.done}/${progress.total}`} onClick={() => fire(OPEN_ONBOARDING_EVENT)}>
              <span className="flex items-center gap-2"><ListChecks className="h-3.5 w-3.5" aria-hidden />上手清单<span className="mono ml-auto">{progress.done}/{progress.total}</span></span>
              <span className="sys-menu-progress-bar" aria-hidden><span style={{ width: `${progress.percent}%` }} /></span>
            </button>
          )}
          <button type="button" role="menuitem" className="topbar-menu-item w-full text-left" data-ux-block="help-center" onClick={() => fire(OPEN_HELP_EVENT)}>
            <CircleHelp className="h-3.5 w-3.5" aria-hidden />快捷键与帮助
            {unreadNews ? <span className="sys-menu-hint">有新功能</span> : <kbd className="sys-menu-hint mono">?</kbd>}
          </button>
          <button type="button" role="menuitemradio" aria-checked={density === 'compact'} className="topbar-menu-item w-full text-left"
            title="切换界面密度（舒适 / 紧凑）" onClick={() => setDensity(density === 'compact' ? 'comfortable' : 'compact')}>
            <Rows3 className="h-3.5 w-3.5" aria-hidden />密度<span className="sys-menu-hint">{DENSITY_LABEL[density]}</span>
          </button>
          <div className="my-1 border-t border-[var(--line)]" role="separator" />
          {item.items.map((page) => (
            <a key={page.path} role="menuitem" href={pageHref(page.path)} onClick={() => setOpen(false)} aria-current={page.path === path ? 'page' : undefined}
              className={`topbar-menu-item ${page.path === path ? 'on' : ''}`}>
              {SYSTEM_ICONS[page.path]}{page.label}
              {page.path === 'data' && problems > 0 && <span className="sys-menu-count mono" aria-label={`${problems} 项异常`}>{problems}</span>}
            </a>
          ))}
          <div className="my-1 border-t border-[var(--line)]" role="separator" />
          <button type="button" role="menuitem" className="topbar-menu-item w-full text-left hover:text-[var(--bad)]" onClick={() => { setOpen(false); onLogout() }}>
            <LogOut className="h-3.5 w-3.5" aria-hidden />退出登录
          </button>
          <button type="button" role="menuitem" className="topbar-menu-item w-full text-left" disabled={copying}
            title="复制版本、数据库大小、异常项和最近错误摘要，供你自行粘贴" onClick={() => void copyDiagnostics()}>
            <Copy className="h-3.5 w-3.5" aria-hidden />{copying ? '正在生成…' : '复制诊断信息'}
          </button>
          {build && (
            <div className="flex flex-wrap items-baseline gap-x-2 px-2 pt-1 text-[11px] text-[var(--ink-3)]" data-app-version={build.version} data-app-commit={build.commit}>
              <span className="mono" title={`构建于 ${build.buildDate} · 分析引擎 ${build.engine}`}>
                版本 {versionText(build.version, build.commit)}
              </span>
              {/* noreferrer 不能去掉：不把本机或自建服务器的地址带给 GitHub。 */}
              <span className="ml-auto flex shrink-0 gap-2">
                <a role="menuitem" href={safeHref(sourceHref(build.commit))} target="_blank" rel="noopener noreferrer" title="这个版本的源代码（AGPL-3.0）"
                  className="text-inherit underline-offset-2 hover:underline">源码</a>
                <a role="menuitem" href={safeHref(feedbackHref(build.version, build.commit))} target="_blank" rel="noopener noreferrer" title="打开 GitHub 填写，只自动带上版本号"
                  className="text-inherit underline-offset-2 hover:underline">反馈问题</a>
              </span>
              {update && (
                <a role="menuitem" href={safeHref(`${SOURCE_REPO}/releases/tag/${update}`)} target="_blank" rel="noopener noreferrer"
                  className="mt-1 w-full text-xs text-[var(--accent)] underline-offset-2 hover:underline">有新版本 {update} · 看更新记录</a>
              )}
            </div>
          )}
        </div>
      )}
      {manualCopy && (
        <Modal title="请手动复制诊断信息" onClose={() => setManualCopy('')}>
          <textarea readOnly aria-label="诊断信息" className="input h-64 w-full" value={manualCopy} onFocus={(e) => e.currentTarget.select()} />
        </Modal>
      )}
    </div>
  )
}

/**
 * 顶部横排一级导航（≥1024px，方案 5.1）：今日 ｜ [A股 美股 加密] ｜ 云图 选股 资讯 策略 持仓 研究（开着研究笔记时是下拉）。系统在右侧 ⚙ 菜单。
 * 市场组胶囊里美股在美股插件可用时出现、加密在加密或 Polymarket 模块打开时出现；只剩 A股 时胶囊照样保留。
 * v5 的文字项一共 20 个字，1280 宽度下不再把“研究”“加密”折进“更多 ▾”。<1024px 沿用菜单按钮（MobileNavList）。
 */
export function TopNavLinks({ path, modules }: { path: string; modules: Record<string, boolean> }) {
  const active = activeWorkspaceKey(path)
  const sections = topNavSections(topNavItems(useNavModules(modules)).filter((item) => item.display !== 'icon'))
  return (
    <nav className="topnav hidden lg:flex" aria-label="一级导航" data-ux-block="top-nav">
      {sections.map((section) => {
        if (section.kind === 'market') {
          return (
            <div key="market" className="nav-market" role="group" aria-label="市场" data-ux-block="market-group">
              {section.items.map((item) => (
                <a key={item.key} href={pageHref(item.entry)} className={`nav-market-tab ${item.key === active ? 'on' : ''}`}
                  aria-current={item.key === active ? 'page' : undefined} data-nav-key={item.key}>
                  {item.label}
                </a>
              ))}
            </div>
          )
        }
        const item = section.item
        return item.display === 'menu'
          ? <NavMenu key={item.key} item={item} path={path} active={item.key === active} />
          : (
            <a key={item.key} href={pageHref(item.entry)} className={`topnav-link ${item.key === active ? 'on' : ''}`}
              aria-current={item.key === active ? 'page' : undefined} data-nav-key={item.key}>
              {item.label}
            </a>
          )
      })}
    </nav>
  )
}

/** 窄屏（<1024px）菜单内容：一级入口（美股、加密只在可用时出现），各自的子页平铺在下面。 */
export function MobileNavList({ path, modules, onPick, footer }: { path: string; modules: Record<string, boolean>; onPick: () => void; footer?: ReactNode }) {
  const active = activeWorkspaceKey(path)
  const items = topNavItems(useNavModules(modules))
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 py-3">
      <nav aria-label="一级导航" className="flex flex-col gap-0.5">
        {items.map((item) => (
          <div key={item.key} className="flex flex-col">
            <a href={pageHref(item.entry)} onClick={onPick} aria-current={item.key === active ? 'page' : undefined}
              className={`rounded-lg px-2.5 py-2 text-[13px] font-medium no-underline ${item.key === active ? 'bg-[var(--accent-soft)] text-[var(--accent)]' : 'text-[var(--ink)] hover:bg-[var(--panel-2)]'}`}>
              {item.label}
            </a>
            {item.items.length > 1 && (
              <div className="mb-1 ml-3 flex flex-col border-l border-[var(--line)] pl-2">
                {item.items.map((page) => (
                  <a key={page.path} href={pageHref(page.path)} onClick={onPick} aria-current={page.path === path ? 'page' : undefined}
                    className={`rounded-md px-2 py-1.5 text-sm no-underline ${page.path === path ? 'text-[var(--accent)]' : 'text-[var(--ink-2)] hover:text-[var(--ink)]'}`}>
                    {page.label}
                  </a>
                ))}
              </div>
            )}
          </div>
        ))}
      </nav>
      {footer}
    </div>
  )
}
