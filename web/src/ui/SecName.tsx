import { cleanSecName, NAME_PENDING, secLabel } from './secNameModel'
import { hashHref } from './stateViewsModel'

/**
 * 证券“名称 + 灰色代码”。名称缺失时显示“600519（名称同步中）”（后端会在后台补名）。
 * kind 对 A 股（股票 / 场内基金 / 场外基金）不影响展示；kind 为 us（美股）时英文名换成简称（“Apple Inc.”→“Apple”）。
 * href（只接受站内 "#/…"）给了时整体是一个链接。
 */
export function SecName({ code, name, kind, href, className = '', title }: {
  code: string
  name?: string | null
  kind?: string
  href?: string
  className?: string
  title?: string
}) {
  const n = cleanSecName(code, name, kind)
  const body = n
    ? <><span className="sec-name truncate">{n}</span><span className="sec-code mono muted text-[0.85em]">{code}</span></>
    : <><span className="sec-code mono">{code}</span><span className="muted text-[0.85em]">（{NAME_PENDING}）</span></>
  const cls = `sec inline-flex min-w-0 items-baseline gap-1.5 ${className}`.trim()
  const label = title ?? secLabel(code, name, kind)
  if (href) return <a className={`${cls} hover:underline`} href={hashHref(href)} title={label}>{body}</a>
  return <span className={cls} title={label}>{body}</span>
}
