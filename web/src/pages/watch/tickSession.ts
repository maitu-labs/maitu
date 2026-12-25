import type { TicksResp } from '../../api'
import { mergeTicks, type Tick, type TickEvent } from './liveModel.ts'

export type TickFeed = { ticks: Tick[]; available: boolean; reason: string; gap: boolean; loading: boolean }
export const emptyTicks = (loading: boolean): TickFeed => ({ ticks: [], available: true, reason: '', gap: false, loading })

/** 每次订阅独立维护游标。首包在途时仍接收推送，临时 REST 编号永不混入焦点流。 */
export function tickSession(readTicks: (since: number) => Promise<TicksResp>, publish: (f: TickFeed) => void) {
  let feed = emptyTicks(true)
  let generation = '', date = '', cursor = 0
  let revision = 0, temporary = false
  let active = true, loading = false, catchUp = false, focused = false
  const show = (next: TickFeed) => { feed = next; publish(feed) }
  const reset = (day = '', stream = '') => {
    revision++
    temporary = false
    date = day
    generation = stream
    focused = false
    cursor = 0
    show(emptyTicks(true))
  }
  const load = async () => {
    if (!active || loading) return
    loading = true
    const since = cursor
    const started = generation
    const requested = revision
    try {
      const r = await readTicks(since)
      if (!active || (since > 0 && requested !== revision)) return
      if (!r.focus) {
        if (catchUp) return
        reset()
        temporary = true
        show({ ...emptyTicks(false), ticks: mergeTicks([], r.ticks), available: r.available, reason: r.reason ?? '' })
        return
      }
      const stream = r.generation ?? '', day = r.date ?? ''
      if (date > day || (date === day && generation > stream)) return
      if (since && (started !== stream || (r.last ?? 0) < since)) {
        if (generation !== stream || generation === started) reset(day, stream)
        catchUp = true
        return
      }
      if (temporary || generation !== stream || date !== day) reset(day, stream)
      const last = r.last ?? 0
      const replace = !since || !!r.truncated
      const tail = replace ? feed.ticks.filter(t => t.id > last) : feed.ticks
      const ticks = mergeTicks(r.ticks, tail)
      cursor = catchUp ? last : Math.max(last, ticks.at(-1)?.id ?? 0)
      focused = true
      show({ ...emptyTicks(false), ticks, gap: (since > 0 && !!r.truncated) || feed.gap })
    } catch (e) {
      if (active) show({ ...feed, loading: false, reason: e instanceof Error ? e.message : String(e) })
    } finally {
      loading = false
      if (active && catchUp) { catchUp = false; void load() }
    }
  }
  const push = (ev: TickEvent) => {
    // 旧版服务端的 REST 和 SSE 都不带交易日和代次，统一用空串并靠游标回退识别换日。
    const day = ev.date ?? '', stream = ev.generation ?? ''
    if (!active || date > day || (date === day && generation > stream)) return
    if (temporary || generation !== stream || date !== day || ev.last < cursor) reset(day, stream)
    show({ ...emptyTicks(false), ticks: mergeTicks(feed.ticks, ev.ticks), gap: feed.gap || !!ev.gap })
    if (focused) cursor = ev.last
    else if (loading) catchUp = true
    else void load()
  }
  return { push, load, stop: () => { active = false } }
}
