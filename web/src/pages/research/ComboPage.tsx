import ComboWorkbench from '../../ComboWorkbench'
import { pageHref } from '../../navigationModel'
import { PageHeader } from '../../ui/PageHeader'

/**
 * V16：研究区“多策略母组合”（#/research/combo）。v5 W8 起母组合是策略回测的第 6 个工作台
 * （#/strategy/backtest?workbench=combo，同一个 ComboWorkbench）；这个旧页面在 W11 改成跳转之前原样保留入口。
 * 标题下的介绍句收进标题 ⓘ 的帮助抽屉（L3）。
 */
export default function ComboPage() {
  return (
    <div className="page" data-ux-block="combo-research">
      <PageHeader title="多策略母组合" page="combo" actions={
        <a className="btn btn-ghost no-underline" href={pageHref('backtest', { workbench: 'custom' })}>新建自定义策略</a>
      } />
      <ComboWorkbench />
    </div>
  )
}
