import { lazy, Suspense, useEffect, useState } from 'react'
import { ArrowLeft } from 'lucide-react'
import { pageHref } from '../../../navigationModel'
import { replaceHashQuery } from '../../../hashRoute'
import { PageHeader } from '../../../ui/PageHeader'
import { BACKTEST_WORKBENCHES } from '../workbenches'

const TemperatureLab = lazy(() => import('../backtest/TemperatureLab'))
const ComboWorkbench = lazy(() => import('../backtest/ComboWorkbench'))

type Tool = 'lab' | 'combo'
const readTool = (): Tool => (new URLSearchParams(location.hash.split('?')[1] ?? '').get('tool') === 'combo' ? 'combo' : 'lab')

/**
 * v6-W6（方案 6.2 末条，D1）：#/strategy/tools?tool=lab|combo 高级工具。参数网格和母组合两个工作台原样迁入，
 * 从策略编辑页右上角“⋯”菜单进来（v11 P5），⌘K 也能直达。
 */
export default function ToolsPage() {
  const [tool, setToolState] = useState<Tool>(readTool)
  useEffect(() => {
    const onHash = () => setToolState(readTool())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  const setTool = (next: Tool) => { setToolState(next); replaceHashQuery('strategy-tools', { tool: next }) }
  const tools = BACKTEST_WORKBENCHES.filter((wb) => wb.key === 'lab' || wb.key === 'combo')
  return (
    <div className="page" data-ux-block="strategy-tools">
      <PageHeader title="高级工具" page="strategy-tools" />
      <div className="flex flex-wrap items-center gap-3">
        <a className="inline-flex items-center gap-1 text-sm no-underline" href={pageHref('library')}><ArrowLeft className="h-4 w-4" />策略库</a>
        <div className="seg" role="group" aria-label="高级工具">
          {tools.map((wb) => (
            <button key={wb.key} type="button" className={tool === wb.key ? 'on' : ''} aria-pressed={tool === wb.key} title={wb.desc} onClick={() => setTool(wb.key as Tool)}>
              {wb.label}
            </button>
          ))}
        </div>
      </div>
      <Suspense fallback={<div className="panel muted p-5">正在加载工作台…</div>}>
        {tool === 'combo' ? <ComboWorkbench /> : <TemperatureLab />}
      </Suspense>
    </div>
  )
}
