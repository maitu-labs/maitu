import { useEffect, useState, type ReactNode } from 'react'
import { FlaskConical, Play } from 'lucide-react'
import { pageHref } from '../../../navigationModel'
import { PageHeader } from '../../../ui/PageHeader'
import { Panel } from '../../../ui/Panel'
import { BACKTEST_WORKBENCHES } from '../workbenches'
import '../strategy.css'

// v6-W3（方案 8.2）：策略页路由壳的占位页。批次 0 只开地址：
//   - #/strategy/library：先放原来信号战绩页上“回测一个策略”那一块（合入后归 W6，换成策略库）；
//   - #/strategy/edit?key=…、#/strategy/tools?tool=…：先指回原来的回测工作台（W6 换成编辑页与高级工具页）。
// 这里不造任何数字，只给入口。

/** 原来信号战绩页上的“回测一个策略”：6 个工作台的入口。 */
export function BacktestEntry() {
  return (
    <Panel title={<span className="flex items-center gap-1.5"><FlaskConical className="h-4 w-4 text-[var(--accent)]" />回测一个策略</span>}
      aria-label="回测入口" data-ux-block="backtest-entry" helpKey="backtest-entry"
      actions={<a className="btn btn-primary no-underline" data-ux-block="run-backtest" href={pageHref('backtest')}><Play className="h-4 w-4" />运行回测</a>}>
      <div className="grid grid-cols-2 gap-2 p-3 sm:grid-cols-3 xl:grid-cols-6">
        {BACKTEST_WORKBENCHES.map((wb) => (
          <a key={wb.key} href={pageHref('backtest', wb.key === 'thermo' ? undefined : { workbench: wb.key })} title={wb.desc}
            className="rounded-md border border-[var(--line)] px-3 py-2 text-sm font-medium text-[var(--ink)] no-underline hover:border-[var(--accent)]">
            {wb.label}
          </a>
        ))}
      </div>
    </Panel>
  )
}

/** 当前 hash 的查询参数（随 hashchange 更新）。 */
function useHashParams(): URLSearchParams {
  const read = () => new URLSearchParams(location.hash.split('?')[1] ?? '')
  const [params, setParams] = useState(read)
  useEffect(() => {
    const onChange = () => setParams(read())
    window.addEventListener('hashchange', onChange)
    return () => window.removeEventListener('hashchange', onChange)
  }, [])
  return params
}

/** 策略 key（方案 4.1：builtin:<slug>、cs:<id>、mf:<id>、thermo:<sid>）→ 现在承接它的回测工作台（页面键 + 查询参数，交给 pageHref）。 */
export function workbenchForKey(key: string): { page: string; query?: Record<string, string> } {
  const [kind, id = ''] = key.split(':', 2)
  if (kind === 'cs' && /^\d+$/.test(id)) return { page: 'backtest', query: { workbench: 'custom', strategy: id } }
  if (kind === 'mf') return { page: 'backtest', query: { workbench: 'multifactor' } }
  if (kind === 'thermo' || (kind === 'builtin' && id.startsWith('thermo-'))) return { page: 'backtest' }
  if (kind === 'builtin') return { page: 'backtest', query: { workbench: 'custom' } }
  return { page: 'library' }
}

function ShellNote({ children }: { children: ReactNode }) {
  return <p role="note" className="m-0 text-sm text-[var(--ink-2)]" data-ux-block="strategy-shell">{children}</p>
}

/** #/strategy/library（占位）：策略库上线前先放原来的回测入口。 */
export default function LibraryPage() {
  return (
    <div className="page">
      <PageHeader title="策略库" page="library" />
      <ShellNote>策略库正在建设中，先从下面的工作台回测；各类信号的回测与上线表现在<a className="ml-1" href={pageHref('signals')}>信号表现</a>。</ShellNote>
      <BacktestEntry />
    </div>
  )
}

/** #/strategy/edit?key=…（占位）：编辑页上线前先指回承接这条策略的回测工作台。 */
export function EditPlaceholder() {
  const key = useHashParams().get('key') ?? ''
  const target = workbenchForKey(key)
  return (
    <div className="page">
      <PageHeader title="策略编辑" page="strategy-edit" />
      <ShellNote>
        策略编辑页正在建设中。{key ? '这条策略现在在原来的回测工作台里打开：' : '没有指定要打开哪条策略：'}
        <a className="ml-1" href={pageHref(target.page, target.query)}>{key ? '去回测工作台' : '回策略库'}</a>
      </ShellNote>
    </div>
  )
}

/** #/strategy/tools?tool=lab|combo（占位）：高级工具页上线前先链接到原来的参数网格、母组合工作台。 */
export function ToolsPlaceholder() {
  const tool = useHashParams().get('tool')
  const tools = BACKTEST_WORKBENCHES.filter((wb) => wb.key === 'lab' || wb.key === 'combo')
  return (
    <div className="page">
      <PageHeader title="高级工具" page="strategy-tools" />
      <ShellNote>高级工具页正在建设中，参数网格和母组合仍在原来的回测页里：</ShellNote>
      <div className="flex flex-wrap gap-2">
        {tools.map((wb) => (
          <a key={wb.key} href={pageHref('backtest', { workbench: wb.key })} title={wb.desc} aria-current={tool === wb.key ? 'page' : undefined}
            className={`rounded-md border px-3 py-2 text-sm font-medium no-underline ${tool === wb.key ? 'border-[var(--accent)] text-[var(--accent)]' : 'border-[var(--line)] text-[var(--ink)]'}`}>
            {wb.label}
          </a>
        ))}
      </div>
    </div>
  )
}
