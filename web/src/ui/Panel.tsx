import type { ReactNode } from 'react'
import { EmptyState, ErrorState, InsufficientState, LoadingState, StaleState, type EmptyStateProps, type InsufficientStateProps, type StaleStateProps } from './StateViews'
import { cx, dataState, metaWarning } from './stateViewsModel'
import { HelpTip } from './HelpTip'
import { readStorage } from '../safeStorage'

/** 开发环境下同一句超长副标题只告警一次。 */
const warnedMeta = new Set<string>()
/** 本机存储 mt-ui-warnings = 1 时，生产构建里也告警（在测试实例上检查页面用）。 */
export const UI_WARNINGS_KEY = 'mt-ui-warnings'
let uiWarnings: boolean | undefined
const isDev = (): boolean => {
  uiWarnings ??= !!import.meta.env?.DEV || readStorage(UI_WARNINGS_KEY) === '1'
  return uiWarnings
}

export type PanelProps = {
  title: ReactNode
  /**
   * v5：标题旁的元信息，只写“范围 + 时间”且不超过 12 个字（例如“自选 9 · 持仓 5 · 12-18 收盘”）。
   * 口径、图例、来源等说明收进 helpKey 的 ⓘ。开发环境下超过 12 个字时在控制台告警。
   */
  meta?: ReactNode
  /** @deprecated v5 改名为 meta，保留为别名（批次 1 的页面逐页替换）。两个都传时用 meta。 */
  subtitle?: ReactNode
  /** “数据截至”日期：传面板数据本身的截面 / 最新日期（例如接口返回的 asOf）；为空时不显示徽标。 */
  asOf?: string | null
  /** 右侧操作区。 */
  actions?: ReactNode
  /** 面板头下的一行结论（方案 12.3 / 产品原则“结论先行”）：一个词或一句话 + 一个数字；只在有正文时显示。 */
  conclusion?: ReactNode
  loading?: boolean
  loadingLabel?: string
  /** 有值（非空串）时显示错误状态，优先级最高。 */
  error?: unknown
  onRetry?: () => void
  /** 传入时显示空状态（优先级低于错误、加载与数据不足）。 */
  empty?: EmptyStateProps | false | null
  /** 传入时显示“数据不足”（缺什么 · 影响什么 · 怎么补 · 预计多久），替代 0 / “—” 填满的正文。 */
  insufficient?: InsufficientStateProps | false | null
  /** 传入时在正文上方提示数据过期（不阻断正文）。 */
  stale?: Omit<StaleStateProps, 'children'> | false | null
  className?: string
  /** 正文容器的 class；不传时正文直接放在 section 里。 */
  bodyClassName?: string
  'aria-label'?: string
  /** 体验评审脚本定位区块用的标记（tools/ux-review/README.md 第 6 节）。 */
  'data-ux-block'?: string
  /**
   * v4 P3：帮助注册表的键（通常与 data-ux-block 相同）。传了就在标题右侧常显 14px 淡灰 ⓘ（v5 D2b），悬停或点开看“这块是什么、
   * 怎么帮你买卖、数据从哪来、表现在哪看、相关术语”（web/src/help/）；不传时外观与以前完全一样。
   */
  helpKey?: string
  children?: ReactNode
}

/**
 * 统一的面板外壳（Panel v3，方案 12.3）：32px 面板头（标题 13/600 + 元信息 11px + 右侧操作），可选一行结论，
 * 内置加载 / 错误 / 数据不足 / 空 / 过期五种状态。
 */
export function Panel({ title, meta, subtitle, asOf, actions, conclusion, loading, loadingLabel, error, onRetry, empty, insufficient, stale, className = '', bodyClassName, helpKey, children, ...rest }: PanelProps) {
  const status = dataState({ loading, error, insufficient, empty, stale })
  const metaNode = meta ?? subtitle
  if (isDev()) {
    const warning = metaWarning(metaNode, title)
    if (warning && !warnedMeta.has(warning)) { warnedMeta.add(warning); console.warn(warning) }
  }
  const label = rest['aria-label'] ?? (typeof title === 'string' ? title : undefined)
  let body: ReactNode
  switch (status) {
    case 'error': body = <div className="p-4"><ErrorState error={error} onRetry={onRetry} /></div>; break
    case 'loading': body = <LoadingState inline label={loadingLabel} className="px-4 py-5" />; break
    case 'insufficient': body = insufficient ? <InsufficientState {...insufficient} className={cx('m-3', insufficient.className)} /> : null; break
    case 'empty': body = empty ? <EmptyState {...empty} /> : null; break
    default: {
      const content = bodyClassName ? <div className={bodyClassName}>{children}</div> : children
      body = status === 'stale' && stale ? <StaleState {...stale} className={cx('m-3 mb-0', stale.className)}>{content}</StaleState> : content
    }
  }
  return (
    <section className={cx('panel overflow-hidden', className)} aria-label={label} data-ux-block={rest['data-ux-block']} data-help-key={helpKey}>
      <div className="panel-head border-b border-[var(--line)]">
        <strong>{title}</strong>
        {helpKey && <HelpTip helpKey={helpKey} label={label} />}
        {metaNode && <span className="muted text-xs" data-panel-meta="">{metaNode}</span>}
        {asOf && <span className="tag tag-muted mono" title="本面板所用数据的最新日期">数据截至 {asOf}</span>}
        {actions && <div className="ml-auto flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
      {conclusion && (status === 'ready' || status === 'stale') && <p className="panel-concl" data-ux-block="panel-conclusion">{conclusion}</p>}
      {body}
    </section>
  )
}
