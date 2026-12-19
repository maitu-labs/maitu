import { useState } from 'react'
import { MODULE_DEFS, type ModuleDef } from './moduleCatalog'
import { ModulePresetPicker } from './ModulePresetPicker'
import { useUIModules } from './hooks/useUIModules'
import { settingText } from './settings/settingsIndex'
import { Desc, InfoTip, settingDesc } from './settings/SettingInfo'
import { pageHref } from './navigationModel'
import { useUSMarket } from './hooks/useUSMarket'
import { useInstant } from './settings/useInstant'
import { useToast } from './ui/Feedback'
import { HelpTip } from './ui/HelpTip'
import { SettingGroup } from './ui/SettingGroup'
import { SettingRow, SwitchRow } from './ui/SettingRow'
import { ErrorState, LoadingState } from './ui/StateViews'

// v5 W10（D2c）：分组标题下不写说明，原说明进标题旁 ⓘ。
const KIND_GROUPS: { kind: ModuleDef['kind']; title: string; info: string }[] = [
  { kind: 'sidebar', title: '页面', info: '关掉后顶部导航与研究菜单里不再出现，后台对应的任务也停下；数据保留，随时可以再打开。' },
  { kind: 'card', title: '首页卡片', info: '只影响“今日”页上是否显示这张卡片。' },
]

/**
 * 功能模块开关（系统设置 · 功能模块，方案 7.10）：场景预设在顶部，每个模块一行“名称 + 说明 + 开关”，改了立即生效、可撤销。
 * 出厂默认关闭的模块只写一行灰字“出厂默认：关”，不再挂与当前状态矛盾的“默认关闭”标签。
 */
export function ModuleSwitches({ onChanged }: { onChanged?: () => void } = {}) {
  const { modules, error, reload, save } = useUIModules()
  const us = useUSMarket()
  const toast = useToast()
  const instant = useInstant()
  const [busyKey, setBusyKey] = useState('')

  const toggle = async (def: ModuleDef, next: boolean) => {
    setBusyKey(def.key)
    await instant({
      label: def.kind === 'card' ? `首页卡片「${def.label}」` : `功能模块「${def.label}」`,
      value: next,
      previous: !next,
      message: def.kind === 'card' ? `${next ? '已在首页显示' : '已从首页隐藏'}「${def.label}」` : `${next ? '已打开' : '已关闭'}「${def.label}」，顶部导航已同步`,
      apply: async (v) => { await save({ [def.key]: v }); onChanged?.() },
    })
    setBusyKey('')
  }

  // 场景预设一次性写入整套模块开关；失败时抛给预设组件在预览里显示原因（预设组件自带撤销）。
  const applyPreset = async (next: Record<string, boolean>) => {
    await save(next)
    toast.success('已按预设更新模块开关，顶部导航与首页卡片已同步')
    onChanged?.()
  }

  if (error && !modules) return <ErrorState title="读取功能模块设置失败" error={error} onRetry={reload} />
  if (!modules) return <LoadingState inline label="正在读取功能模块设置" />
  const preset = settingText('modules.preset')

  return (
    <div className="grid gap-[22px]" data-ux-block="module-switches" data-help-key="module-switches">
      <SettingGroup title={<span className="inline-flex items-center gap-1">按场景一键切换<HelpTip helpKey="module-switches" label="功能模块" /></span>} description={<Desc text={preset.desc} more={preset.more} />}
        actions={<button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => window.dispatchEvent(new CustomEvent('mt-open-guide'))}>打开上手清单</button>}>
        <div className="px-4 py-3" data-setting-key="modules.preset">
          <ModulePresetPicker modules={modules} onApply={applyPreset} />
        </div>
      </SettingGroup>
      {KIND_GROUPS.map((group) => (
        <SettingGroup key={group.kind} title={<span className="inline-flex items-center">{group.title}<InfoTip text={group.info} /></span>}>
          {MODULE_DEFS.filter((def) => def.kind === group.kind).map((def) => (
            <SwitchRow key={def.key} settingKey={`module.${def.key}`} title={def.label}
              description={settingDesc(`module.${def.key}`)}
              badge={def.defaultOn ? undefined : <span className="setting-factory">出厂默认：关</span>}
              checked={modules[def.key] === true} busy={busyKey === def.key} onChange={(next) => { void toggle(def, next) }} />
          ))}
          {/* v5 W10（方案 6.8）：美股不是模块开关，由美股行情插件提供；这一行说明去哪里开关，并给插件页链接。 */}
          {group.kind === 'sidebar' && (
            <SettingRow settingKey="modules.us" title={settingText('modules.us').title} description={settingDesc('modules.us')}
              badge={us.installed ? <span className="setting-factory">插件已安装</span> : undefined}
              control={<a className="btn h-8 px-3 text-xs no-underline" href={pageHref('plugins')}>去插件页</a>} />
          )}
        </SettingGroup>
      ))}
    </div>
  )
}
