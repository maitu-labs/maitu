// WP-5 U4：模拟盘手工下单成功后的提示文案（纯函数，供 node --test 直接导入）。
// 新委托一律以 pending 入库，按提交日之后第一个交易日的收盘价撮合（见 docs/sim.md）。
// v7 W6：成交日写具体日期（服务端 GET /api/sim/accounts/{id}/live 的 nextMatchDate），还没取到时写“下一交易日收盘成交”。
import { matchSentence } from './pages/portfolio/portfolioModel.ts'

export type SimOrderNoticeInput = { ids: number[]; code: string; name?: string; side: 'buy' | 'sell'; qty: number; matchDate?: string }

export function simOrderPlacedMessage({ ids, code, name, side, qty, matchDate }: SimOrderNoticeInput): string {
  const target = [code, name?.trim()].filter(Boolean).join(' ')
  const head = ids.length ? `委托 #${ids.join('、#')} 已提交` : '委托已提交'
  return `${head}：${side === 'buy' ? '买入' : '卖出'} ${target} ${qty.toLocaleString('zh-CN')} 股 · 状态：待撮合，${matchSentence(matchDate)}`
}
