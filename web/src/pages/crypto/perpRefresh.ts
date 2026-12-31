import type { Dispatch, SetStateAction } from 'react'
import { api, type CryptoDerivatives } from '../../api'
import { startVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { historyOnly } from './cryptoPerp'

export type PerpState = { response: CryptoDerivatives | null; error: string; pending?: boolean }
const REFRESH_MS = 5 * 60_000

export function watchPerp(symbol: string, venue: string, days: number, update: Dispatch<SetStateAction<PerpState>>) {
  const ctrl = new AbortController()
  // 先于轮询器处理前台恢复。即使上一轮仍在途，过期的判断也先撤下。
  let hiddenAt = document.visibilityState === 'hidden' ? Date.now() : null
  const visibility = () => {
    if (document.visibilityState === 'hidden') { hiddenAt = Date.now(); return }
    if (hiddenAt !== null && Date.now() - hiddenAt >= REFRESH_MS) {
      update(prev => ({ response: historyOnly(prev.response), error: '', pending: true }))
    }
    hiddenAt = null
  }
  document.addEventListener('visibilitychange', visibility)
  const poll = startVisibilityPoll(async ({ active }) => {
    try {
      const r = await api.cryptoPerpDerivatives(symbol, venue, days, ctrl.signal)
      if (!active()) return
      // HTTP 200 的正文解析失败时 request 返回 null。
      if (!r || !r.asOf || !Array.isArray(r.signals) || ![r.funding, r.oi, r.basis, r.lsr].every(Array.isArray) ||
          (r.settled !== null && (!Number.isFinite(r.settled?.rate) || !Number.isFinite(r.settled.t) || r.settled.t <= 0 ||
            Number.isNaN(new Date(r.settled.t).getTime()) || (r.settled.annualized != null && !Number.isFinite(r.settled.annualized)))) ||
          r.signals.some(s => !s || s.venue !== venue || !Array.isArray(s.reasons) || (s.status === 'triggered' && !r.settled))) {
        throw new Error('合约指标数据不完整')
      }
      if (r.symbol !== symbol || r.venue !== venue || r.days !== days) throw new Error('返回数据与当前合约或周期不符')
      update({ response: r, error: '' })
    } catch (e) {
      if (!active()) return
      const error = e instanceof Error && e.message ? e.message : '合约指标读取失败'
      update(prev => ({ response: historyOnly(prev.response), error }))
    }
  }, REFRESH_MS, { immediate: true })
  return () => {
    document.removeEventListener('visibilitychange', visibility)
    poll.stop()
    ctrl.abort()
  }
}
