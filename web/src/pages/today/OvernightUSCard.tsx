// 方案 U2：首页“隔夜美股”小卡。美股收盘后到 A 股开盘前（北京时间早上，周末与长假一直到 A 股复市开盘）显示
// 主要指数、中概股、ETF 与自选美股的收盘涨跌，帮助判断 A 股科技、半导体板块和纳指 QDII 的开盘情绪。
// 没装美股插件、不在显示时段、取不到数据时整张卡不渲染（不留空面板、不显示 0）。是否显示由后端按日历判断。
import { useCallback, useEffect, useState } from 'react'
import { api, type USOvernight } from '../../api'
import { useUSMarket } from '../../hooks/useUSMarket'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { marketPalette, useUSStockPalette } from '../../marketPalette'
import { quoteHash } from '../../quoteTargets'
import { HelpTip } from '../../ui/HelpTip'
import { cleanSecName } from '../../ui/secNameModel'
import { fmtSignedPct, fmtUSPrice, toneOf, usDisplayName } from '../watch/usWatchModel'
import { overnightSummary } from './overnightModel'

export function OvernightUSCard() {
  const { installed } = useUSMarket()
  const [data, setData] = useState<USOvernight | null>(null)
  const load = useCallback(() => api.usOvernight().then(setData, () => {}), [])
  useEffect(() => {
    if (!installed) { setData(null); return }
    void load()
  }, [installed, load])
  // 时段边界（A 股 09:30 开盘）靠后端判断：每 5 分钟看一次，开盘后自动收起。
  useVisibilityPoll(() => load(), installed ? 5 * 60_000 : null)
  const pal = marketPalette(useUSStockPalette())
  if (!installed || !data?.show || !data.groups?.length) return null
  const groups = data.groups.map((g) => ({ ...g, items: g.items.map((it) => ({ ...it, name: cleanSecName(it.code, usDisplayName(it.code, it.name), 'us') })) }))
  const summary = overnightSummary(groups)
  const tone = (v: number) => { const t = toneOf(v); return t === 'up' ? pal.upClass : t === 'down' ? pal.downClass : '' }
  return (
    <section className="panel today-us" aria-label="隔夜美股" data-ux-block="overnight-us">
      <div className="today-us-head">
        <h2 className="m-0 text-sm font-semibold">隔夜美股</h2>
        <HelpTip helpKey="overnight-us" label="隔夜美股" />
        <span className="muted text-xs">美东 {data.date?.slice(5)} 收盘{data.closeAt ? `（北京 ${data.closeAt.slice(5)}）` : ''}</span>
        {summary && <span className="today-us-sum">{summary}</span>}
        <span className="tag tag-muted ml-auto" title={data.dataNote ? `插件说明：${data.dataNote}` : '免费公开源，非交易所授权'}>{data.dataLicense ?? '非交易所授权数据'}</span>
        <a className="text-xs text-[var(--accent)]" href={quoteHash({ kind: 'us', code: 'QQQ' })}>美股看盘 →</a>
      </div>
      <div className="today-us-groups">
        {groups.map((g) => (
          <div key={g.key} className="today-us-group">
            <span className="k">{g.label}</span>
            {g.items.map((it) => (
              <a key={it.code} href={quoteHash({ kind: 'us', code: it.code })} title={`${it.name || it.code} ${it.code}：收 ${fmtUSPrice(it.close)} · 美东 ${it.date}`}>
                <span className="n">{it.name || it.code}</span>
                <span className={`mono ${tone(it.pct)}`}>{fmtSignedPct(it.pct)}</span>
              </a>
            ))}
          </div>
        ))}
      </div>
    </section>
  )
}
