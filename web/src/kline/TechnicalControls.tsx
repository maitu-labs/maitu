import { useEffect, useRef, useState } from 'react'
import { cssVar } from '../cssVar'
import { boll, compareCloses, kdj, macd, rsi, sma } from './indicators'
import { type KlineData, type KlineLine } from './kline'
import { marketPalette, type Market } from '../marketPalette'
import { MA_OPTIONS, PANES, maSummary, readTechnicalPreferences, toggleMaPeriod, writeTechnicalPreferences, type Pane, type TechnicalPreferences } from './technicalPrefs'

type Preferences = TechnicalPreferences

export function useTechnicalSettings() {
  const [settings, setSettings] = useState<Preferences>(() => readTechnicalPreferences())
  return [settings, (next: Preferences) => {
    setSettings(next)
    writeTechnicalPreferences(next)
  }] as const
}

export function TechnicalControls({ settings, onChange, relative }: {
  settings: Preferences; onChange: (next: Preferences) => void; relative?: boolean
}) {
  const maRef = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    // 点菜单外任意处收起，避免下拉一直盖在图表上
    const close = (e: PointerEvent) => { const el = maRef.current; if (el?.open && !el.contains(e.target as Node)) el.open = false }
    document.addEventListener('pointerdown', close)
    return () => document.removeEventListener('pointerdown', close)
  }, [])
  return <div className="flex flex-wrap items-center gap-2">
    <div className="seg" aria-label="主图叠加">
      <button type="button" className={settings.ma ? 'on' : ''} aria-pressed={settings.ma} onClick={() => onChange({ ...settings, ma: !settings.ma })} title={`均线 ${maSummary(settings.maPeriods)}（图例带数值）`}>MA</button>
      <button type="button" className={settings.boll ? 'on' : ''} aria-pressed={settings.boll} onClick={() => onChange({ ...settings, boll: !settings.boll })} title="布林通道 20 / 2">BOLL</button>
      {relative && <button type="button" className={settings.relative ? 'on' : ''} aria-pressed={settings.relative} onClick={() => onChange({ ...settings, relative: !settings.relative })} title="将沪深300收盘价与标的按首个共同交易日归一化">对比沪深300</button>}
    </div>
    <details ref={maRef} className="ma-pick" data-ux-block="ma-periods">
      <summary title="选择要显示的均线周期，下次打开仍按这个选择">均线 {settings.maPeriods.join('/')}</summary>
      <div className="ma-pick-menu" role="group" aria-label="均线周期">
        {MA_OPTIONS.map((p) => {
          const on = settings.maPeriods.includes(p)
          const last = on && settings.maPeriods.length === 1
          return <label key={p} title={last ? '至少保留一条；要隐藏全部均线请关掉 MA' : undefined}>
            <input type="checkbox" checked={on} disabled={last}
              onChange={() => onChange({ ...settings, ma: true, maPeriods: toggleMaPeriod(settings.maPeriods, p) })} />
            <i style={{ background: `var(--ma${p})` }} aria-hidden />
            MA{p}
          </label>
        })}
      </div>
    </details>
    <div className="seg" aria-label="技术副图">
      {Object.entries(PANES).map(([value, label]) => <button type="button" key={value} className={settings.pane === value ? 'on' : ''} aria-pressed={settings.pane === value}
        onClick={() => onChange({ ...settings, pane: value as Pane })}>{label}</button>)}
    </div>
  </div>
}

export function withTechnicalIndicators(data: Omit<KlineData, 'lines'>, settings: Preferences, benchmark?: Record<string, number>, market: Market = 'cn'): KlineData {
  const { close, high, low, open, volume } = data
  const { up, down } = marketPalette(market)
  const [first, second, third] = ['--t-hot-1', '--t-cold-2', '--dim-2'].map(cssVar)
  const lines: KlineLine[] = []
  if (settings.ma) {
    // 方案 12.4：默认 MA5/20/60 三条、固定配色；“均线”下拉可改周期（含 MA10/30/120/250，按周期取 --ma<周期>），图例始终带数值。
    for (const period of settings.maPeriods) {
      lines.push({ name: `MA${period}`, color: cssVar(`--ma${period}`), data: sma(close, period) })
    }
  }
  let band: KlineData['band']
  if (settings.boll) {
    const { mid, lower, upper } = boll(close)
    const color = cssVar('--accent')
    lines.push({ name: 'BOLL 中轨', color, data: mid }, { name: 'BOLL 上轨', color, data: upper }, { name: 'BOLL 下轨', color, data: lower })
    band = { lower, upper, color }
  }
  if (benchmark) {
    lines.push({ name: '沪深300（归一化）', color: cssVar('--ink-2'), data: compareCloses(data.dates, close, benchmark) })
  }
  let pane: NonNullable<KlineData['pane']>
  switch (settings.pane) {
    case 'macd': {
      const { dif, dea, bars } = macd(close)
      pane = { name: 'MACD', lines: [{ name: 'DIF', color: first, data: dif }, { name: 'DEA', color: second, data: dea }],
        bars: { name: 'MACD 柱', values: bars, colors: bars.map((v) => v !== null && v >= 0 ? up : down) } }
      break
    }
    case 'rsi':
      pane = { name: 'RSI', levels: [30, 70], lines: [{ name: 'RSI(6)', color: first, data: rsi(close, 6) }, { name: 'RSI(14)', color: second, data: rsi(close, 14) }] }
      break
    case 'kdj': {
      const { k, d, j } = kdj(close, high, low)
      pane = { name: 'KDJ', lines: [{ name: 'K', color: first, data: k }, { name: 'D', color: second, data: d }, { name: 'J', color: third, data: j }] }
      break
    }
    default:
      pane = { name: 'VOL', lines: [], bars: volume ? { name: data.volUnit ? `成交量 (${data.volUnit})` : '成交量 (股)', values: volume,
        colors: close.map((v, i) => v >= (open?.[i] ?? close[i - 1] ?? v) ? up : down) } : undefined }
  }
  return { ...data, lines, band, pane }
}
