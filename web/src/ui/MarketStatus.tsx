import { useEffect, useState } from 'react'
import { api, type MarketStatus as MarketStatusData } from '../api'
import { QUERY_KEYS, queryCache } from '../hooks/useQuery'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { marketStatusRefreshDelay, serverClockOffset, timed } from '../topBarModel'

const MARKET_STATUS_STALE_MS = 5_000
/** 同一时刻（2 秒内）的强制重取合并成一次：几处 useMarketStatus 在状态切换点会同时重取。 */
const MARKET_STATUS_COALESCE_MS = 2_000
/** 市场状态的取数函数（共享缓存 QUERY_KEYS.marketStatus 用），结果带这次请求的收发时刻，用来对时。 */
export const fetchMarketStatus = timed(() => api.marketStatus())

/**
 * 市场状态与服务端时钟（顶栏状态胶囊等处用）。
 * 状态与时间都以服务端为准（北京时间 + 本地交易日历），在状态切换点重新拉取；时钟按服务端时间差每秒走一次。
 * 返回 status（还没读到时为 null）与按服务端对过时的当前毫秒数。
 */
export function useMarketStatus(): { status: MarketStatusData | null; serverNow: number } {
  const [status, setStatus] = useState<MarketStatusData | null>(null)
  const [offset, setOffset] = useState(0)
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    let timer = 0
    let alive = true
    // v4 P1：经共享缓存 QUERY_KEYS.marketStatus 取（首屏由 bootstrap 预置；首页等页面同 key 共用，5 秒内不重复请求）。
    // 定时重取（状态切换点、失败重试）强制请求，不复用切换前的缓存。
    const load = (force = false) => {
      queryCache.fetch(QUERY_KEYS.marketStatus, fetchMarketStatus, { staleMs: MARKET_STATUS_STALE_MS, force, coalesceMs: MARKET_STATUS_COALESCE_MS }).then(({ data: next, sentAt, receivedAt }) => {
        if (!alive) return
        setStatus(next)
        // H4 P1-1：按这次请求自己的收发时刻对时（复用缓存时也是当时那次请求的时刻），不读共享缓存的 updatedAt。
        const offset = serverClockOffset(next.now, sentAt, receivedAt)
        if (offset != null) setOffset(offset)
        timer = window.setTimeout(() => load(true), marketStatusRefreshDelay(next.nextChange, next.now))
      }, () => {
        if (alive) timer = window.setTimeout(() => load(true), 60_000)
      })
    }
    load()
    return () => { alive = false; window.clearTimeout(timer) }
  }, [])

  // 时钟每秒走一次；标签页隐藏时暂停（useVisibilityPoll），回到前台立即对时。
  useVisibilityPoll(() => setNow(Date.now()), 1000)
  return { status, serverNow: now + offset }
}
