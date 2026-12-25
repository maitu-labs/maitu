import type { SimLive, SimOrderInput } from '../../api'
import { simLiveApi } from '../../api/endpoints'
import { startVisibilityPoll } from '../../hooks/useVisibilityPoll'

/** 每次展开独立取数。收起时取消在途请求，切回前台也先暂停使用旧的可卖量。 */
export function openOrderPanel(id: number, show: (value: SimLive | null) => void) {
  const controller = new AbortController()
  show(null)
  const poll = startVisibilityPoll(async ({ active }) => {
    show(null)
    const data = await simLiveApi.get(id, controller.signal)
    if (active()) show(data)
  }, 60_000, { immediate: true })
  return () => { poll.stop(); controller.abort() }
}

/** 除权后全部可卖数量可能含小数。手动输入仍限整数，比例按钮的结果原样交给风控。 */
export function quickOrderInput(code: string, side: SimOrderInput['side'], text: string): SimOrderInput {
  const n = Number(text)
  const qty = Number.isFinite(n) && n > 0 ? (side === 'sell' ? n : Math.floor(n)) : 0
  return { code, side, qty, note: '看盘页快捷下单' }
}
