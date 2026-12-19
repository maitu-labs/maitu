// P9-B2：「插件与模块」页与新手引导共用的功能模块清单（单一事实来源）。
// 需能被 node --test 直接导入：只用可擦除的类型语法。

export type ModuleDef = {
  key: string
  label: string // 插件与模块页卡片标题
  guideLabel: string // 新手引导里的标题
  badge: string
  desc: string
  guideDesc: string
  kind: 'sidebar' | 'card' // sidebar：控制侧栏/子导航页面；card：控制首页卡片
  /** 必须与后端 store.DefaultUIModules 一致（以后端为准，Go 测试会逐键核对）。 */
  defaultOn: boolean
  pluginHint?: string
}

export const MODULE_DEFS: ModuleDef[] = [
  { key: 'backtest', label: '策略库与回测', guideLabel: '策略库与回测验证', badge: '进阶投研', kind: 'sidebar', defaultOn: true,
    desc: '策略库、一句话建策略与体检：在历史牛熊里验证策略的净值、回撤与交易次数。', guideDesc: '对比内置策略、你的策略与基准的历史收益和回撤' },
  { key: 'portfolio', label: '组合与定投', guideLabel: '基金/ETF 组合与定投', badge: '进阶投研', kind: 'sidebar', defaultOn: false,
    desc: '创建多只股票/ETF/场外基金组合，模拟定期再平衡与月度定投回报，并查看事件日历。', guideDesc: '跟踪多资产组合净值、再平衡与每月定投回报' },
  { key: 'sim', label: '模拟交易', guideLabel: 'A 股模拟交易', badge: '进阶投研', kind: 'sidebar', defaultOn: false,
    desc: '用虚拟本金演练按温度计仓位调仓，记录每一笔模拟交割单。', guideDesc: '零成本体验按温度计信号调仓与委托记录' },
  { key: 'notes', label: '研究笔记', guideLabel: '投研复盘笔记', badge: '进阶投研', kind: 'sidebar', defaultOn: false,
    desc: '为个股、基金或市场大盘撰写 Markdown 复盘笔记。', guideDesc: '随手记录每次操作理由与复盘心得' },
  { key: 'crypto', label: '加密行情', guideLabel: '7×24 加密行情', badge: '全球扩展', kind: 'sidebar', defaultOn: false,
    desc: '7×24 小时跟踪 BTC / ETH 实时报价与本地多周期 K 线。', guideDesc: '比特币 / 以太坊实时价格与本地多周期 K 线（内置币安、OKX 公共行情）',
    pluginHint: '内置币安、OKX 公共行情，不需要安装插件' },
  { key: 'predict', label: 'Polymarket 预测市场', guideLabel: 'Polymarket 预测市场', badge: '全球扩展', kind: 'sidebar', defaultOn: false,
    desc: '全球二元预测事件跟踪、盘口深度采集、套利监控与模拟盘。', guideDesc: '二元事件概率、盘口深度与套利监控（内置 Polymarket 公共行情）',
    pluginHint: '内置 Polymarket 公共行情，开启后在页面里一键启用' },
  { key: 'tdxUnusual', label: '盘中异动卡片', guideLabel: '首页盘中异动卡片', badge: '首页卡片', kind: 'card', defaultOn: true,
    desc: '首页显示通达信盘中异动（白话描述，自选与持仓在前，交易时段每 20 秒刷新）。', guideDesc: '首页显示通达信盘中异动（白话描述，自选与持仓在前）' },
  { key: 'tdxTopBoard', label: '涨跌排行卡片', guideLabel: '首页涨跌排行卡片', badge: '首页卡片', kind: 'card', defaultOn: true,
    desc: '首页显示通达信涨幅、跌幅、量比、换手排行（前 8 名）。', guideDesc: '首页显示通达信涨幅、跌幅、量比、换手排行' },
]

/** 前端默认模块开关（后端尚未返回时使用）。 */
export function defaultModules(): Record<string, boolean> {
  return Object.fromEntries(MODULE_DEFS.map((def) => [def.key, def.defaultOn]))
}

/** 把后端返回的模块开关与默认值合并：缺失的已知键取默认值，未知键原样保留。 */
export function withModuleDefaults(saved: Record<string, boolean> | null | undefined): Record<string, boolean> {
  return { ...defaultModules(), ...(saved ?? {}) }
}

