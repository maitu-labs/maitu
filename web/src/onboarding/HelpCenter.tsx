import { useEffect, useRef } from 'react'
import { hashHref } from '../ui/stateViewsModel'
import { ListChecks } from 'lucide-react'
import { latestWhatsNewId, unreadWhatsNew, WHATS_NEW } from '../help/whatsNew'
import { useHelpRegistry } from '../ui/helpLoader'
import { HelpDrawer, PageHelpContent, ShortcutList } from '../ui/HelpDrawer'
import { onboardingProgress, type OnboardingState } from './onboardingModel'
import { updateOnboarding } from './useOnboarding'

/**
 * 顶栏 ? 与页面空白处按 ? 打开（v4 P14，方案第 9 节④）：新功能（没看过的标“新”）、上手清单入口、
 * 全局快捷键与“这一页怎么用”。打开即记为看过最新版本，顶栏 ? 上的小点消失。
 * v5 L3（方案 4.5）：从居中弹窗改为右侧帮助抽屉（ui/HelpDrawer），和页面标题 ⓘ 打开的是同一个抽屉；导出与参数不变。
 */
export default function HelpCenter({ page, state, onClose, onOpenChecklist }: {
  page: string
  state: OnboardingState | undefined
  onClose: () => void
  onOpenChecklist: () => void
}) {
  const [registry, failed] = useHelpRegistry(true)
  // 打开那一刻哪些是新的：记为已读后仍在本次打开里标“新”。
  const unread = useRef(new Set(unreadWhatsNew(state?.whatsNewSeen).map((release) => release.id))).current
  const latest = latestWhatsNewId()
  const seen = state?.whatsNewSeen
  useEffect(() => {
    if (latest && seen !== latest) void updateOnboarding({ whatsNewSeen: latest }).catch(() => undefined)
  }, [latest, seen])

  const progress = onboardingProgress(state)
  const pageEntry = registry?.pageHelpFor(page)
  const blocks = pageEntry ? pageEntry.blocks.flatMap((key) => { const item = registry?.helpFor(key); return item ? [{ key, entry: item }] : [] }) : []

  return (
    <HelpDrawer title="帮助与新功能" onClose={onClose}>
      <div className="grid gap-5">
        <section aria-label="新功能">
          <h3 className="mt-0 mb-2 text-sm font-semibold">新功能</h3>
          {WHATS_NEW.map((release) => (
            <div key={release.id} className="mb-3">
              <div className="mb-1.5 flex items-center gap-2 text-xs text-[var(--ink-2)]">
                <strong className="text-[var(--ink)]">{release.title}</strong>
                <span className="mono">{release.date}</span>
                {unread.has(release.id) && <span className="tag tag-ok">新</span>}
              </div>
              <ul className="onb-news">
                {release.items.map((item) => (
                  <li key={item.title}>
                    <strong className="text-[13px]">{item.title}</strong>
                    <p>{item.detail}</p>
                    <a href={hashHref(item.href)} onClick={onClose}>{item.linkLabel} →</a>
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </section>

        <section aria-label="上手清单" className="flex flex-wrap items-center gap-3 rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-3">
          <ListChecks className="h-5 w-5 shrink-0 text-[var(--accent)]" aria-hidden />
          <div className="min-w-0 flex-1 text-xs text-[var(--ink-2)]">
            <strong className="block text-[13px] text-[var(--ink)]">上手清单 {state ? `${progress.done}/${progress.total}` : ''}</strong>
            每天开盘前、盘中、收盘后各看哪一页，以及上手要做的几件事（做了自动打勾）。
          </div>
          <button type="button" className="btn btn-primary" onClick={() => { onClose(); onOpenChecklist() }}>打开上手清单</button>
        </section>

        {failed
          ? <p className="m-0 text-sm text-[var(--ink-2)]">快捷键与页面说明没有加载出来，请刷新页面后再试。</p>
          : !registry
            ? <p className="m-0 text-sm text-[var(--ink-2)]">正在加载…</p>
            : <div className="page-help">
              <h3 className="mt-0">快捷键（任何页面）</h3>
              <ShortcutList items={registry.GLOBAL_SHORTCUTS} />
              {pageEntry && <>
                <h3>这一页：{pageEntry.title}</h3>
                <p className="m-0 text-sm text-[var(--ink-2)]">{pageEntry.summary}</p>
                <PageHelpContent page={pageEntry} blocks={blocks} />
              </>}
            </div>}
      </div>
    </HelpDrawer>
  )
}
