import { useEffect, useRef, useState } from 'react'
import type { MarketCloud } from '../../api/types'
import { waitedText } from '../../computeWait'
import { streamHub } from '../../hooks/streamHub'
import { cloudWaitsForScan, onScanDone } from './cloudModel'

/**
 * 服务刚启动、第一轮全市场扫描还没完时云图是空的：订阅推流，扫完马上重取，不用等下一次 10 秒轮询（轮询保留，推流断开时靠它）。
 * 返回已经等了多久（“已等 12 秒”），没在等时为空。
 */
export function useCloudReady(data: MarketCloud | null, refetch: () => unknown): string {
  const waiting = cloudWaitsForScan(data)
  const latest = useRef(refetch)
  useEffect(() => { latest.current = refetch })
  const [seconds, setSeconds] = useState(0)
  useEffect(() => {
    if (!waiting) return
    const since = Date.now()
    let timer = 0
    const tick = () => {
      setSeconds(Math.floor((Date.now() - since) / 1000))
      timer = window.setTimeout(tick, 1000)
    }
    tick()
    const stop = onScanDone(streamHub, () => { void latest.current() })
    return () => { window.clearTimeout(timer); stop() }
  }, [waiting])
  return waiting ? waitedText(seconds) : ''
}
