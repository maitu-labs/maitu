// v8-G2（方案 2.26、6.3 G2）：美股、加密下方面板的页签。纯函数，node --test 见 bottomTabsModel.test.mjs。
//   - 美股：概况、K 线读盘、（财务、资讯留给 G3）、笔记；加密：概况、合约指标、笔记、归档状态；
//   - 没数据的页签不出现；上次停留的页签这次不出现时退到第一个（退的结果不写回记忆，下次有了还回到用户选的那个）。

export interface BottomTab<K extends string> { key: K; label: string }

/** 选中哪个页签：用户选过且这次还在就用它，否则第一个。 */
export function pickBottomTab<K extends string>(chosen: K | null | undefined, tabs: readonly BottomTab<K>[]): K | null {
  if (chosen && tabs.some((t) => t.key === chosen)) return chosen
  return tabs[0]?.key ?? null
}

export type USBottomKey = 'overview' | 'readbar' | 'notes'

/** 美股下方页签：概况只在有数据时出现（取数中先按有处理，见 overviewAvailable）。 */
export function usBottomTabs(avail: { overview: boolean }): BottomTab<USBottomKey>[] {
  const tabs: BottomTab<USBottomKey>[] = []
  if (avail.overview) tabs.push({ key: 'overview', label: '概况' })
  tabs.push({ key: 'readbar', label: 'K 线读盘' }, { key: 'notes', label: '笔记' })
  return tabs
}

export const parseUSBottomKey = (v: string | null | undefined): USBottomKey | null =>
  (v === 'overview' || v === 'readbar' || v === 'notes' ? v : null)

export type CryptoBottomKey = 'overview' | 'perp' | 'notes' | 'archive'

/** 加密下方页签：永续没开（或这个币不在永续品种里）时没有“合约指标”；概况只在有数据时出现。 */
export function cryptoBottomTabs(avail: { overview: boolean; perp: boolean }): BottomTab<CryptoBottomKey>[] {
  const tabs: BottomTab<CryptoBottomKey>[] = []
  if (avail.overview) tabs.push({ key: 'overview', label: '概况' })
  if (avail.perp) tabs.push({ key: 'perp', label: '合约指标' })
  tabs.push({ key: 'notes', label: '笔记' }, { key: 'archive', label: '归档状态' })
  return tabs
}
