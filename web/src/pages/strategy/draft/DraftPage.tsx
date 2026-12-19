import { useState } from 'react'
import type { StrategyDraft as Draft } from '../../../api'
import { pageHref } from '../../../navigationModel'
import StrategyDraft from '../../../StrategyDraft'
import { PageHeader } from '../../../ui/PageHeader'

// v6-W3（方案 8.2）：#/strategy/new 的占位页。批次 0 先渲染现有的 StrategyDraft（一句话生成规则草稿，不执行、不下单）；
// 合入后归 W4b，换成“描述 → 规则片 → 回测 → 体检 → 版本对比”的一页式草稿页。

/** #/strategy/new（占位）：一句话生成规则草稿；要回测还是去自定义工作台。 */
export default function DraftPage() {
  const [applied, setApplied] = useState<Draft | null>(null)
  return (
    <div className="page">
      <PageHeader title="一句话建策略" page="strategy-new" />
      <p role="note" className="m-0 text-sm text-[var(--ink-2)]" data-ux-block="strategy-shell">
        新的建策略页面正在建设中，先用原来的策略草稿：草稿只生成规则，回测要到
        <a className="mx-1" href={pageHref('backtest', { workbench: 'custom' })}>自定义回测</a>里做。
      </p>
      <section className="panel p-3">
        <StrategyDraft onApply={setApplied} />
      </section>
      {applied && (
        <p role="status" className="m-0 text-sm text-[var(--ink-2)]">
          草稿已生成。现在还不能从这里直接回测：请在
          <a className="mx-1" href={pageHref('backtest', { workbench: 'custom' })}>自定义回测</a>
          的“用自然语言创建策略草稿”里用同一句话再生成一次并套用。
        </p>
      )}
    </div>
  )
}
