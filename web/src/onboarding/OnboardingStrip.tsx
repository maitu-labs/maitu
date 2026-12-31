import { useEffect } from 'react'
import { ArrowRight, ListChecks } from 'lucide-react'
import { hashHref } from '../ui/stateViewsModel'
import { useToast } from '../ui/Feedback'
import { HelpTip } from '../ui/HelpTip'
import { onboardingPlacement, onboardingProgress } from './onboardingModel'
import { WatchSearch } from './WatchSearch'
import type { OpenOnboardingDetail } from './OnboardingTopbar'
import { OPEN_ONBOARDING_EVENT, refreshOnboardingOnReturn, updateOnboarding, useOnboarding } from './useOnboarding'

const openPanel = (detail: OpenOnboardingDetail = {}) => window.dispatchEvent(new CustomEvent(OPEN_ONBOARDING_EVENT, { detail }))

/**
 * 首页最上面的上手条（v4 P14，方案第 9 节①）：一行，写进度和下一步，不挡首页首屏四块；
 * “收起”后只在顶栏留“上手 n/m”。完整清单与“每天看哪里”在顶栏打开的面板里。
 */
export function OnboardingStrip() {
  const { data: state } = useOnboarding(true)
  const toast = useToast()
  // 回到首页时重取进度：在设置页调了通知阈值、在别处加了自选后，上手条不再停在旧的“下一步”。
  useEffect(() => { refreshOnboardingOnReturn() }, [])
  if (!state || onboardingPlacement(state) !== 'strip') return null
  const progress = onboardingProgress(state)
  const pct = progress.total ? Math.round((progress.done / progress.total) * 100) : 0
  const next = progress.next
  const update = (body: { collapsed?: boolean; dismissed?: boolean }, message: string) => {
    updateOnboarding(body).then(() => toast.info(message), (err: Error) => toast.error(`没有保存成功：${err.message}`))
  }

  return (
    <section className="onb-strip" data-ux-block="onboarding" data-help-key="onboarding" aria-label={`上手清单 ${progress.done}/${progress.total}`}>
      <ListChecks className="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden />
      <strong>上手清单 {progress.done}/{progress.total}</strong>
      <span className="onb-bar" aria-hidden><i style={{ width: `${pct}%` }} /></span>
      {progress.complete && !next
        ? <span className="onb-strip-next"><span>都完成了。每天看哪里、每块怎么用，随时点顶栏 ? 再看。</span></span>
        : next && (
          <span className="onb-strip-next">
            <span>下一步：<strong>{next.title}</strong></span>
            {next.key === 'watchlist' ? <WatchSearch ready={state.facts.searchReady} />
              : next.key === 'screener' && state.facts.screenerPending ? <span className="onb-wait">{state.facts.screenerNote}</span>
                : <a className="inline-flex shrink-0 items-center gap-0.5" href={hashHref(next.href)}>{next.hrefLabel}<ArrowRight className="h-3 w-3" aria-hidden /></a>}
          </span>
        )}
      <span className="onb-strip-actions">
        {/* 上手条自己的 ⓘ 放在右侧操作区，不挨着“下一步：读懂仓位建议（点开 ⓘ）”，免得误点成这一个。 */}
        <HelpTip helpKey="onboarding" label="上手清单" />
        <button type="button" className="btn btn-ghost" onClick={() => openPanel()}>每天看哪里 · 全部 {progress.total} 项</button>
        {progress.complete
          ? <button type="button" className="btn btn-ghost" onClick={() => update({ dismissed: true }, '已隐藏上手清单，可从顶栏 ? 重新打开')}>不再显示</button>
          : <button type="button" className="btn btn-ghost" aria-label="收起上手条（顶栏仍保留“上手”进度）" onClick={() => update({ collapsed: true }, '已收起，顶栏“上手”随时打开')}>收起</button>}
      </span>
    </section>
  )
}
