import { useState, type ReactNode } from 'react'
import { HelpTip } from '../../ui/HelpTip'
import { onTabListKeyDown } from '../../ui/tabKeys'
import type { TodoTab, TodoTabKey } from './todayModel'

/**
 * v5 右栏“该做什么”的标签组（方案 6.1）：重要资讯（默认）｜值得关注｜涨停连板或盘中异动｜收盘后的今日复盘。
 * 只渲染当前标签的内容：没点开的标签不取数、不轮询（今日复盘的简报点开才加载）。
 * v7 W1：picked / onPick 给了就由页面控制（市场带上点“涨停 n”切到涨停连板），不给时自己记。
 */
export function TodoTabs({ tabs, render, picked: pickedProp, onPick }: {
  tabs: TodoTab[]
  render: (key: TodoTabKey) => ReactNode
  picked?: TodoTabKey
  onPick?: (key: TodoTabKey) => void
}) {
  const [own, setOwn] = useState<TodoTabKey>('news')
  const picked = pickedProp ?? own
  const setPicked = onPick ?? setOwn
  const active = tabs.some((t) => t.key === picked) ? picked : tabs[0]?.key ?? 'news'
  const helpKey = active === 'news' ? 'important-news' : active === 'watch' ? 'watchworthy' : active === 'brief' ? 'brief' : ''
  return (
    <section className="panel today-todo-tabs" aria-label="今天该看什么" data-today-todo="">
      <div className="panel-head border-b border-[var(--line)]">
        <div className="today-tabs" role="tablist" aria-label="今天该看什么" onKeyDown={(e) => onTabListKeyDown(e)}>
          {tabs.map((t) => (
            <button key={t.key} id={`today-tab-${t.key}`} type="button" role="tab" aria-selected={active === t.key} aria-controls="today-todo-panel"
              tabIndex={active === t.key ? 0 : -1} onClick={() => setPicked(t.key)}>{t.label}</button>
          ))}
        </div>
        {helpKey && <HelpTip helpKey={helpKey} label={tabs.find((t) => t.key === active)?.label} className="ml-auto" />}
      </div>
      <div id="today-todo-panel" role="tabpanel" aria-labelledby={`today-tab-${active}`} className="today-todo-body">
        {render(active)}
      </div>
    </section>
  )
}
