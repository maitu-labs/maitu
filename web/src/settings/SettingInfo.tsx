import type { ReactNode } from 'react'
import { Info } from 'lucide-react'
import { HoverTip } from '../ui/Term'
import { settingText } from './settingsIndex'

/** 说明后面的 ⓘ（v5 D2c）：一句说明之外的内容放这里，悬停或键盘聚焦显示。 */
export function InfoTip({ text, label = '更多说明' }: { text: ReactNode; label?: string }) {
  return (
    <HoverTip tip={text} className="setting-info ml-1 inline-flex items-center align-[-2px] no-underline text-[var(--ink-3)]">
      <Info className="h-3 w-3" role="img" aria-label={label} />
    </HoverTip>
  )
}

/** 一句说明 + 可选的 ⓘ。 */
export function Desc({ text, more }: { text: ReactNode; more?: ReactNode }) {
  return <>{text}{more ? <InfoTip text={more} /> : null}</>
}

/** 按设置项键取“一句说明 + ⓘ”（文字都在 settingsIndex.ts 里登记）。 */
export function settingDesc(key: string): ReactNode {
  const { desc, more } = settingText(key)
  return <Desc text={desc} more={more} />
}
