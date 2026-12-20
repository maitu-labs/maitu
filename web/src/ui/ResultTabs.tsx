import { onTabListKeyDown } from './tabKeys'

export type ResultTab<K extends string> = { key: K; label: string }

/**
 * v6.1 P2-3：回测结果区的一行标签（净值、分年度、交易明细、专业图表、稳健性工具……）。编辑页原来把这些面板一路平铺下去
 * （条件择时 1440 宽约 3500px），现在只显示选中的一块，首屏之下不超过两屏。样式沿用 .tabs-bar / .tab-btn，方向键可切换。
 */
export function ResultTabs<K extends string>({ tabs, value, onChange, label }: { tabs: ResultTab<K>[]; value: K; onChange: (key: K) => void; label: string }) {
  return (
    <div className="tabs-bar" role="tablist" aria-label={label} data-result-tabs onKeyDown={(e) => onTabListKeyDown(e)}>
      {tabs.map((t) => (
        <button key={t.key} type="button" role="tab" data-tab={t.key} aria-selected={value === t.key} tabIndex={value === t.key ? 0 : -1}
          className={`tab-btn ${value === t.key ? 'on' : ''}`} onClick={() => onChange(t.key)}>{t.label}</button>
      ))}
    </div>
  )
}
