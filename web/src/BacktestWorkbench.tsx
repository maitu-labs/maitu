import { useState, type ReactNode } from 'react'
import { PanelLeftClose, PanelLeftOpen, SlidersHorizontal } from 'lucide-react'
import type { Workbench } from './backtestRoute'
import { HelpTip } from './ui/HelpTip'
// v6-W6：工作台也会在策略编辑页、高级工具页里单独出现，骨架样式由组件自己引入（原来只有回测页引入）。
import './pages/strategy/strategy.css'

export type BacktestWorkbenchProps = {
  /** 工作台键（thermo / custom / rotation / multifactor / lab / combo），写进 data-workbench 供截图与评审脚本定位。 */
  workbench: Workbench
  /** 参数栏标题，例如“回测方案与参数”。 */
  paramsTitle: ReactNode
  /** 参数栏标题右侧的操作（通常是“运行回测”）；参数栏收起时挪到结果区顶部的一行里，照样能点。 */
  paramsActions?: ReactNode
  /** 参数栏正文。收起时只是隐藏（hidden），不卸载，输入框里的草稿不丢。 */
  params: ReactNode
  /** 参数栏收起时结果区顶部显示的一行摘要（当前参数），可选。 */
  summary?: ReactNode
  /** 受控的收起状态；不传时组件自己记。 */
  open?: boolean
  onOpenChange?: (open: boolean) => void
  /** 右侧结果区。 */
  children: ReactNode
}

/**
 * v5 W8（方案 6.6）：策略回测 6 个工作台统一的“左参数（可收起）+ 右结果”骨架。
 * 宽屏（≥1200px）左栏 320px 吸顶、自己滚动，右栏放结果；窄屏上下排列。样式在 pages/strategy/strategy.css。
 * 只管版面，不碰回测请求和参数：各工作台把原来的表单和结果原样放进两个插槽。
 */
export function BacktestWorkbench({ workbench, paramsTitle, paramsActions, params, summary, open, onOpenChange, children }: BacktestWorkbenchProps) {
  const [ownOpen, setOwnOpen] = useState(true)
  const isOpen = open ?? ownOpen
  const setOpen = (next: boolean) => { if (open === undefined) setOwnOpen(next); onOpenChange?.(next) }
  const paramsId = `bt-params-${workbench}`
  return (
    <div className="bt-workbench" data-ux-block="backtest-workbench" data-workbench={workbench} data-params={isOpen ? 'open' : 'closed'}>
      <aside id={paramsId} className="panel bt-workbench-params" aria-label="回测参数" hidden={!isOpen}>
        <div className="bt-workbench-params-head">
          <SlidersHorizontal className="h-3.5 w-3.5 text-[var(--accent)]" aria-hidden />
          <span className="min-w-0 truncate">{paramsTitle}</span>
          <HelpTip helpKey="backtest-workbench" label="参数与结果" />
          <div className="bt-workbench-params-actions">
            {paramsActions}
            <button type="button" className="btn btn-ghost h-7 px-1.5" aria-controls={paramsId} aria-expanded={isOpen} title="收起参数栏，结果区占满宽度" aria-label="收起参数栏"
              onClick={() => setOpen(false)}>
              <PanelLeftClose className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
        <div className="bt-workbench-params-body">{params}</div>
      </aside>
      <div className="bt-workbench-results">
        {!isOpen && (
          <div className="panel flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
            <button type="button" className="btn h-7 px-2 text-xs" aria-controls={paramsId} aria-expanded={false} onClick={() => setOpen(true)}>
              <PanelLeftOpen className="h-3.5 w-3.5" />展开参数
            </button>
            {summary && <span className="min-w-0 flex-1 truncate text-[var(--ink-2)]" title={typeof summary === 'string' ? summary : undefined}>{summary}</span>}
            {paramsActions && <div className="ml-auto flex items-center gap-1">{paramsActions}</div>}
          </div>
        )}
        {children}
      </div>
    </div>
  )
}

export default BacktestWorkbench
