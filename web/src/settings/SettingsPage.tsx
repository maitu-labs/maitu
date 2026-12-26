import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { Bell, Bot, ChevronRight, Database, HardDrive, History, LayoutGrid, MoreHorizontal, Network, RefreshCw, Search, ShieldCheck, SlidersHorizontal, type LucideIcon } from 'lucide-react'
import { api, type AIConfigResp, type AppConfig, type AppConfigResp, type AppConfigSaveResp } from '../api'
import AISettingsTab from './AISettingsTab'
import { withSavedAI } from './aiSettings'
import { ModuleSwitches } from './ModuleSwitches'
import { isMoreSettingsTab, isSettingsHash, parseSettingsItem, parseSettingsTab, settingsTabHash, SETTINGS_COMMON_TABS, SETTINGS_MORE_TABS, SETTINGS_TAB_HINT, SETTINGS_TAB_LABEL, type SettingsTab } from '../settingsTab'
import { onTabListKeyDown } from '../ui/tabKeys'
import { LoadingState } from '../ui/StateViews'
import { PageHeader } from '../ui/PageHeader'
import { useToast } from '../ui/Feedback'
import { firstChangeHint } from './instantChange'
import { AuditGroup } from './AuditGroup'
import { DataSyncGroup } from './DataSyncGroup'
import { GeneralSettings } from './GeneralSettings'
import { NetworkGroup } from './NetworkGroup'
import { NotifyGroup } from './NotifyGroup'
import { SecurityGroup } from './SecurityGroup'
import { searchSettings, visibleSettingItems, type SettingItem } from './settingsIndex'
import { useUSMarket } from '../hooks/useUSMarket'
import { StorageGroup } from './StorageGroup'
import './controls.css'
import './settings.css'


const TAB_ICON: Record<SettingsTab, LucideIcon> = {
  general: SlidersHorizontal, notify: Bell, data: Database, network: Network, ai: Bot,
  modules: LayoutGrid, storage: HardDrive, security: ShieldCheck, audit: History,
}

/**
 * v4 P7 系统设置（方案 7.10、2.4）：左侧常用 4 组和“更多”（v11 P5）+ 顶部搜索，右侧一次显示一个分组。
 * 开关与选项改了立即生效（提示里 5 秒内可撤销）；网络、AI 密钥与登录口令这三处显式保存，每组最多一个“保存”。
 * 地址：#/system/settings?tab=<分组>&item=<设置项>，旧的 ?tab= 名都还能用（settingsTab.ts）。
 */
