// 风险地图参数（保存在服务器）：账户规模、每笔风险、止损距离（几倍 ATR）、两个目标（几倍风险）。
// 看盘页的风险地图卡、K 线图风险线与快捷下单都按它算；改了即时生效，提示里可撤销。
import { useEffect, useState } from 'react'
import { api, type RiskSettings } from '../api'
import { useUSMarket } from '../hooks/useUSMarket'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow } from '../ui/SettingRow'
import { settingText } from './settingsIndex'
import { useInstant } from './useInstant'
import { InfoTip, settingDesc } from './SettingInfo'

type Field = keyof RiskSettings

function NumberInput({ id, value, step, min, max, suffix, onCommit }: {
  id: string; value: number; step: number; min: number; max: number; suffix: string; onCommit: (v: number) => void
}) {
  const [text, setText] = useState(String(value))
  useEffect(() => { setText(String(value)) }, [value])
  const commit = () => {
    const v = Number(text)
    if (!Number.isFinite(v) || v <= 0) { setText(String(value)); return }
    const clamped = Math.min(max, Math.max(min, v))
    if (clamped !== value) onCommit(clamped)
    else setText(String(value))
  }
  return (
    <span className="inline-flex items-center gap-1">
      <input id={id} className="input h-8 w-28 text-right" inputMode="decimal" value={text} step={step} aria-label={id}
        onChange={(e) => setText(e.target.value.replace(/[^\d.]/g, ''))} onBlur={commit} onKeyDown={(e) => { if (e.key === 'Enter') commit() }} />
      <span className="text-xs text-[var(--ink-3)]">{suffix}</span>
    </span>
  )
}

export function RiskMapSettings() {
  const [settings, setSettings] = useState<RiskSettings | null>(null)
  const [error, setError] = useState('')
  const instant = useInstant()
  const { installed: usInstalled } = useUSMarket()
  useEffect(() => {
    let alive = true
    api.riskMapSettings().then((r) => { if (alive) setSettings(r.settings) }, (e: Error) => { if (alive) setError(e.message) })
    return () => { alive = false }
  }, [])
  const save = (field: Field, label: string, value: number, unit: string) => {
    if (!settings) return
    const previous = settings
    const next = { ...settings, [field]: value }
    setSettings(next)
    void instant({
      label, value: next, previous, valueText: `${value}${unit}`,
      apply: async (v) => { const r = await api.saveRiskMapSettings(v); setSettings(r.settings) },
    }).then((ok) => { if (!ok) setSettings(previous) })
  }
  const t = (key: string) => settingText(key)
  return (
    <SettingGroup title={<span className="inline-flex items-center">风险地图<InfoTip text={`保存在服务器：看盘页的风险地图、K 线图风险线与快捷下单都按这些参数算止损、目标与仓位（只做多，A 股 100 股一手向下取整${usInstalled ? '，美股 1 股起买' : ''}）。`} /></span>}>
      {error && <p className="text-xs text-[var(--bad)]" role="alert">风险地图参数读不到：{error}</p>}
      {settings && (
        <>
          <SettingRow settingKey="riskMap.account" title={t('riskMap.account').title} description={settingDesc('riskMap.account')} htmlFor="risk-account"
            control={<NumberInput id="risk-account" value={settings.account} step={10000} min={1000} max={1e10} suffix="元" onCommit={(v) => save('account', '账户规模', v, ' 元')} />} />
          {/* 方案 U3：只有装了美股插件才出现美股账户规模（美元，不和人民币账户合并） */}
          {usInstalled && (
            <SettingRow settingKey="riskMap.accountUsd" title={t('riskMap.accountUsd').title} description={settingDesc('riskMap.accountUsd')} htmlFor="risk-account-usd"
              control={<NumberInput id="risk-account-usd" value={settings.accountUsd} step={1000} min={1000} max={1e9} suffix="美元" onCommit={(v) => save('accountUsd', '美股账户规模', v, ' 美元')} />} />
          )}
          <SettingRow settingKey="riskMap.riskPct" title={t('riskMap.riskPct').title} description={settingDesc('riskMap.riskPct')} htmlFor="risk-pct"
            control={<NumberInput id="risk-pct" value={settings.riskPct} step={0.1} min={0.1} max={10} suffix="%" onCommit={(v) => save('riskPct', '每笔风险', v, '%')} />} />
          <SettingRow settingKey="riskMap.atrMult" title={t('riskMap.atrMult').title} description={settingDesc('riskMap.atrMult')} htmlFor="risk-atr"
            control={<NumberInput id="risk-atr" value={settings.atrMult} step={0.1} min={0.5} max={5} suffix="倍 ATR" onCommit={(v) => save('atrMult', '止损距离', v, ' 倍 ATR')} />} />
          <SettingRow settingKey="riskMap.targets" title={t('riskMap.targets').title} description={settingDesc('riskMap.targets')}
            control={
              <span className="inline-flex flex-wrap items-center gap-2">
                <NumberInput id="risk-t1" value={settings.target1R} step={0.5} min={0.5} max={10} suffix="R" onCommit={(v) => save('target1R', '第一目标', v, 'R')} />
                <NumberInput id="risk-t2" value={settings.target2R} step={0.5} min={0.5} max={20} suffix="R" onCommit={(v) => save('target2R', '第二目标', v, 'R')} />
              </span>
            } />
        </>
      )}
    </SettingGroup>
  )
}
