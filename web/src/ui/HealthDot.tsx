import { useEffect, useRef, useState } from 'react'
import { api, ApiError, type DataHealth, type DataHealthDomain } from '../api'
import { QUERY_KEYS, queryCache, useQuery } from '../hooks/useQuery'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { pageHref } from '../navigationModel'
import { HEALTH_STATUS_TEXT, domainReason, groupDomains, healthDot, healthSummary } from '../dataHealthModel'
import { useToast } from './Feedback'

/** 数据健康有变化（例如在数据健康页点了修复）时广播，顶栏状态点立即刷新。 */
export const DATA_HEALTH_EVENT = 'mt:data-health-changed'

export function notifyDataHealthChanged() {
  window.dispatchEvent(new Event(DATA_HEALTH_EVENT))
}

const NORMAL_POLL = 60_000
const FAST_POLL = 5_000
const FAST_WINDOW = 3 * 60_000

/** 数据健康的取数函数（共享缓存 QUERY_KEYS.dataHealth 用；后端本身缓存 60 秒）。 */
export const fetchDataHealth = () => api.dataHealth()

/** 发起一键修复，返回给用户看的结果文字；失败时抛出带白话说明的错误。 */
export async function startHealthFix(domain: DataHealthDomain): Promise<string> {
  try {
    const res = await api.fixDataHealth(domain.domain)
    notifyDataHealthChanged()
    return res.message
  } catch (e) {
    throw new Error(e instanceof ApiError ? e.message : `${domain.fix?.label ?? '修复'}没有启动，请稍后再试`)
  }
}

/**
 * 数据健康的取数、轮询与一键修复（v5 W2 起状态胶囊与 HealthDot 共用）。
 * 数据来自 /api/data/health（后端缓存 60 秒），标签页可见时每分钟刷新；修复后 3 分钟内每 5 秒刷新。
 * 只能挂一个轮询方：顶栏的状态胶囊。
 */
export function useDataHealthFeed() {
  const [fixing, setFixing] = useState('')
  const [notes, setNotes] = useState<Record<string, { ok: boolean; text: string }>>({})
  const [fastUntil, setFastUntil] = useState(0)
  const toast = useToast()

  // v4 P1：读共享缓存 QUERY_KEYS.dataHealth（首屏由 bootstrap 预置；首页数据状态卡可共用同一个 key）。
  const query = useQuery<DataHealth>(QUERY_KEYS.dataHealth, fetchDataHealth, { staleMs: FAST_POLL })
  const health = query.data ?? null
  const failed = query.error !== undefined

  const fast = fastUntil > 0
  useVisibilityPoll(() => {
    if (fastUntil && Date.now() > fastUntil) setFastUntil(0)
    return queryCache.fetch(QUERY_KEYS.dataHealth, fetchDataHealth, { force: true }).catch(() => undefined)
  }, fast ? FAST_POLL : NORMAL_POLL, { key: fast ? 'fast' : 'normal' })

  useEffect(() => {
    const onChange = () => { setFastUntil(Date.now() + FAST_WINDOW); queryCache.invalidate(QUERY_KEYS.dataHealth) }
    window.addEventListener(DATA_HEALTH_EVENT, onChange)
    return () => window.removeEventListener(DATA_HEALTH_EVENT, onChange)
  }, [])

  const fix = async (domain: DataHealthDomain) => {
    setFixing(domain.domain)
    try {
      const text = await startHealthFix(domain)
      setNotes((current) => ({ ...current, [domain.domain]: { ok: true, text } }))
      toast.success(text)
    } catch (e) {
      const text = (e as Error).message
      setNotes((current) => ({ ...current, [domain.domain]: { ok: false, text } }))
      toast.warn(text)
    } finally {
      setFixing('')
    }
  }
  const { problems, syncing } = groupDomains(health?.domains)
  return { health, failed, problems, syncing, fix, fixing, notes }
}

export type DataHealthFeed = ReturnType<typeof useDataHealthFeed>

