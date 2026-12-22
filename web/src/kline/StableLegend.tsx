// 高度不随悬停变化的图例行：sizer 是“最宽的一份内容”，看不见，只负责把这一行撑到该有的高度（窄屏照样折行）；
// 真正显示的内容叠在上面，不参与布局。每一项都不比 sizer 里对应的那项宽，折出来的行数就不会更多，不会溢出到图上。
import type { ReactNode } from 'react'

export function StableLegend({ className = '', rowClassName = '', sizer, children }: { className?: string; rowClassName?: string; sizer: ReactNode; children: ReactNode }) {
  return (
    <div className={`legend-stable ${className}`.trim()} data-testid="kline-legend">
      <div className={`legend-stable-live ${rowClassName}`.trim()} aria-live="off">{children}</div>
      <div className={`legend-stable-sizer ${rowClassName}`.trim()} aria-hidden="true">{sizer}</div>
    </div>
  )
}

/** 同一个位置有几种写法、字数看不出谁更宽时（“等待成交”与“12.34”），叠在一格里，按最宽的占位。只用在 sizer 里。 */
export function Widest({ options }: { options: ReactNode[] }) {
  return <span className="legend-stable-widest">{options.map((x, i) => <span key={i}>{x}</span>)}</span>
}
