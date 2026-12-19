import { useEffect, useState } from 'react'
import { api, type FreshnessSettings } from './api'
import { settingText } from './settings/settingsIndex'
import { useInstant } from './settings/useInstant'
import { Segmented } from './ui/Segmented'
import { SettingRow, SwitchRow } from './ui/SettingRow'
import { ErrorState, LoadingState } from './ui/StateViews'
import { Desc } from './settings/SettingInfo'

type BoolKey = 'prewarmIndices' | 'weeklyFundamentals' | 'firstBackfill'
const ROWS: BoolKey[] = ['prewarmIndices', 'weeklyFundamentals', 'firstBackfill']
const MODE_TEXT: Record<FreshnessSettings['fullStocksMode'], string> = { delayed: '盘后自动', manual: '仅手动' }

/**
 * 数据维护开关（系统设置 · 数据与同步，也挂在数据健康页底部）：收盘预热、周末财报检查、首次回填、全市场同步模式。
 * v4 P7：开关改了立即生效，提示里 5 秒内可撤销。
 */
export function DataMaintenance({ onChanged }: { onChanged?: () => void } = {}) {
  const [settings, setSettings] = useState<FreshnessSettings | null>(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const instant = useInstant()

  useEffect(() => {
    let stale = false
    api.dataFreshness().then((report) => { if (!stale) setSettings(report.settings) }, (e) => { if (!stale) setError(e instanceof Error ? e.message : String(e)) })
    return () => { stale = true }
  }, [])

  if (!settings) return error ? <ErrorState error={error} className="m-0" /> : <LoadingState inline label="正在读取维护设置…" className="px-3 py-3" />

  const change = async <K extends keyof FreshnessSettings>(key: K, next: FreshnessSettings[K], label: string, valueText?: string) => {
    const previous = settings[key]
    setSettings({ ...settings, [key]: next })
    setBusy(key)
    const ok = await instant({
      label, value: next, previous, valueText,
      apply: async (v) => { setSettings(await api.saveFreshnessSettings({ [key]: v } as Partial<FreshnessSettings>)); onChanged?.() },
    })
    setBusy('')
    if (!ok) setSettings((s) => (s ? { ...s, [key]: previous } : s))
  }
  const mode = settingText('maint.fullStocksMode')

  return (
    <div>
      {ROWS.map((key) => {
        const text = settingText(`maint.${key}`)
        return <SwitchRow key={key} settingKey={`maint.${key}`} title={text.title} description={<Desc text={text.desc} more={text.more} />} checked={settings[key]} busy={busy === key}
          onChange={(next) => { void change(key, next, text.title) }} />
      })}
      <SettingRow settingKey="maint.fullStocksMode" title={mode.title} description={<Desc text={mode.desc} more={mode.more} />}
        control={<Segmented aria-label={mode.title} value={settings.fullStocksMode} disabled={busy === 'fullStocksMode'}
          options={[{ value: 'delayed', label: MODE_TEXT.delayed }, { value: 'manual', label: MODE_TEXT.manual }]}
          onChange={(v) => { void change('fullStocksMode', v, mode.title, `“${MODE_TEXT[v]}”`) }} />} />
    </div>
  )
}
