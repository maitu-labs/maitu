import { useEffect, useState } from 'react'
import { api, type AppConfig } from '../api'
import { useConfigPatch } from '../hooks/useConfigPatch'
import { DEFAULT_PERP_SYMBOLS, PERP_VENUES, parseList, readPerpForm, validatePerpForm } from '../settingsConfig'
import { Segmented } from '../ui/Segmented'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow, SwitchRow } from '../ui/SettingRow'
import { ErrorState, LoadingState } from '../ui/StateViews'
import { settingText } from './settingsIndex'
import './controls.css'
import { Desc } from './SettingInfo'

type Primary = 'auto' | 'okx' | 'binance'
const VENUE_LABEL: Record<string, string> = { okx: 'OKX', binance: '币安' }
const PRIMARY_OPTIONS: { value: Primary; label: string }[] = [{ value: 'auto', label: '自动' }, { value: 'okx', label: 'OKX' }, { value: 'binance', label: '币安' }]

/**
 * 加密行情设置（默认交易所、永续合约）。系统设置“数据与同步”里用，加密页的“交易所与代理”抽屉也挂它（P15）。
 * 改了立即生效（PATCH /api/config），提示里 5 秒内可撤销。不传 config 时自己读一次配置。
 */
export function CryptoSettings({ config: shared, onConfig, title = '加密行情', collect = false }: { config?: AppConfig | null; onConfig?: (c: AppConfig) => void; title?: string; /** 显示“模块关着时仍采集”两行（设置页用；加密页抽屉里模块必然开着，不显示） */ collect?: boolean }) {
  const [own, setOwn] = useState<AppConfig | null>(null)
  const [loadError, setLoadError] = useState('')
  const config = shared ?? own
  const [busy, setBusy] = useState('')
  const [symbols, setSymbols] = useState(() => readPerpForm(config).symbolsText)

  useEffect(() => {
    if (shared !== undefined) return
    let alive = true
    api.appConfig().then((r) => { if (alive) setOwn(r.config) }, (e) => { if (alive) setLoadError(e instanceof Error ? e.message : String(e)) })
    return () => { alive = false }
  }, [shared])
  useEffect(() => { setSymbols(readPerpForm(config).symbolsText) }, [config])

  const apply = useConfigPatch((latest) => {
    if (shared === undefined) setOwn(latest)
    onConfig?.(latest)
  })

  if (!config) return loadError ? <ErrorState title="读取加密行情设置失败" error={loadError} /> : <LoadingState inline label="正在读取加密行情设置" />

  const perp = readPerpForm(config)
  const primary = (config.crypto.primary || 'auto') as Primary
  const run = async (key: string, change: Parameters<typeof apply>[0]) => {
    setBusy(key)
    await apply(change)
    setBusy('')
  }

  const primaryText = settingText('crypto.primary')
  const perpText = settingText('crypto.perp.enabled')
  const venuesText = settingText('crypto.perp.venues')
  const symbolsText = settingText('crypto.perp.symbols')
  const symbolError = perp.enabled ? validatePerpForm({ ...perp, symbolsText: symbols }) : ''

  const togglePerp = (next: boolean) => {
    const rawVenues = config.crypto.perp?.venues ?? []
    const rawSymbols = config.crypto.perp?.symbols ?? []
    // 第一次打开时补上默认交易所与品种，否则后端没有可拉的对象。
    const value = next && (!rawVenues.length || !rawSymbols.length)
      ? { enabled: true, venues: rawVenues.length ? rawVenues : ['okx'], symbols: rawSymbols.length ? rawSymbols : DEFAULT_PERP_SYMBOLS }
      : { enabled: next }
    void run('perp', { path: 'crypto.perp', value, previous: { enabled: !next }, undoValue: () => ({ enabled: !next }), label: perpText.title, valueText: next ? '开启' : '关闭' })
  }
  const toggleVenue = (venue: string, on: boolean) => {
    const next = PERP_VENUES.filter((v) => (v === venue ? on : perp.venues.includes(v)))
    void run(`venue.${venue}`, { path: 'crypto.perp.venues', value: next, previous: perp.venues, label: venuesText.title, valueText: next.map((v) => VENUE_LABEL[v] ?? v).join('、') })
  }
  const commitSymbols = () => {
    const next = parseList(symbols)
    if (symbolError || next.join(',') === parseList(perp.symbolsText).join(',')) return
    void run('symbols', { path: 'crypto.perp.symbols', value: next, previous: parseList(perp.symbolsText), label: symbolsText.title, valueText: next.join('、') })
  }

  // v9 L13-C：后台采集默认跟随功能模块开关，这两行单独指定“模块关着也采”。
  const collectRow = (section: 'crypto' | 'polymarket') => {
    const path = `${section}.collect`
    const text = settingText(path)
    const current = config[section].collect ?? ''
    return {
      title: text.title, description: <Desc text={text.desc} more={text.more} />, checked: current === 'on', busy: busy === path,
      onChange: (next: boolean) => { void run(path, { path, value: next ? 'on' : '', previous: current, label: text.title, valueText: next ? '开启' : '跟随模块' }) },
    }
  }

  return (
    <SettingGroup title={title} id="crypto-perp">
      <SettingRow settingKey="crypto.primary" title={primaryText.title} description={<Desc text={primaryText.desc} more={primaryText.more} />}
        control={<Segmented aria-label={primaryText.title} value={primary} options={PRIMARY_OPTIONS} disabled={busy === 'primary'}
          onChange={(v) => { void run('primary', { path: 'crypto.primary', value: v, previous: primary, label: primaryText.title, valueText: PRIMARY_OPTIONS.find((o) => o.value === v)?.label }) }} />} />
      {collect && <SwitchRow settingKey="crypto.collect" {...collectRow('crypto')} />}
      {collect && <SwitchRow settingKey="polymarket.collect" {...collectRow('polymarket')} />}
      <SwitchRow settingKey="crypto.perp.enabled" title={perpText.title} description={<Desc text={perpText.desc} more={perpText.more} />} checked={perp.enabled} busy={busy === 'perp'}
        onChange={togglePerp}>
        {perp.enabled && <a className="text-xs text-[var(--accent)] no-underline hover:underline" href="#/crypto">去加密行情看永续指标 →</a>}
      </SwitchRow>
      {perp.enabled && <>
        <SettingRow settingKey="crypto.perp.venues" title={venuesText.title} description={<Desc text={venuesText.desc} more={venuesText.more} />}>
          <div className="setting-sublist">
            {PERP_VENUES.map((venue) => {
              const on = perp.venues.includes(venue)
              return <SwitchRow key={venue} title={VENUE_LABEL[venue] ?? venue} description={venue === 'binance' ? '境内通常需要海外出站代理' : undefined}
                checked={on} busy={busy.startsWith('venue.')} disabled={on && perp.venues.length === 1}
                badge={on && perp.venues.length === 1 ? '至少保留一个' : undefined} onChange={(next) => toggleVenue(venue, next)} />
            })}
          </div>
        </SettingRow>
        <SettingRow settingKey="crypto.perp.symbols" title={symbolsText.title} description={symbolError || <Desc text={symbolsText.desc} more={`${symbolsText.more ?? ''}改完按回车或点别处保存。`} />} htmlFor="perp-symbols"
          control={<input id="perp-symbols" className="setting-input mono w-64" value={symbols} aria-invalid={symbolError ? true : undefined} disabled={busy === 'symbols'}
            onChange={(e) => setSymbols(e.target.value)} onBlur={commitSymbols} onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); commitSymbols() } }} />} />
      </>}
    </SettingGroup>
  )
}