/** 数据状态浮层的正文：有问题的数据域、白话原因与影响，每项一个一键修复按钮；最下面链到数据健康页。 */
export function HealthProblems({ feed, onNavigate }: { feed: DataHealthFeed; onNavigate: () => void }) {
  const { health, failed, problems, syncing, fix, fixing, notes } = feed
  return (
    <>
      <div className="status-pop-head">
        <strong>数据状态</strong>
        <span>{health ? (problems.length ? `${problems.length} 项需要处理` : health.initializing ? '首次初始化中' : '全部正常') : failed ? '读取失败' : '读取中…'}</span>
      </div>
      {health && problems.length === 0 && <p className="m-0 text-xs text-[var(--ink-2)]">{healthSummary(health)}</p>}
      {failed && !health && <p className="m-0 text-xs text-[var(--ink-2)]">暂时读不到数据状态，稍后会自动重试。</p>}
      {problems.length > 0 && (
        <ul className="m-0 flex max-h-[45vh] list-none flex-col gap-2.5 overflow-y-auto p-0">
          {problems.slice(0, 6).map((domain) => {
            const note = notes[domain.domain]
            const reason = domainReason(domain)
            return (
              <li key={domain.domain} className="flex items-start gap-2 text-xs">
                <span className={`status-dot mt-1 ${domain.status}`} aria-hidden />
                <span className="min-w-0 flex-1">
                  <span className="font-medium text-[var(--ink)]">{domain.label}</span>
                  <span className="text-[var(--ink-3)]"> · {HEALTH_STATUS_TEXT[domain.status]}{domain.latest ? ` · 截至 ${domain.latest}` : ''}</span>
                  {reason && <span className="block text-[11px] text-[var(--ink-2)]">{reason}</span>}
                  {domain.affects.length > 0 && <span className="block text-[11px] text-[var(--ink-3)]">影响：{domain.affects.join('、')}</span>}
                  {note && <span className={`block text-[11px] ${note.ok ? 'text-[var(--ok)]' : 'text-[var(--warn)]'}`} role="status">{note.text}</span>}
                </span>
                {domain.fix && (
                  <button type="button" className="btn btn-primary h-7 shrink-0 px-2.5 text-xs" data-ux-block="health-fix"
                    disabled={!!fixing} title={domain.fix.estimate ? `预计${domain.fix.estimate}` : undefined} onClick={() => void fix(domain)}>
                    {fixing === domain.domain ? '启动中…' : domain.fix.label}
                  </button>
                )}
              </li>
            )
          })}
        </ul>
      )}
      {problems.length > 6 && <p className="m-0 mt-2 text-[11px] text-[var(--ink-3)]">另有 {problems.length - 6} 项，见数据健康页</p>}
      {syncing.length > 0 && (
        <p className="m-0 mt-2 text-[11px] text-[var(--ink-3)]">正在后台补齐：{syncing.map((domain) => domain.label).join('、')}</p>
      )}
      <a href={pageHref('data')} className="btn btn-ghost mt-3 h-7 w-full justify-center text-xs no-underline" onClick={onNavigate}>
        打开数据健康页 →
      </a>
    </>
  )
}

/**
 * V4 顶栏数据状态点（方案 11.3）：绿 / 黄 / 红（仓位建议依赖的数据缺失）/ 蓝（首次初始化中）。
 * v5 W2 起顶栏改用状态胶囊（StatusCapsule，同一份取数与修复逻辑），这个组件保留给其他位置复用。
 */
export function HealthDot() {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const feed = useDataHealthFeed()

  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    const onPointer = (event: PointerEvent) => { if (!box.current?.contains(event.target as Node)) setOpen(false) }
    window.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onPointer)
    return () => { window.removeEventListener('keydown', onKey); document.removeEventListener('pointerdown', onPointer) }
  }, [open])

  const dot = healthDot(feed.health, feed.failed)
  return (
    <div ref={box} className="relative">
      <button type="button" className="topbar-btn" aria-label={dot.label} title={dot.label} aria-expanded={open} aria-haspopup="dialog"
        data-ux-block="health-dot" data-status={dot.status} onClick={() => setOpen((value) => !value)}>
        <span className={`status-dot ${dot.tone}`} aria-hidden />
        <span className="hidden xl:inline">数据</span>
      </button>
      {open && (
        <div role="dialog" aria-label="数据状态" className="topbar-pop right-0 w-[min(380px,calc(100vw-1.5rem))]">
          <HealthProblems feed={feed} onNavigate={() => setOpen(false)} />
        </div>
      )}
    </div>
  )
}
