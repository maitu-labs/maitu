import { useEffect, useState } from 'react'
import { strategyApi } from '../../../api/endpoints'
import { parseEditPrefill } from '../backtest/backtestRoute'
import { HOME_STRATEGY_KEY, pageHref } from '../../../navigationModel'
import { PageHeader } from '../../../ui/PageHeader'
import StrategyEditor from './StrategyEditor'
import { HOME_FALLBACK_KEY, homeStrategyKey, parseEditQuery } from './editModel'

function readQuery() {
  const search = location.hash.split('?')[1] ?? ''
  const q = parseEditQuery(search)
  return { ...q, search, prefill: q.key ? undefined : parseEditPrefill(search, q.kind) }
}

/**
 * v6-W7（方案 5.2）：旧书签 #/strategy/backtest?workbench=thermo 跳到 #/strategy/edit?key=home。纯函数不知道首页在用的是哪条，
 * 这里读一次策略列表换成真实 key（replaceState，不新增历史），之后和直接打开那条策略一样。
 */
function useHomeKey(active: boolean): string | null {
  const [key, setKey] = useState<string | null>(null)
  useEffect(() => {
    if (!active) return
    let alive = true
    const settle = (next: string) => {
      if (!alive) return
      setKey(next)
      try { history.replaceState(history.state, '', pageHref('strategy-edit', { key: next })) } catch { /* 个别嵌入环境禁止改写历史 */ }
    }
    strategyApi.list(true).then(
      (r) => settle(homeStrategyKey(r.items)),
      () => settle(HOME_FALLBACK_KEY),
    )
    return () => { alive = false }
  }, [active])
  return key
}

/**
 * v6-W6（方案 5.1、6.2）：#/strategy/edit?key=…（打开一条策略）或 ?kind=…（新建，保存后换成 key）。
 * 从策略库进来，不在分段里；页头左侧“← 策略库”。v6-W7：新建时认旧回测地址带来的预填（target / universe / mf）。
 */
export default function EditPage() {
  const [q, setQ] = useState(readQuery)
  useEffect(() => {
    const onHash = () => setQ(readQuery())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  const isHome = q.key === HOME_STRATEGY_KEY
  const homeKey = useHomeKey(isHome)
  if (!q.key && q.kind === 'multifactor' && new URLSearchParams(q.search).has('mf') && !q.prefill?.mf) {
    return <div className="page">
      <PageHeader title="策略编辑" page="strategy-edit" />
      <p role="alert">回测参数不完整或与当前方案不符。<a href={pageHref('screener')}>回选股重新带入</a></p>
    </div>
  }
  if (!q.key && !q.kind) {
    return (
      <div className="page">
        <PageHeader title="策略编辑" page="strategy-edit" />
        <p className="m-0 text-sm text-[var(--ink-2)]">没有指定要打开哪条策略。<a className="ml-1" href={pageHref('library')}>回策略库</a></p>
      </div>
    )
  }
  if (isHome && !homeKey) return <div className="page"><div className="panel p-5 text-sm text-[var(--ink-2)]" aria-live="polite">正在打开首页在用的策略…</div></div>
  const key = isHome ? homeKey! : q.key
  return (
    <div className="page">
      <StrategyEditor key={key || `new:${q.kind}:${q.search}`} strategyKey={key || undefined} newKind={q.kind ?? undefined} prefill={q.prefill} />
    </div>
  )
}
