import { useEffect, useState } from 'react'
import { api } from '../api'
import type { OnboardingUpdate } from '../api/types'
import { queryCache, useQuery } from '../hooks/useQuery'
import { markForClick, marksForRoute, pendingMarks, shouldRefreshOnReturn, shouldRetryRouteMark, withMarks, type OnboardingKey, type OnboardingState } from './onboardingModel'

// v4 P14：上手清单的数据与自动打勾。进度在共享缓存里（外壳的顶栏“上手 n/m”、首页上手条、清单面板看同一份）。

export const ONBOARDING_QUERY_KEY = 'onboarding'
/** 打开上手清单面板（⌘K、? 帮助、设置页“新手向导”都发这个事件）。 */
export const OPEN_ONBOARDING_EVENT = 'mt-open-onboarding'
/** 旧事件名：设置页“新手向导与功能定制”按钮仍发它，改为打开上手清单。 */
export const LEGACY_GUIDE_EVENT = 'mt-open-guide'
/** 打开“帮助与新功能”（顶栏 ?、⌘K）。 */
export const OPEN_HELP_EVENT = 'mt-open-help'
export const WATCH_SEARCH_EVENT = 'mt-watch-search'
export const WATCH_ADDED_EVENT = 'mt-watch-added'

/** 只在确认写入成功后通知。首页没挂载时，下一次进入会读新名单。 */
export function watchAdded() {
  refreshOnboarding()
  window.dispatchEvent(new Event(WATCH_ADDED_EVENT))
}

const STALE_MS = 5 * 60_000

export function fetchOnboarding(): Promise<OnboardingState> {
  return api.onboarding()
}

// 首屏不等上手进度：浏览器空闲后（最迟 2 秒）才取，不占首页首屏的请求预算（方案 10.4）。
let idlePassed = false
const idleWaiters = new Set<() => void>()
function armAfterIdle() {
  if (typeof window === 'undefined') return
  const done = () => { idlePassed = true; for (const wake of idleWaiters) wake(); idleWaiters.clear() }
  const ric = (window as Window & { requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number }).requestIdleCallback
  if (ric) ric(done, { timeout: 2000 })
  else window.setTimeout(done, 1200)
}
let armed = false

function useAfterIdle(): boolean {
  const [passed, setPassed] = useState(idlePassed)
  useEffect(() => {
    if (passed) return
    const wake = () => setPassed(true)
    idleWaiters.add(wake)
    if (!armed) { armed = true; armAfterIdle() }
    return () => { idleWaiters.delete(wake) }
  }, [passed])
  return passed
}

export function useOnboarding(enabled: boolean) {
  const ready = useAfterIdle()
  return useQuery<OnboardingState>(enabled && ready ? ONBOARDING_QUERY_KEY : null, fetchOnboarding, { staleMs: STALE_MS })
}

function current(): OnboardingState | undefined {
  return queryCache.get<OnboardingState>(ONBOARDING_QUERY_KEY).data
}

/** 收起、隐藏、记已读版本：先改本地缓存（界面立即响应），服务端返回后以服务端为准；失败时退回原值。 */
export async function updateOnboarding(body: OnboardingUpdate): Promise<void> {
  const before = current()
  if (before) {
    const next: OnboardingState = { ...before }
    if (body.collapsed !== undefined) next.collapsed = body.collapsed
    if (body.dismissed !== undefined) {
      next.dismissed = body.dismissed
      if (!body.dismissed && body.collapsed === undefined) next.collapsed = false
    }
    if (body.whatsNewSeen !== undefined) next.whatsNewSeen = body.whatsNewSeen
    queryCache.set(ONBOARDING_QUERY_KEY, next)
  }
  try {
    queryCache.set(ONBOARDING_QUERY_KEY, await api.updateOnboarding(body))
  } catch (error) {
    if (before) queryCache.set(ONBOARDING_QUERY_KEY, before)
    throw error
  }
}

/** 上报前端观察到的完成项（已打勾的不再上报）；本地先打勾，上报失败也不打扰用户，下次再报。 */
export function markOnboarding(keys: readonly OnboardingKey[]): void {
  const state = current()
  if (!state) return
  const pending = pendingMarks(state, keys)
  if (!pending.length) return
  queryCache.set(ONBOARDING_QUERY_KEY, withMarks(state, pending, new Date().toISOString()))
  api.updateOnboarding({ mark: pending }).then(
    (next) => queryCache.set(ONBOARDING_QUERY_KEY, next),
    () => queryCache.set(ONBOARDING_QUERY_KEY, state),
  )
}

/** 回到首页时：缓存里的进度已有一阵子没更新（期间可能在别处加了自选、调了通知阈值），重取一次。 */
export function refreshOnboardingOnReturn(now = Date.now()): void {
  if (shouldRefreshOnReturn(queryCache.get<OnboardingState>(ONBOARDING_QUERY_KEY).updatedAt, now)) refreshOnboarding()
}

/** 重新取一次进度（例如加完自选后，让服务端现算的勾马上出现）。 */
export function refreshOnboarding(): void {
  void queryCache.fetch(ONBOARDING_QUERY_KEY, fetchOnboarding, { force: true }).catch(() => undefined)
}

/** 看在哪一页上停留，就打对应的勾（看盘页看了一只股票、打开云图）。停留 2 秒才算，避免路过。 */
const DWELL_MS = 2000

/**
 * 自动打勾的观察者，挂在外壳上：
 * - 页面停留：看盘页看到一只具体的证券、打开云图；
 * - 页面点击（委托在 document 上，不改各页面文件）：点开仓位建议的 ⓘ、点了选股方案卡片。
 */
export function useOnboardingTracker(path: string, enabled: boolean) {
  useEffect(() => {
    if (!enabled) return
    let timer = 0
    let retries = 0
    const arm = (delay = DWELL_MS) => {
      window.clearTimeout(timer)
      timer = window.setTimeout(() => {
        const keys = marksForRoute(path, location.hash)
        if (keys.length) markOnboarding(keys)
        // v4 P17：看盘页从 #/watch 打开时，取到自选后才用 replaceState 把默认证券写进地址（不触发 hashchange）；
        // 到点时地址里还没有代码就每秒再看一次（最多 5 次），否则第一次“去看盘”不打勾。
        else if (shouldRetryRouteMark(path, retries)) { retries += 1; arm(1000) }
      }, delay)
    }
    const onHash = () => { retries = 0; arm() }
    arm()
    window.addEventListener('hashchange', onHash)
    return () => { window.clearTimeout(timer); window.removeEventListener('hashchange', onHash) }
  }, [path, enabled])

  useEffect(() => {
    if (!enabled) return
    const onClick = (event: MouseEvent) => {
      const target = event.target instanceof Element ? event.target : null
      if (!target) return
      const key = markForClick({
        // 只认 ⓘ 按钮本身：Panel 的 section 也带 data-help-key，点面板里别处不算“点开 ⓘ”。
        helpKey: target.closest('button[data-help-key]')?.getAttribute('data-help-key'),
        preset: target.closest('[data-preset]')?.getAttribute('data-preset'),
        page: path,
      })
      if (key) markOnboarding([key])
    }
    document.addEventListener('click', onClick, true)
    return () => document.removeEventListener('click', onClick, true)
  }, [path, enabled])
}
