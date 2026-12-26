import { useEffect, useRef, useState } from 'react'
import type { MarketCloud } from '../../api/types'
import { waitedText } from '../../computeWait'
import { streamHub } from '../../hooks/streamHub'
import { cloudWaitsForScan, onScanDone } from './cloudModel'

/**
 * 首轮扫描完成后立即替换磁盘快照或空图。已画出快照或明确失败时不显示等待计时。
 * 返回已经等了多久（“已等 12 秒”），没在等时为空。
 */
export function useCloudReady(data: MarketCloud | null, refetch: () => unknown): string {
  const waiting = cloudWaitsForScan(data)
  const counting = waiting && !data?.restored && !data?.scanFailed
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
    if (counting) tick()
    const stop = onScanDone(streamHub, () => { void latest.current() })
    return () => { window.clearTimeout(timer); stop() }
  }, [waiting, counting])
  return counting ? waitedText(seconds) : ''
}
