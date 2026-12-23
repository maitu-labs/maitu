import { useEffect, useState, type ReactNode } from 'react'
import { AlertTriangle, CircleSlash, Clock, Hourglass, RotateCw } from 'lucide-react'
import { cx, hashHref, plainError, type HashHref } from './stateViewsModel'
import { HoverTip } from './Term'

// 全站统一的 5 种数据状态（方案 11.4）：Loading（加载）、Empty（真的没有内容）、Insufficient（数据不够算出结论）、
// Stale（有数据但过期，不阻断内容）、Error（请求失败）。外观沿用现有 .empty / .error / .notice / 骨架屏样式（token 不变）。
// 规范：不要用 0 或“—”冒充数据；样本不足时用 InsufficientState 写清缺什么 · 影响什么 · 怎么补 · 预计多久。

/** 主操作：站内链接（只允许 "#/…"）或按钮回调。 */
export type StateAction =
  | { label: string; href: HashHref }
  | { label: string; onClick: () => void; disabled?: boolean }

export function StateActionButton({ action, primary = true }: { action: StateAction; primary?: boolean }) {
  const className = `btn ${primary ? 'btn-primary' : 'btn-ghost'}`
  if ('href' in action) return <a className={className} href={hashHref(action.href)}>{action.label}</a>
  return <button type="button" className={className} disabled={action.disabled} onClick={action.onClick}>{action.label}</button>
}

/**
 * 转圈动画。给了 label 时作为独立的加载提示（role="status"），否则只是装饰。
 * 原先 App.tsx（3 处）与 predictShared 各写了一份。
 */
export function Spinner({ size = 'md', label }: { size?: 'sm' | 'md'; label?: string }) {
  const dim = size === 'sm' ? 'h-5 w-5' : 'h-6 w-6'
  return (
    <div
      className={`${dim} animate-spin rounded-full border-2 border-[var(--line-strong)] border-t-[var(--accent)] motion-reduce:animate-none`}
      {...(label ? { role: 'status', 'aria-label': label } : { 'aria-hidden': true })}
    />
  )
}

/** 居中的 Spinner 占位（懒加载页面 / Tab 面板的 Suspense fallback）。 */
export function SpinnerBlock({ className = 'min-h-[200px]', size = 'md', label = '加载中' }: { className?: string; size?: 'sm' | 'md'; label?: string }) {
  return (
    <div className={`flex items-center justify-center ${className}`}>
      <Spinner size={size} label={label} />
    </div>
  )
}

export type EmptyStateProps = {
  title: ReactNode
  hint?: ReactNode
  /**
   * 下一步（v4 P14，方案第 9 节③：每个空状态都带下一步）：按钮或站内链接。必填；
   * 确实没有可做的事（例如筛选结果为空、不用调仓）时写 null，让“没有下一步”是有意的决定。lint 规则 local/empty-state-action 兜底。
   */
  action: StateAction | null
  /** 次要操作（ghost 按钮），例如“查看说明”。 */
  secondary?: StateAction
  className?: string
}

/**
 * 空状态：说明为什么是空的，并给出下一步（例如“去数据同步”）；action 必填，没有下一步时传 null。
 * v5（方案 4.5）：一行标题 + 一个主按钮，可以再加一个带真实数据的快捷入口（EmptyQuickStart）；整体高度不超过 160px，
 * hint 最多两行（超出的部分省略，不写三行说明）。data-empty 供体验评审脚本检查高度。
 */
export function EmptyState({ title, hint, action, secondary, className = '' }: EmptyStateProps) {
  return (
    <div className={cx('empty grid justify-items-center gap-2', className)} role="status" data-empty="">
      <strong className="text-sm font-semibold text-[var(--ink)]">{title}</strong>
      {hint && <p className="m-0 line-clamp-2 max-w-xl" title={typeof hint === 'string' ? hint : undefined}>{hint}</p>}
      {(action || secondary) && (
        <div className="mt-2 flex flex-wrap justify-center gap-2">
          {action && <StateActionButton action={action} />}
          {secondary && <StateActionButton action={secondary} primary={false} />}
        </div>
      )}
    </div>
  )
}