export default function SettingsPage() {
  const [tab, setTabState] = useState<SettingsTab>(() => parseSettingsTab(location.hash))
  const [focusItem, setFocusItem] = useState(() => parseSettingsItem(location.hash))
  const [moreOpen, setMoreOpen] = useState(() => isMoreSettingsTab(parseSettingsTab(location.hash)))
  const [cfgResp, setCfgResp] = useState<AppConfigResp | null>(null)
  const [cfgError, setCfgError] = useState('')
  const [auditKey, setAuditKey] = useState(0)
  const contentRef = useRef<HTMLDivElement>(null)
  const navRef = useRef<HTMLElement>(null)

  // 切到哪一组（点击、链接、⌘K、搜索）都走这里：目标在“更多”里就把它展开。
  const showTab = useCallback((next: SettingsTab) => {
    setTabState(next)
    if (isMoreSettingsTab(next)) setMoreOpen(true)
  }, [])

  // 已在设置页时点 #/system/settings?tab=… 的链接（AI 抽屉、⌘K、页面里的“去设置”）也要切换分组；旧 tab 名就地改写成新名。
  useEffect(() => {
    const sync = () => {
      if (!isSettingsHash(location.hash)) return
      const next = parseSettingsTab(location.hash)
      showTab(next)
      setFocusItem(parseSettingsItem(location.hash))
      const hash = settingsTabHash(location.hash, next)
      if (hash !== location.hash) history.replaceState(history.state, '', hash)
    }
    sync()
    window.addEventListener('hashchange', sync)
    return () => window.removeEventListener('hashchange', sync)
  }, [showTab])

  const goTo = useCallback((next: SettingsTab, item: string | null = null) => {
    showTab(next)
    setFocusItem(item ?? '')
    const hash = settingsTabHash(location.hash, next, item)
    if (hash !== location.hash) history.replaceState(history.state, '', hash)
  }, [showTab])

  // 窄屏的分组导航是横向一排：选中的分组居中；手动展开“更多”时把它移到最左，露出后面的分组。
  useEffect(() => { scrollNavTo(navRef.current, '[aria-selected="true"]', 'center') }, [tab])
  const toggleMore = () => {
    setMoreOpen(!moreOpen)
    if (!moreOpen) window.requestAnimationFrame(() => scrollNavTo(navRef.current, '.settings-more', 'start'))
  }

  const loadConfig = useCallback(() => {
    setCfgError('')
    api.appConfig().then(setCfgResp, (e: Error) => setCfgError(e.message || '系统配置读取失败'))
  }, [])
  useEffect(loadConfig, [loadConfig])

  // 即时生效与显式保存后，都把服务端返回的最新配置写回共享快照，避免别的分组拿旧快照整份保存时把它改回去。
  // 第一次在设置页改东西时弹一次说明（以后不再弹）：改了就生效、5 秒内可撤销、哪三处要点“保存”。
  const toast = useToast()
  const hintOnce = useCallback(() => firstChangeHint((text) => toast.info(text)), [toast])
  const onConfig = useCallback((config: AppConfig) => { setCfgResp((r) => (r ? { ...r, config } : r)); hintOnce() }, [hintOnce])
  const onSaved = useCallback((r: AppConfigSaveResp) => onConfig(r.config), [onConfig])
  const onAISaved = useCallback((r: AIConfigResp) => {
    setCfgResp((cur) => (cur ? { ...cur, config: withSavedAI(cur.config, r), aiStatus: r.status } : cur))
    setAuditKey((k) => k + 1)
    hintOnce()
  }, [hintOnce])
  const onAudit = useCallback(() => { setAuditKey((k) => k + 1); hintOnce() }, [hintOnce])

  // 搜索或 ?item= 定位：分组渲染出来后滚到那一行并闪一下。
  useEffect(() => {
    if (!focusItem) return
    let tries = 0
    let timer = 0
    const find = () => {
      const el = contentRef.current?.querySelector<HTMLElement>(`[data-setting-key="${CSS.escape(focusItem)}"]`)
      if (!el) {
        if (++tries < 20) timer = window.setTimeout(find, 150)
        return
      }
      // 折叠着的设置（AI 高级参数、调用记录、MCP 接入）先展开；展开后可能比一屏高，滚到它的标题。
      const fold = el.closest('details')
      if (fold) fold.open = true
      ;(fold?.querySelector('summary') ?? el).scrollIntoView({ block: 'center', behavior: 'smooth' })
      el.classList.remove('setting-flash')
      void el.offsetWidth
      el.classList.add('setting-flash')
      const control = el.querySelector<HTMLElement>('[role=switch],[role=radio][tabindex="0"],input,select,button')
      control?.focus({ preventScroll: true })
    }
    find()
    return () => window.clearTimeout(timer)
  }, [focusItem, tab])

  const needsConfig = tab === 'notify' || tab === 'data' || tab === 'network' || tab === 'storage'
  const config = cfgResp?.config ?? null

  const tabList = (tabs: readonly SettingsTab[], label: string, id?: string) => (
    <div role="tablist" id={id} aria-label={label} aria-orientation="vertical" onKeyDown={(e) => onTabListKeyDown({
      // 竖排导航：↑↓ 与 ←→ 一样在分组间移动（窄屏变成横排时 ←→ 更顺手）。
      key: e.key === 'ArrowDown' ? 'ArrowRight' : e.key === 'ArrowUp' ? 'ArrowLeft' : e.key,
      target: e.target, currentTarget: e.currentTarget, preventDefault: () => e.preventDefault(),
    })}>
      {tabs.map((key, index) => {
        const Icon = TAB_ICON[key]
        const focusable = tabs.includes(tab) ? tab === key : index === 0
        return (
          <button key={key} type="button" role="tab" id={`settings-tab-${key}`} aria-controls="settings-panel" aria-selected={tab === key} tabIndex={focusable ? 0 : -1}
            title={SETTINGS_TAB_HINT[key]} data-ux-block="settings-group" data-help-key="settings-group" data-group={key} onClick={() => goTo(key)}>
            <Icon aria-hidden />{SETTINGS_TAB_LABEL[key]}
          </button>
        )
      })}
    </div>
  )

  return (
    <div className="page settings-page">
      <div className="settings-head">
        {/* v5 W10（D2c）：顶部常驻的“改了就生效”提示改成第一次修改时弹一次（firstChangeHint）。 */}
        <PageHeader title="系统设置" page="settings" />
        <SettingsSearch onPick={(item) => goTo(item.group, item.key)} />
      </div>

      {cfgError && needsConfig && (
        <div className="error flex flex-wrap items-center gap-2" role="alert">
          <span>系统配置读取失败：{cfgError}。依赖配置的设置先暂停修改，以免用不完整的配置覆盖服务端。</span>
          <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={loadConfig}><RefreshCw className="h-3.5 w-3.5" aria-hidden />重试</button>
        </div>
      )}

      <div className="settings-layout">
        <nav className="settings-nav" aria-label="设置分组" ref={navRef}>
          {tabList(SETTINGS_COMMON_TABS, '常用设置')}
          <button type="button" className={`settings-more ${!moreOpen && isMoreSettingsTab(tab) ? 'on' : ''}`} aria-expanded={moreOpen} aria-controls={moreOpen ? 'settings-more-tabs' : undefined} onClick={toggleMore}>
            <MoreHorizontal aria-hidden />更多<ChevronRight className="settings-more-arrow" aria-hidden />
          </button>
          {moreOpen && tabList(SETTINGS_MORE_TABS, '更多设置', 'settings-more-tabs')}
        </nav>
        <div className="settings-content" id="settings-panel" role="tabpanel" aria-label={SETTINGS_TAB_LABEL[tab]} ref={contentRef}>
          <div className="settings-group-intro">
            <h2>{SETTINGS_TAB_LABEL[tab]}</h2>
          </div>
          {tab === 'general' && <GeneralSettings />}
          {tab === 'notify' && <NotifyGroup config={config} onConfig={onConfig} onAudit={onAudit} />}
          {tab === 'data' && <DataSyncGroup config={config} onConfig={onConfig} onAudit={onAudit} />}
          {tab === 'network' && (cfgResp ? <NetworkGroup resp={cfgResp} onSaved={onSaved} onAudit={onAudit} /> : !cfgError && <LoadingState inline label="正在读取网络设置" />)}
          {tab === 'ai' && <AISettingsTab onSaved={onAISaved} onConfig={onConfig} onAudit={onAudit} />}
          {tab === 'modules' && <ModuleSwitches onChanged={onAudit} />}
          {tab === 'storage' && (cfgResp ? <StorageGroup resp={cfgResp} onAudit={onAudit} /> : !cfgError && <LoadingState inline label="正在读取存储信息" />)}
          {tab === 'security' && <SecurityGroup onAudit={onAudit} />}
          {tab === 'audit' && <AuditGroup reloadKey={auditKey} />}
        </div>
      </div>
    </div>
  )
}

