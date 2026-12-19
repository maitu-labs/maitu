import { useEffect, useState } from 'react'
import { pageHref } from '../../../navigationModel'
import { PageHeader } from '../../../ui/PageHeader'
import StrategyEditor from './StrategyEditor'
import { parseEditQuery } from './editModel'

function readQuery() {
  return parseEditQuery(location.hash.split('?')[1] ?? '')
}

/**
 * v6-W6（方案 5.1、6.2）：#/strategy/edit?key=…（打开一条策略）或 ?kind=…（新建，保存后换成 key）。
 * 从策略库进来，不在分段里；页头左侧“← 策略库”。
 */
export default function EditPage() {
  const [q, setQ] = useState(readQuery)
  useEffect(() => {
    const onHash = () => setQ(readQuery())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  if (!q.key && !q.kind) {
    return (
      <div className="page">
        <PageHeader title="策略编辑" page="strategy-edit" />
        <p className="m-0 text-sm text-[var(--ink-2)]">没有指定要打开哪条策略。<a className="ml-1" href={pageHref('library')}>回策略库</a></p>
      </div>
    )
  }
  return (
    <div className="page">
      <StrategyEditor key={q.key || `new:${q.kind}`} strategyKey={q.key || undefined} newKind={q.kind ?? undefined} />
    </div>
  )
}
