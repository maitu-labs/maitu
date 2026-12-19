import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { isHelpHotkey } from '../ui/controlsModel'
import { LEGACY_GUIDE_EVENT, OPEN_HELP_EVENT, OPEN_ONBOARDING_EVENT, updateOnboarding, useOnboarding, useOnboardingTracker } from './useOnboarding'
import './onboarding.css'

// v4 P14：上手清单面板与帮助弹窗（按需加载）。
// v5 W2（方案 5.2）：顶栏的“上手 n/m”和 ? 按钮收进系统菜单 ⚙（ui/TopNav.tsx 的 SystemMenu，进度条与“有新功能”提示在那里）；
// 这个组件不再画按钮，只常驻挂载：? 热键、⌘K、设置页与首页上手条发的打开事件、页面访问打勾都靠它。
const OnboardingPanel = lazy(() => import('./OnboardingPanel'))
const HelpCenter = lazy(() => import('./HelpCenter'))

export type OpenOnboardingDetail = { paste?: boolean }

function isEditable(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  return target.isContentEditable || target.closest('input, textarea, select, [contenteditable="true"], [role="textbox"], [role="combobox"]') !== null
}

export function OnboardingTopbar({ path }: { path: string }) {
  const { data: state } = useOnboarding(true)
  const [panel, setPanel] = useState<OpenOnboardingDetail | null>(null)
  const [helpOpen, setHelpOpen] = useState(false)
  // 清单面板的锚点（点它不算点外面、关闭后焦点回到它）：系统菜单的 ⚙ 按钮。
  const anchorRef = useRef<HTMLElement | null>(null)
  const dismissed = state?.dismissed === true
  const dismissedRef = useRef(dismissed)
  useEffect(() => { dismissedRef.current = dismissed }, [dismissed])

  useOnboardingTracker(path, state !== undefined)

  const openPanel = useCallback((detail: OpenOnboardingDetail = {}) => {
    // 从 ? 帮助、⌘K 或设置页重新打开已隐藏的清单：恢复显示（首页上手条一并展开）。
    if (dismissedRef.current) void updateOnboarding({ dismissed: false }).catch(() => undefined)
    anchorRef.current = document.querySelector<HTMLElement>('[data-ux-block="system-menu"]')
    setHelpOpen(false)
    setPanel(detail)
  }, [])

  useEffect(() => {
    const onOpen = (event: Event) => openPanel((event as CustomEvent<OpenOnboardingDetail | undefined>).detail ?? {})
    const onHelp = () => { setPanel(null); setHelpOpen(true) }
    // 在页面空白处按 ?：输入框里、组合键、已有弹窗时不响应（与 P3 的快捷键面板同一判断）。
    const onKey = (event: KeyboardEvent) => {
      const hit = isHelpHotkey({
        key: event.key, ctrlKey: event.ctrlKey, metaKey: event.metaKey, altKey: event.altKey, isComposing: event.isComposing, defaultPrevented: event.defaultPrevented,
        editable: isEditable(event.target) || isEditable(document.activeElement),
        dialogOpen: document.querySelector('dialog[open], [role="dialog"], [role="alertdialog"], [aria-modal="true"]') !== null,
      })
      if (!hit) return
      event.preventDefault()
      onHelp()
    }
    window.addEventListener(OPEN_ONBOARDING_EVENT, onOpen)
    window.addEventListener(LEGACY_GUIDE_EVENT, onOpen)
    window.addEventListener(OPEN_HELP_EVENT, onHelp)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener(OPEN_ONBOARDING_EVENT, onOpen)
      window.removeEventListener(LEGACY_GUIDE_EVENT, onOpen)
      window.removeEventListener(OPEN_HELP_EVENT, onHelp)
      window.removeEventListener('keydown', onKey)
    }
  }, [openPanel])

  const closePanel = useCallback(() => setPanel(null), [])
  const closeHelp = useCallback(() => setHelpOpen(false), [])

  return (
    <>
      {panel && state && (
        <Suspense fallback={null}>
          <OnboardingPanel state={state} openPaste={panel.paste === true} anchor={anchorRef} onClose={closePanel} />
        </Suspense>
      )}
      {helpOpen && (
        <Suspense fallback={null}>
          <HelpCenter page={path} state={state} onClose={closeHelp} onOpenChecklist={() => openPanel()} />
        </Suspense>
      )}
    </>
  )
}
