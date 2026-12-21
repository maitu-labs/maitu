import type { ReactNode } from 'react'
import { Plus } from 'lucide-react'
import { cx, hashHref, type HashHref } from './stateViewsModel'

export type QuickStartItem = {
  /** 唯一键（例如代码或交易对）。 */
  key: string
  /** 芯片上的字（例如“NVDA”“比特币 BTC/USDT”）。 */
  label: ReactNode
  /** 悬停说明（例如“24h 成交额 12.3 亿美元”），必须来自接口数据。 */
  title?: string
} & ({ onClick: () => void; disabled?: boolean } | { href: HashHref })

export type EmptyQuickStartProps = {
  /** 芯片前的一句（例如“快捷加入”）。 */
  label?: ReactNode
  /** 候选：只接受调用方从接口拿到的真实候选（美股插件分类、/api/crypto/symbols 成交额前 8 等），不写死。 */
  items: QuickStartItem[]
  /** 最多显示几个，默认 8。 */
  max?: number
  className?: string
}

/**
 * v5 空状态下的快捷芯片（方案 4.5、2.2 第 14 条）：点一下就把真实候选加进来，不用先去搜索。
 * 没有候选时不渲染（不放写死的标的，也不画空芯片）。
 */
export function EmptyQuickStart({ label = '快捷加入', items, max = 8, className }: EmptyQuickStartProps) {
  const shown = items.slice(0, Math.max(0, max))
  if (shown.length === 0) return null
  return (
    <div className={cx('mt-quickstart', className)} data-quickstart="" data-empty="">
      <span className="mt-quickstart-label">{label}</span>
      <ul>
        {shown.map((item) => (
          <li key={item.key}>
            {'href' in item
              ? <a className="mt-chip" href={hashHref(item.href)} title={item.title}><Plus size={12} aria-hidden="true" />{item.label}</a>
              : <button type="button" className="mt-chip" title={item.title} disabled={item.disabled} onClick={item.onClick}><Plus size={12} aria-hidden="true" />{item.label}</button>}
          </li>
        ))}
      </ul>
    </div>
  )
}

export default EmptyQuickStart