export type MissingBlockProps = {
  /** 一行原因（来自接口的 reason；例如“东财超时，12-16 后未更新”）。 */
  reason: ReactNode
  /** 修复或跳转动作；确实没有可做的事时传 null。 */
  action: StateAction | null
  className?: string
}

/**
 * v5 整块缺数据（方案 4.4）：一行原因 + 一个修复或跳转动作，替代满屏的“—”或 0。
 */
export function MissingBlock({ reason, action, className = '' }: MissingBlockProps) {
  return (
    <div className={cx('mt-missing', className)} role="status" data-missing="">
      <CircleSlash className="h-3.5 w-3.5 shrink-0" aria-hidden />
      <span className="min-w-0 flex-1">{reason}</span>
      {action && <StateActionButton action={action} primary={false} />}
    </div>
  )
}

/** 单个格子缺失时的“—”：带 L1 悬停说明原因（接口的 reason；没有时写“暂无数据”），不用 0 冒充。 */
export function MissingValue({ reason }: { reason?: string | null }) {
  const why = reason?.trim() || '暂无数据'
  return <HoverTip tip={why} className="mt-missing-value" data-term="missing"><span aria-hidden="true">—</span><span className="sr-only">缺失</span></HoverTip>
}

export type ErrorStateProps = {
  error: unknown
  onRetry?: () => void
  /** 错误摘要前的说明，例如“首页数据加载失败”。 */
  title?: ReactNode
  retryLabel?: string
  className?: string
}

/**
 * 错误状态：白话原因 + 重试 + 折叠的技术细节。
 * 能识别的原始错误串（如 context deadline exceeded）换成白话，原文放进“技术细节”，不直接甩给用户。
 */
export function ErrorState({ error, onRetry, title, retryLabel = '重试', className = '' }: ErrorStateProps) {
  const { message, detail } = plainError(error)
  return (
    <div className={cx('error flex flex-wrap items-center gap-x-3 gap-y-2', className)} role="alert" data-state="error">
      <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden />
      <span className="min-w-0 flex-1 break-words">
        {title && <strong className="font-semibold">{title}{message ? '：' : ''}</strong>}
        {message}
      </span>
      {onRetry && (
        <button type="button" className="btn btn-ghost" onClick={onRetry}>
          <RotateCw className="h-3.5 w-3.5" aria-hidden />
          {retryLabel}
        </button>
      )}
      {detail && (
        <details className="basis-full text-xs opacity-80">
          <summary className="cursor-pointer select-none">技术细节</summary>
          <code className="mono mt-1 block break-all whitespace-pre-wrap">{detail}</code>
        </details>
      )}
    </div>
  )
}

export type InsufficientStateProps = {
  /** 结论句，默认“数据不足，暂时给不出结论”。 */
  title?: ReactNode
  /** 缺什么（通常直接用后端返回的 reason，含当前与需要的数量）。 */
  missing: ReactNode
  /** 影响什么：缺了这份数据，哪些结论看不到。 */
  impact?: ReactNode
  /** 怎么补：下一步做什么。 */
  remedy?: ReactNode
  /** 预计多久。 */
  eta?: ReactNode
  /** 一键操作（例如“开始回填全市场日线”）。 */
  action?: StateAction
  secondary?: StateAction
  /** 紧凑模式：放在面板内部或表格上方的一行式提示。 */
  compact?: boolean
  className?: string
}

