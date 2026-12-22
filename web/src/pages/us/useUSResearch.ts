// v8-G3b：美股下方“财务”“资讯”页签的数据与选中逻辑（USTerminal 只挂载，规则见 usResearchModel.ts 的 stickyTab）。
import { useState } from 'react'
import { useUSFinancials } from './USFinancialsTab'
import { useUSNews } from './USNewsTab'
import { stickyTab, usResearchSkip, type SettledTab, type TabLike, type USResearchKey } from './usResearchModel'

/** 这只美股的财务与资讯（指数、ETF 不请求）。pending：财务还在读库（很快），记住的页签是“财务”时先不落定。 */
export function useUSResearch(code: string, secType: string | undefined) {
  const skip = usResearchSkip(secType)
  const financials = useUSFinancials(code, skip)
  const news = useUSNews(code, skip)
  const pending: USResearchKey[] = financials === undefined ? ['financials'] : []
  return { financials, news, avail: { financials: !!financials, news: !!news }, pending }
}

/** 每只股票首次落定的页签：晚到的页签（资讯 800 毫秒后才有）不抢走选中，只有用户点击才换。 */
export function useStickyTab<K extends string>(code: string, chosen: K | null, tabs: readonly TabLike<K>[], pending: readonly K[]) {
  const [settled, setSettled] = useState<SettledTab<K> | null>(null)
  const r = stickyTab(settled, code, chosen, tabs, pending)
  if (r.settle && r.tab && (settled?.code !== code || settled.tab !== r.tab)) setSettled({ code, tab: r.tab })
  return { tab: r.tab, pick: (k: K) => setSettled({ code, tab: k }) }
}
