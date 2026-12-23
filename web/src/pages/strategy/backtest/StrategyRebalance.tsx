import { useState } from 'react'
import { api, type SimAccount, type SimStrategyInput, type SimStrategyScopedPreview } from '../../../api'
import { useConfirm, useToast } from '../../../ui/Feedback'
import { AIScreenButton } from '../../../ui/AIWorkflowButtons'
import { ErrorState } from '../../../ui/StateViews'
import { RebalancePreview } from '../../../ui/RebalancePreview'

/** 资金上限缺省 30%（方案 v6 §4.5）：策略只用账户的一部分资金，只动自己范围内、归它名下的持仓。 */
const DEFAULT_ALLOC = 30

export default function StrategyRebalance({ input }: { input: SimStrategyInput }) {
  const [accounts, setAccounts] = useState<SimAccount[] | null>(null)
  const [account, setAccount] = useState(0)
  const [alloc, setAlloc] = useState(DEFAULT_ALLOC)
  const [preview, setPreview] = useState<SimStrategyScopedPreview | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const confirm = useConfirm()
  const toast = useToast()
  const allocValid = Number.isFinite(alloc) && alloc >= 1 && alloc <= 100
  const body = { ...input, allocPct: alloc / 100 }

  const choose = async () => {
    setBusy(true)
    setError('')
    try {
      const response = await api.simAccounts()
      setAccounts(response.accounts ?? [])
      setAccount(response.accounts?.[0]?.id ?? 0)
    } catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const load = async () => {
    setBusy(true)
    setError('')
    setPreview(null)
    try { setPreview(await api.previewSimStrategyScoped(account, body)) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const submit = async () => {
    if (!preview || !await confirm({ title: '提交模拟盘调仓委托', message: `向「${accounts?.find((item) => item.id === account)?.name}」提交 ${preview.plan.orders.length} 笔模拟委托？`, confirmText: '提交模拟委托' })) return
    setBusy(true)
    setError('')
    try {
      const result = await api.confirmSimStrategyScoped(account, body, preview.confirm)
      toast.success(`已提交 ${result.ids.length} 笔模拟委托`)
      setPreview(null)
      setAccounts(null)
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); setPreview(null) }
    finally { setBusy(false) }
  }
  return <div className="grid gap-2 text-xs">
    {!accounts && <button type="button" className="btn justify-self-start" disabled={busy} onClick={choose}>带入模拟盘调仓</button>}
    {accounts && <div className="grid gap-2">
      {accounts.length > 0 ? <div className="flex flex-wrap items-end gap-2">
        <label className="grid gap-1">模拟账户<select value={account} disabled={busy} onChange={(e) => { setAccount(+e.target.value); setPreview(null) }}>
          {accounts.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
        </select></label>
        <label className="grid gap-1" title="目标市值 = 账户总资产 × 资金上限 × 策略目标仓位；只动策略自己的标的">资金上限（%）
          <input type="number" className="w-20" min={1} max={100} step={5} value={alloc} disabled={busy} aria-invalid={!allocValid}
            onChange={(e) => { setAlloc(e.target.valueAsNumber); setPreview(null) }} />
        </label>
        <button type="button" className="btn" disabled={busy || !account || !allocValid} onClick={load}>预览模拟调仓</button>
      </div> : <a href="#/sim">先创建模拟账户</a>}
      {!allocValid && <span className="text-[var(--bad)]">资金上限须在 1%–100% 之间</span>}
      {preview && <RebalancePreview orders={preview.plan.orders} info={preview} names={preview.names} prices={preview.plan.prices}
        note={preview.plan.note} date={preview.date} busy={busy} onConfirm={submit} actions={<AIScreenButton orders={preview.plan.orders} />} />}
    </div>}
    {error && <ErrorState error={error} />}
  </div>
}
