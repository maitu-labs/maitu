import { setCryptoPalette, setUSStockPalette, useCryptoPalette, useUSStockPalette } from '../marketPalette'
import { useUSMarket } from '../hooks/useUSMarket'
import { setDensity, useDensity } from '../density'
import { DENSITIES, DENSITY_LABEL, type Density } from '../densityMode'
import { useTheme } from '../theme'
import { THEME_PREFERENCE_LABEL, THEME_PREFERENCES, type ThemePreference } from '../themeMode'
import { Segmented } from '../ui/Segmented'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow, SwitchRow } from '../ui/SettingRow'
import { settingText } from './settingsIndex'
import { useInstant } from './useInstant'
import { RiskMapSettings } from './RiskMapSettings'
import { Desc, InfoTip } from './SettingInfo'

/** 通用：界面偏好只存在本浏览器，改了立即生效，提示里可以撤销。 */
export function GeneralSettings() {
  const density = useDensity()
  const { preference, setPreference } = useTheme()
  const cryptoPalette = useCryptoPalette()
  const usPalette = useUSStockPalette()
  const { installed: usInstalled } = useUSMarket()
  const instant = useInstant()
  const densityText = settingText('ui.density')
  const themeText = settingText('ui.theme')
  const paletteText = settingText('ui.cryptoPalette')
  const usPaletteText = settingText('ui.usStockPalette')

  const changeDensity = (next: Density) => {
    const previous = density
    void instant({ label: '界面密度', value: next, previous, valueText: DENSITY_LABEL[next], apply: async (v) => setDensity(v) })
  }
  const changeTheme = (next: ThemePreference) => {
    const previous = preference
    void instant({ label: '主题', value: next, previous, valueText: THEME_PREFERENCE_LABEL[next], apply: async (v) => setPreference(v) })
  }

  return (
    <>
    <SettingGroup title={<span className="inline-flex items-center">界面<InfoTip text="只保存在这个浏览器，换一台电脑或浏览器要重新设置。" /></span>}>
      <SettingRow settingKey="ui.theme" title={themeText.title} description={<Desc text={themeText.desc} more={themeText.more} />}
        control={<Segmented aria-label={themeText.title} value={preference} onChange={changeTheme}
          options={THEME_PREFERENCES.map((p) => ({ value: p, label: THEME_PREFERENCE_LABEL[p] }))} />} />
      <SettingRow settingKey="ui.density" title={densityText.title} description={<Desc text={densityText.desc} more={densityText.more} />}
        control={<Segmented aria-label={densityText.title} value={density} onChange={changeDensity}
          options={DENSITIES.map((d) => ({ value: d, label: DENSITY_LABEL[d] }))} />} />
      <SwitchRow settingKey="ui.cryptoPalette" title={paletteText.title} description={<Desc text={paletteText.desc} more={paletteText.more} />} checked={cryptoPalette === 'cn'}
        onChange={(next) => { void instant({ label: paletteText.title, value: next, previous: cryptoPalette === 'cn', apply: async (v) => setCryptoPalette(v ? 'cn' : 'us') }) }} />
      {/* 方案 U2：只有装了美股插件才出现美股配色开关 */}
      {usInstalled && <SwitchRow settingKey="ui.usStockPalette" title={usPaletteText.title} description={<Desc text={usPaletteText.desc} more={usPaletteText.more} />} checked={usPalette === 'cn'}
        onChange={(next) => { void instant({ label: usPaletteText.title, value: next, previous: usPalette === 'cn', apply: async (v) => setUSStockPalette(v ? 'cn' : 'us') }) }} />}
    </SettingGroup>
    <RiskMapSettings />
    </>
  )
}
