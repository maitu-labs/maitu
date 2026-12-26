// v5 W6（方案 6.1、D1）：首页“隔夜美股”一行，整行可点进美股页（#/us）。美股收盘后到 A 股开盘前（北京时间早上，
// 周末与长假一直到 A 股复市开盘）显示：美东收盘日 + 一句话（纳指100、费城半导体、中概股涨跌家数）；逐个代码的涨跌在悬停里。
// 没装美股插件、不在显示时段、取不到数据时整行不渲染（不留空行、不显示 0）。是否显示由后端按日历判断。
import { useCallback, useEffect, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { api, type USOvernight } from '../../api'
import { OvernightDetails } from '../../OvernightDetails'
import { useUSMarket } from '../../hooks/useUSMarket'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { pageHref } from '../../navigationModel'
import { HelpTip } from '../../ui/HelpTip'
import { cleanSecName } from '../../ui/secNameModel'
import { usDisplayName } from '../watch/usWatchModel'
import { overnightSummary } from './overnightModel'
import { overnightTitle } from './todayModel'

export function useOvernightUS(): USOvernight | null {
  const { installed } = useUSMarket()
  const [data, setData] = useState<USOvernight | null>(null)
  const load = useCallback(() => api.usOvernight().then(setData, () => {}), [])
  useEffect(() => {
    if (!installed) { setData(null); return }
    void load()
  }, [installed, load])
  // 时段边界（A 股 09:30 开盘）靠后端判断：每 5 分钟看一次，开盘后自动收起。
  useVisibilityPoll(() => load(), installed ? 5 * 60_000 : null)
  return installed && data?.show && data.groups?.length ? data : null
}

export function OvernightUSLine({ data }: { data: USOvernight }) {
  const groups = (data.groups ?? []).map((g) => ({ ...g, items: g.items.map((it) => ({ ...it, name: cleanSecName(it.code, usDisplayName(it.code, it.name), 'us') })) }))
  const summary = overnightSummary(groups)
  const detail = overnightTitle(groups)
  // 授权说明（非交易所授权数据）放在页脚的合规声明里（常驻白名单，每页出现一次），这一行只留结论，最多两行。
  return (
    <div className="today-line today-us" data-ux-block="overnight-us" aria-label="隔夜美股">
      <a className="today-us-link" href={pageHref('us')} title={`${detail}\n点击打开美股看盘`} aria-describedby={`today-us-detail`}>
        <span className="today-line-tag">隔夜美股</span>
        <span className="today-us-date mono max-sm:hidden">{data.date ? `美东 ${data.date.slice(5)}` : '美东收盘'}</span>
        <span className="today-us-sum">{summary || '点开看美股收盘'}</span>
        <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--ink-3)]" aria-hidden />
      </a>
      <span id="today-us-detail" className="sr-only">{detail}</span>
      <OvernightDetails />
      <HelpTip helpKey="overnight-us" label="隔夜美股" />
    </div>
  )
}
