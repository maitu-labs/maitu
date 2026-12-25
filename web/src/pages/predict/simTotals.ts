import type { PMAccountView } from '../../api'

/** 任一账户缺价时不发布汇总权益和收益。有效的零权益仍参与汇总。 */
export function simTotals(accounts: PMAccountView[]) {
  let equity = 0
  let initial = 0
  for (const view of accounts) {
    if (view.equity == null) return null
    equity += view.equity
    initial += view.account.cash
  }
  return { equity, pnl: equity - initial }
}

/** 旧版账本没有权限字段，配置未知时保留只读访问。 */
export function simReadOnly(ledger: { readOnly?: boolean } | null) {
  return ledger?.readOnly !== false
}
