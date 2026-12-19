import { useCallback, useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { api, type FactorResearchResp } from '../../api'
import FactorResearchPanel from '../../FactorResearchPanel'
import { ErrorState, LoadingState } from '../../ui/StateViews'
import { pageHref } from '../../navigationModel'
import { PageHeader } from '../../ui/PageHeader'

/**
 * V16：研究区“因子研究”（#/research/factors）。进入即计算（服务端有缓存），结果面板复用选股页的 FactorResearchPanel，
 * 面板先给一句话结论与强弱图（V13），原表折叠为“明细”；样本不足时给出“缺什么 · 怎么补”。选股页的因子研究 tab 已移到这里。
 * v5 W9：标题下的介绍句删掉（Rank IC、IR 的解释改成列名上的术语悬停，页面用途在标题 ⓘ 里）。
 */
export default function FactorsPage() {
  const [research, setResearch] = useState<FactorResearchResp | null>(null)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')

  const load = useCallback(() => {
    setBusy(true)
    setError('')
    api.factorResearch().then(setResearch, (e: unknown) => setError(e instanceof Error ? e.message : String(e))).finally(() => setBusy(false))
  }, [])

  useEffect(() => { load() }, [load])

  return (
    <div className="page" data-ux-block="factor-research">
      <PageHeader title="因子研究" page="factors" actions={<>
        <a className="btn btn-ghost no-underline" href={pageHref('screener')}>用因子选股</a>
        <button type="button" className="btn" disabled={busy} onClick={load}>
          <RefreshCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin motion-reduce:animate-none' : ''}`} aria-hidden />
          刷新结果
        </button>
      </>} />
      {error
        ? <ErrorState title="因子研究计算失败" error={error} onRetry={load} />
        : busy && !research
          ? <section className="panel"><LoadingState inline className="px-4 py-5" label="正在逐月统计因子表现（首次约 1–2 分钟，之后读缓存）…" /></section>
          : research && <FactorResearchPanel research={research} />}
    </div>
  )
}