/** 数据不足：数据不够算出结论时用它替代 0 / “—” 填满的表格与数字。 */
export function InsufficientState({ title = '数据不足，暂时给不出结论', missing, impact, remedy, eta, action, secondary, compact = false, className = '' }: InsufficientStateProps) {
  const rows: [string, ReactNode][] = [['缺什么', missing], ['影响', impact], ['怎么补', remedy], ['预计', eta]]
  return (
    <div className={cx('notice grid gap-2 text-[var(--ink)]', compact ? 'text-xs' : 'p-4 text-sm', className)} role="status" data-state="insufficient">
      <strong className="flex items-center gap-2 font-semibold text-[var(--warn)]">
        <Hourglass className="h-4 w-4 shrink-0" aria-hidden />
        {title}
      </strong>
      <dl className="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
        {rows.filter(([, value]) => value != null && value !== false && value !== '').map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-[var(--ink-2)]">{label}</dt>
            <dd className="m-0 min-w-0 break-words">{value}</dd>
          </div>
        ))}
      </dl>
      {(action || secondary) && (
        <div className="flex flex-wrap gap-2">
          {action && <StateActionButton action={action} />}
          {secondary && <StateActionButton action={secondary} primary={false} />}
        </div>
      )}
    </div>
  )
}

export type StaleStateProps = {
  /** 数据时间（例如“2026-12-09 15:00”）。 */
  asOf?: ReactNode
  /** 过期原因（例如“中证官网未响应，显示上一次成功的数据”）。 */
  reason?: ReactNode
  action?: StateAction
  className?: string
  /** 照常显示的内容：过期提示不阻断内容。 */
  children?: ReactNode
}

/** 数据过期：有数据但不是最新。在内容上方给出数据时间与原因，内容照常显示。 */
export function StaleState({ asOf, reason, action, className = '', children }: StaleStateProps) {
  return (
    <>
      <div className={cx('notice flex flex-wrap items-center gap-x-2 gap-y-1 text-xs', className)} role="status" data-state="stale">
        <Clock className="h-3.5 w-3.5 shrink-0" aria-hidden />
        <span className="min-w-0 flex-1">
          <strong className="font-semibold">数据不是最新</strong>
          {asOf && <>{' · '}数据截至 <span className="mono">{asOf}</span></>}
          {reason && <>{' · '}{reason}</>}
        </span>
        {action && <StateActionButton action={action} primary={false} />}
      </div>
      {children}
    </>
  )
}

export type LoadingStateProps = {
  /** 骨架块数量（不含首块的标题条）；inline 模式下忽略。 */
  rows?: number
  label?: string
  /** 行内模式：小 Spinner + 文案，用于面板内部的短加载。 */
  inline?: boolean
  /** 行内模式：等了 3 秒还没好时换成这一句，说明在算什么、大概要多久。 */
  slowLabel?: string
  className?: string
}

const SLOW_MS = 3000

/** 等待超过 3 秒后返回 slowLabel，之前返回 label。 */
function useSlowLabel(label: string, slowLabel?: string) {
  const [slow, setSlow] = useState(false)
  useEffect(() => {
    if (!slowLabel) return
    const timer = window.setTimeout(() => setSlow(true), SLOW_MS)
    return () => window.clearTimeout(timer)
  }, [slowLabel])
  return slow && slowLabel ? slowLabel : label
}

/** 加载状态：默认是骨架屏（参考首页 OverviewSkeleton），inline 时是一行 Spinner + 文案。 */
export function LoadingState({ rows = 2, label = '正在加载…', inline = false, slowLabel, className = '' }: LoadingStateProps) {
  const text = useSlowLabel(label, inline ? slowLabel : undefined)
  if (inline) {
    return (
      <div className={cx('flex items-center gap-2 text-xs text-[var(--ink-2)]', className)} role="status">
        <Spinner size="sm" />
        <span>{text}</span>
      </div>
    )
  }
  const blocks = Math.max(0, Math.floor(rows))
  return (
    <div className={cx('grid gap-4', className)} role="status" aria-busy="true">
      <span className="sr-only">{label}</span>
      <div className="grid gap-4 animate-pulse motion-reduce:animate-none" aria-hidden>
        <div className="h-28 rounded-2xl border border-[var(--line)] bg-[var(--panel)]" />
        {Array.from({ length: blocks }, (_, i) => (
          <div key={i} className={cx(i === 0 ? 'h-60' : 'h-36', 'rounded-xl border border-[var(--line)] bg-[var(--panel)]')} />
        ))}
      </div>
    </div>
  )
}