/** 只横向滚动分组导航（窄屏），不动页面的纵向位置；宽屏没有横向溢出，等于不做。 */
function scrollNavTo(nav: HTMLElement | null, selector: string, align: 'start' | 'center') {
  const el = nav?.querySelector(selector)
  if (!nav || !el) return
  const box = nav.getBoundingClientRect()
  const item = el.getBoundingClientRect()
  nav.scrollLeft += item.left - box.left - (align === 'center' ? (box.width - item.width) / 2 : 0)
}

/** 顶部搜索：搜设置项的名称、说明与同义词；↑↓ 选择，回车跳到那一行，Esc 清空。 */
function SettingsSearch({ onPick }: { onPick: (item: SettingItem) => void }) {
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const { installed: usInstalled } = useUSMarket()
  const results = searchSettings(query, 10, visibleSettingItems({ usMarket: usInstalled }))
  const pick = (item: SettingItem | undefined) => {
    if (!item) return
    onPick(item)
    setOpen(false)
    setQuery('')
  }
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); setActive((i) => Math.min(i + 1, results.length - 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setActive((i) => Math.max(i - 1, 0)) }
    else if (e.key === 'Enter') { e.preventDefault(); pick(results[active]) }
    else if (e.key === 'Escape') { setQuery(''); setOpen(false) }
  }
  const showList = open && query.trim().length > 0
  return (
    <div className="settings-search" data-ux-block="settings-search" data-help-key="settings-search">
      <Search size={14} aria-hidden />
      <input type="search" role="combobox" aria-expanded={showList} aria-controls="settings-search-results" aria-autocomplete="list"
        aria-activedescendant={showList && results[active] ? `settings-hit-${active}` : undefined}
        aria-label="搜索设置" placeholder="搜索设置，例如“免打扰”“资讯源”“口令”" value={query}
        onChange={(e) => { setQuery(e.target.value); setActive(0); setOpen(true) }} onFocus={() => setOpen(true)}
        onBlur={() => window.setTimeout(() => setOpen(false), 150)} onKeyDown={onKeyDown} />
      {showList && (
        <ul className="settings-results" id="settings-search-results" role="listbox" aria-label="搜索结果">
          {results.length === 0 ? <li className="settings-results-empty">没有找到“{query.trim()}”相关的设置</li> : results.map((item, i) => (
            <li key={item.key} id={`settings-hit-${i}`} role="option" aria-selected={i === active}>
              <button type="button" tabIndex={-1} onMouseDown={(e) => e.preventDefault()} onClick={() => pick(item)}>
                <strong>{item.title} · {SETTINGS_TAB_LABEL[item.group]}</strong>
                <span>{item.desc}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
