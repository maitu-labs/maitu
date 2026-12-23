// 插件与插件源。
import type { NotifyField } from './notify.ts'

export type PluginSource = {
  id: string
  name: string
  url: string
  builtin: boolean
  updatedAt?: string
  /** 第三方源固定的 minisign 公钥（不是机密）。 */
  pubkey?: string
  /** 验签公钥的 keyID（官方源为内置公钥）。 */
  keyId?: string
  /** 当前缓存的索引是否经过验签。 */
  signed?: boolean
  serial?: number
}

/** 插件来源的签名状态：官方源 / 第三方固定公钥 / 未签名 / 本机目录。 */
export type PluginSignature = 'official' | 'pinned' | 'unsigned' | 'local'

export type PluginVersionOption = { version: string; releasedAt?: string; compatible: boolean; reason?: string }

export type PluginInfo = {
  id: string
  name: string
  kind: string
  kindLabel: string
  version: string
  latestVersion?: string
  updateAvailable?: boolean
  label: string
  description?: string
  author?: string
  category?: string
  uiModule?: string
  icon?: string
  tags?: string[]
  recommended?: boolean
  runtime?: string
  sourceId?: string
  sourceName?: string
  installed: boolean
  builtin?: boolean
  enabled: boolean
  state: string
  editable: boolean
  testable: boolean
  uninstallable?: boolean
  metrics?: { id: string; name?: string; unit?: string }[]
  capabilities?: string[]
  config?: NotifyField[]
  values?: Record<string, string>
  process?: { running: boolean; disabled: boolean; pid?: number; starts: number; lastError?: string; lastErrorAt?: string; stderr: string[]; command: string[]; dir: string }
  signature?: PluginSignature
  previousVersion?: string
  /** 上一个版本比当前版本新（刚回滚过）：卡片只给“升级”，没有可升级版本时写“切回”。 */
  previousNewer?: boolean
  versions?: PluginVersionOption[]
  incompatible?: string
  lastError?: string
  /** 插件还不能工作、要先填设置时的白话说明（例如同花顺没填 Key）；有它时 state 为“待填写设置”。 */
  setup?: string
}

export type PluginsCatalogResp = {
  items: PluginInfo[]
  sources: PluginSource[]
  modules: Record<string, boolean>
}
