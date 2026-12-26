import type { SimAccount, SimOrder, SimView } from '../../api/types'

/** 指定账户不存在或服务端返回了别的账户时，不能把该视图交给下单表单。 */
export async function loadOrderAccount(accounts: SimAccount[], pinned: number | undefined, saved: number, read: (id: number) => Promise<SimView>) {
  const found = accounts.find((a) => a.id === (pinned ?? saved))
  const account = pinned === undefined ? found ?? accounts[0] : found
  if (!account) return null
  const view = await read(account.id)
  return view.account.id === account.id ? view : null
}

export function accountOrders(view: SimView | null, sec: { kind: string; code: string } | null) {
  const orders = (view?.orders ?? []).filter((o) => o.kind === sec?.kind && o.code === sec?.code)
  const fills = orders.filter((o): o is SimOrder & { fillDate: string; fillPrice: number } =>
    o.status === 'filled' && !!o.fillDate && (o.fillPrice ?? 0) > 0)
    .sort((a, b) => b.fillDate.localeCompare(a.fillDate) || b.id - a.id)
    .map(({ id, side, fillDate, fillPrice, qty }) => ({ id, side, fillDate, fillPrice, qty, accountName: view?.account.name ?? '' }))
  const pending: string[] = []
  for (const side of ['buy', 'sell']) {
    const same = orders.filter((o) => o.status === 'pending' && o.side === side)
    if (!same.length) continue
    const qty = same.reduce((n, o) => n + o.qty, 0)
    pending.push(`待${side === 'buy' ? '买' : '卖'} ${qty.toLocaleString('zh-CN')} ${sec?.kind === 'fund' ? '份' : '股'} · ${same.length} 笔`)
  }
  return { fills, pending }
}
