import { cleanSecName, NAME_PENDING, secAttr, secLabel, splitSecPrefix } from './secNameModel'
import { hashHref } from './stateViewsModel'

/**
 * 证券“名称 + 灰色代码”。名称缺失时显示“600519（名称同步中）”（后端会在后台补名）。
 * kind 对 A 股（股票 / 场内基金 / 场外基金）不影响展示；kind 为 us（美股）时英文名换成简称（“Apple Inc.”→“Apple”）。
 * href（只接受站内 "#/…"）给了时整体是一个链接。
 * v5（方案 4.4）：XD、XR、DR、N、C 这类前缀拆成小标签；layout="stack" 是窄列两行模式（第一行名称、第二行代码）。
 * 根元素带 data-sec（“a:600519”“us:AAPL”，见 tools/ux-review/README.md 第 6 节），体验评审脚本据此检查“有代码就有名称”。
 */
export function SecName({ code, name, kind, href, className = '', title, layout = 'inline' }: {
  code: string
  name?: string | null
  kind?: string
  href?: string
  className?: string
  title?: string
  /** inline：名称与代码一行（宽表）；stack：两行（看盘左栏等窄列）。 */
  layout?: 'inline' | 'stack'
}) {
  const n = cleanSecName(code, name, kind)
  const { prefix, name: shown } = splitSecPrefix(n)
  const nameNode = <>
    {prefix && <span className="sec-prefix" data-ux-block="sec-prefix" title={PREFIX_TITLE[prefix]}>{prefix}</span>}
    <span className="sec-name truncate">{shown}</span>
  </>
  const stack = layout === 'stack'
  const body = n
    ? stack
      ? <><span className="sec-line">{nameNode}</span><span className="sec-code mono muted">{code}</span></>
      : <>{nameNode}<span className="sec-code mono muted text-[0.85em]">{code}</span></>
    : <><span className="sec-code mono">{code}</span><span className="muted text-[0.85em]">（{NAME_PENDING}）</span></>
  const cls = `sec ${stack ? 'sec-stack grid min-w-0' : 'inline-flex min-w-0 items-baseline gap-1.5'} ${className}`.trim()
  const label = title ?? secLabel(code, name, kind)
  const sec = secAttr(code, kind)
  if (href) return <a className={`${cls} hover:underline`} href={hashHref(href)} title={label} data-sec={sec}>{body}</a>
  return <span className={cls} title={label} data-sec={sec}>{body}</span>
}

/**
 * 只有名称、不带代码的紧凑写法（看盘左栏汇总行“贡献”这类一行放几只的地方，代码在外层悬停里）。
 * 交易所临时前缀同样拆成小标签（v5 终审 P2-6：不再显示“XD贵州茅台”这样的整串）。
 */
export function SecShortName({ code, name, kind, className = '' }: { code: string; name?: string | null; kind?: string; className?: string }) {
  const { prefix, name: shown } = splitSecPrefix(cleanSecName(code, name, kind) || code)
  return (
    <span className={`sec inline-flex min-w-0 items-baseline gap-1 ${className}`.trim()}>
      {prefix && <span className="sec-prefix" data-ux-block="sec-prefix" title={PREFIX_TITLE[prefix]}>{prefix}</span>}
      <span className="sec-name truncate">{shown}</span>
    </span>
  )
}

const PREFIX_TITLE: Record<string, string> = {
  XD: '除息日（XD）', XR: '除权日（XR）', DR: '除权除息日（DR）', N: '上市首日（N）', C: '上市后前 5 个交易日（C）',
}
