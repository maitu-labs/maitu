import { useEffect, useMemo, useState } from 'react'
import { api } from '../../api'
import type { MarketCloud } from '../../api/types'
import { useQuery } from '../../hooks/useQuery'
import { pageHref } from '../../navigationModel'
import { HelpTip } from '../../ui/HelpTip'
import { LoadingState } from '../../ui/StateViews'
import { CloudMap, compactHint } from './CloudMap'
import { cloudCompactKey, cloudPollMs, cloudStatus, compactAsOf, COMPACT_TOP, decodeCloud, refreshText, type CloudHit } from './cloudModel'
import { useCloudReady } from './useCloudReady'
import './cloud.css'

// v4 P6：云图小图（方案 7.1 末段、P8 首页“行业热力”的替代品）。同一引擎的 compact 模式：只画一级 + 二级、
// 每个二级行业最多 12 只、悬停只出一行提示（不出完整浮窗），右上角“全屏云图 →”。点个股进看盘，点一级标题去云图页。
// 本包不改首页（P8 负责挂上去）：<CloudMapCompact /> 自己取数、自己轮询。v4 P18 起用自己的缓存 key（cloudCompactKey，只有前 12 只）。

// v5 W6（方案 6.1、2.2 第 4 条）：首页中栏只用这一个小图（同一引擎、同一数据），只改外框：口径（面积 = 总市值 · 颜色 = 涨跌）进 ⓘ，
// 面板头只留“范围 + 时间”；底部提示只在悬停时出现（不再常驻“悬停看名称与涨跌…”）。不传 height 时撑满父容器（首页三栏用）。
export function CloudMapCompact({ height, className = '' }: { height?: number; className?: string }) {
  const [hit, setHit] = useState<CloudHit | null>(null)
  // 与云图页同一个共享缓存 key（A 股全图、总市值）：从首页点“全屏云图”不用再取一次。
  const [pollMs, setPollMs] = useState<number | null>(null)
  // v4 P18：只取每个二级行业前 12 只（与小图画的一致），体积约为全图的四分之一；云图页先拿它画出占位。
  const q = useQuery<MarketCloud>(cloudCompactKey(), () => api.marketCloudTop(COMPACT_TOP), { staleMs: 15_000, intervalMs: pollMs })
  const data = q.data ?? null
  const failed = !data && q.error != null
  useEffect(() => { setPollMs(cloudPollMs(data)) }, [data])
  const waited = useCloudReady(data, q.refetch)
  const decoded = useMemo(() => (data?.available ? decodeCloud(data) : null), [data])
  const status = cloudStatus(data)
  const onPick = (h: CloudHit) => {
    if (h.kind === 'stock') location.hash = `#/watch/stock/${encodeURIComponent(h.code)}`
    else location.hash = pageHref('cloud')
  }
  return (
    <section className={`panel cloud-compact ${className}`} aria-label="云图（小图）" data-ux-block="cloud-compact">
      <div className="panel-head border-b border-[var(--line)]">
        <strong>行业云图</strong>
        <HelpTip helpKey="cloud-compact" label="行业云图" />
        {data?.asOf && <span className={data.stale ? 'tag tag-warn mono' : 'muted text-xs mono'} title={`面积 = 总市值 · 颜色 = 涨跌 · ${refreshText(data)}`}>{compactAsOf(data)}</span>}
        <a className="ml-auto text-xs text-[var(--accent)]" href={pageHref('cloud')}>全屏云图 →</a>
      </div>
      <div className="cloud-compact-stage" style={height ? { height } : undefined}>
        {decoded ? (
          <CloudMap data={decoded} compact onHover={(h) => setHit(h)} onPick={onPick}
            label={`行业云图小图：${decoded.groups.length} 个一级行业。打开全屏云图看个股详情。`} />
        ) : failed ? (
          <p className="cloud-state">云图暂时取不到，<a href={pageHref('cloud')}>打开全屏云图</a>重试</p>
        ) : data && status.kind !== 'ok' ? (
          <p className="cloud-state px-3 text-center" role="status">{status.text}{waited && `，${waited}`}</p>
        ) : (
          <LoadingState rows={3} label="正在加载云图…" />
        )}
      </div>
      <div className="cloud-compact-hint" role="status">{decoded && hit ? compactHint(decoded, hit) : ''}</div>
    </section>
  )
}

export default CloudMapCompact