/** 极简模式：关闭全部已知模块，保留清单之外（例如更新版本新增）的模块键不被抹除。 */
export function minimalModules(current: Record<string, boolean>): Record<string, boolean> {
  return { ...current, ...Object.fromEntries(MODULE_DEFS.map((def) => [def.key, false])) }
}

// WP-21：场景工作模式预设。本质是一次性批量设置上面这些模块开关（走现有 PUT /api/modules），
// 不安装、不启用任何插件；应用后仍可逐项调整或撤销。「今日市场」「选股与看盘」「AI 副驾」「数据同步」等常驻页面不受影响。

export type ModulePreset = {
  key: string
  label: string
  desc: string
  /** 对 MODULE_DEFS 里每个模块键都给出明确开关：PUT /api/modules 是逐键合并，要关闭的键必须显式写 false。 */
  modules: Record<string, boolean>
}

export const MODULE_PRESETS: ModulePreset[] = [
  {
    key: 'ashare',
    label: 'A 股择时与选股',
    desc: '温度计择时 + 选股看盘：保留策略库（含参数网格）、模拟交易、研究笔记和首页盘中卡片，隐藏组合定投与加密/预测模块。',
    modules: { backtest: true, portfolio: false, sim: true, notes: true, crypto: false, predict: false, tdxUnusual: true, tdxTopBoard: true },
  },
  {
    key: 'quant',
    label: '全市场量化',
    desc: '全市场多因子与组合研究：开启策略库与回测、组合与定投（组合优化与归因）、模拟交易跟单和研究笔记，隐藏首页盘中卡片与加密/预测模块。',
    modules: { backtest: true, portfolio: true, sim: true, notes: true, crypto: false, predict: false, tdxUnusual: false, tdxTopBoard: false },
  },
  {
    key: 'global',
    label: '加密与预测市场',
    desc: '7×24 加密行情与 Polymarket 预测市场：开启两者并保留研究笔记，隐藏 A 股回测、组合、模拟交易与首页盘中卡片。',
    modules: { backtest: false, portfolio: false, sim: false, notes: true, crypto: true, predict: true, tdxUnusual: false, tdxTopBoard: false },
  },
]

/** 应用预设：在生效值（含前端默认）之上覆盖全部已知模块键，清单之外的键原样保留；不修改入参。 */
export function applyModulePreset(current: Record<string, boolean> | null | undefined, preset: ModulePreset): Record<string, boolean> {
  return { ...withModuleDefaults(current), ...Object.fromEntries(MODULE_DEFS.map((def) => [def.key, preset.modules[def.key] === true])) }
}

export type ModulePresetDiff = {
  turnOn: ModuleDef[]
  turnOff: ModuleDef[]
  unchanged: ModuleDef[]
}

/** 应用预设前的变更预览。按生效值比较（与「插件与模块」页显示的勾选状态一致），而不是后端原始返回。 */
export function modulePresetDiff(current: Record<string, boolean> | null | undefined, preset: ModulePreset): ModulePresetDiff {
  const effective = withModuleDefaults(current)
  const diff: ModulePresetDiff = { turnOn: [], turnOff: [], unchanged: [] }
  for (const def of MODULE_DEFS) {
    const before = effective[def.key] === true
    const after = preset.modules[def.key] === true
    if (before === after) diff.unchanged.push(def)
    else if (after) diff.turnOn.push(def)
    else diff.turnOff.push(def)
  }
  return diff
}

/** 两组开关在已知模块键上的生效值是否完全相同（清单之外的键不参与比较）。 */
export function sameModuleSwitches(a: Record<string, boolean> | null | undefined, b: Record<string, boolean> | null | undefined): boolean {
  const left = withModuleDefaults(a)
  const right = withModuleDefaults(b)
  return MODULE_DEFS.every((def) => (left[def.key] === true) === (right[def.key] === true))
}

/** 当前生效开关与哪个预设完全一致（只比较已知模块键）；都不一致时返回 null。 */
export function matchModulePreset(current: Record<string, boolean> | null | undefined): ModulePreset | null {
  return MODULE_PRESETS.find((preset) => sameModuleSwitches(current, preset.modules)) ?? null
}

/** 将要开启的模块里需要配合插件使用的提示（预设本身不安装插件）。 */
export function modulePresetPluginHints(diff: ModulePresetDiff): string[] {
  return diff.turnOn.flatMap((def) => (def.pluginHint ? [`${def.label}：${def.pluginHint}`] : []))
}
