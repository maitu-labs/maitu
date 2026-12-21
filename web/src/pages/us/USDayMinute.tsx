// 美股日 K 双击某一天弹出当天分时卡片（v7 历史分时第二步）：状态、取数与卡片都在这里，日 K 只多接一个回调。
// 日期是美东日期；卡片按美东常规时段画（提前收盘日只到 13:00），并写北京时间对照。
// 数据：通达信扩展行情历史分时（稳定约半年，更早时有时无），最近约 30 天 Yahoo 兜底；当天的走势在“1分”页。
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { api } from '../../api'
import { DayMinuteCard } from '../../charts/DayMinuteCard'

type Open = { date: string; at: { x: number; y: number } }

/** 美股日 K 的当天分时卡片：open 交给日 K 的 onBarActivate，card 渲染在图表旁边（卡片自己挂到 body 上）。换代码时关掉。 */
export function useUSDayMinute(code: string, name: string, dates: readonly string[], digits: number): { open: (date: string, at: { x: number; y: number }) => void; card: ReactNode } {
  const [state, setState] = useState<Open | null>(null)
  useEffect(() => { setState(null) }, [code])
  const open = useCallback((date: string, at: { x: number; y: number }) => setState({ date, at }), [])
  const load = useCallback((date: string, signal: AbortSignal, retry?: boolean) => api.usMinuteDay(code, date, signal, retry), [code])
  const card = state ? (
    <DayMinuteCard key={code} title={name ? `${name} ${code}` : code} datePrefix="美东" loadingText="正在依次尝试几台行情主站取这一天的分时…" date={state.date} at={state.at} dates={dates} digits={digits}
      load={load} onDate={(date) => setState((s) => (s ? { ...s, date } : s))} onClose={() => setState(null)} />
  ) : null
  return { open, card }
}
