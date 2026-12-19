// 插件来源签名状态与版本选择的展示规则（插件页用；纯函数，便于测试）。

export type PluginSignature = 'official' | 'pinned' | 'unsigned' | 'local'
export type VersionOption = { version: string; releasedAt?: string; compatible: boolean; reason?: string }

type Badge = { text: string; cls: string; title: string }

const SIGNATURE_BADGE: Record<PluginSignature, Badge> = {
  official: { text: '官方签名', cls: 'tag-ok', title: '来自官方插件源，索引已用主程序内置的公钥验签' },
  pinned: { text: '已验签', cls: 'tag-ok', title: '来自第三方插件源，索引已用添加该源时固定的公钥验签' },
  unsigned: { text: '未签名', cls: 'tag-warn', title: '插件源没有签名，无法确认安装包没有被篡改；安装时需要再次确认' },
  local: { text: '本机目录', cls: 'tag-muted', title: '来自本机目录（命令行登记或配置文件），没有签名' },
}

export function signatureBadge(sig?: string): Badge | null {
  return sig && sig in SIGNATURE_BADGE ? SIGNATURE_BADGE[sig as PluginSignature] : null
}

/** 未签名或本机目录的插件，安装前必须勾选“仍要安装未签名插件”。 */
export function needsUnsignedConfirm(sig?: string): boolean {
  return sig === 'unsigned' || sig === 'local'
}

/** 安装对话框默认选中的版本：最新的可安装版本；没有版本列表时为空（由服务端选最新）。 */
export function defaultVersion(versions: VersionOption[] | undefined, latest?: string): string {
  if (latest && versions?.some((v) => v.version === latest && v.compatible)) return latest
  return versions?.find((v) => v.compatible)?.version ?? ''
}

/** 版本下拉里一项的文字：当前版本、装不了的原因都写清楚。 */
export function versionLabel(v: VersionOption, current?: string): string {
  const parts = [`v${v.version}`]
  if (current && v.version === current) parts.push('（当前版本）')
  if (!v.compatible && v.reason) parts.push(`：${v.reason}`)
  return parts.join('')
}

/** 插件源的签名说明（插件源管理列表里显示）。 */
export function sourceTrustText(s: { builtin: boolean; signed?: boolean; pubkey?: string; keyId?: string; serial?: number; updatedAt?: string }): { text: string; cls: string } {
  if (s.builtin) {
    if (!s.updatedAt) return { text: '还没同步：点“同步更新”拉取并验签', cls: 'tag-muted' }
    return { text: `已验签${s.keyId ? `（公钥 ${s.keyId}）` : ''}${s.serial ? ` · 索引 #${s.serial}` : ''}`, cls: 'tag-ok' }
  }
  if (s.pubkey) {
    return s.signed
      ? { text: `已固定公钥 ${s.keyId ?? ''}，验签通过${s.serial ? ` · 索引 #${s.serial}` : ''}`, cls: 'tag-ok' }
      : { text: `已固定公钥 ${s.keyId ?? ''}，等待验签`, cls: 'tag-warn' }
  }
  return { text: '未签名：安装其中的插件需要再次确认', cls: 'tag-warn' }
}

export type VersionActions = {
  /** 回滚按钮：目标版本与动词（上一个版本更旧时“回滚”，更新时“切回”）；不该出现时为 null。 */
  rollback: { version: string; verb: '回滚' | '切回' } | null
  /** 升级按钮的目标版本；没有可升级版本时为 null。 */
  upgrade: string | null
}

/**
 * 已装插件卡片上的版本操作：同一个目标版本只给一个按钮。
 * 刚回滚过时上一个版本比当前新：有可升级版本就只给“升级”（不再同时出现“回滚到更新的版本”）；
 * 插件源里没有可升级版本（例如已下架、插件源连不上）时，才给“切回”，它是回到原版本的唯一入口。
 */
export function versionActions(p: { uninstallable?: boolean; previousVersion?: string; previousNewer?: boolean; updateAvailable?: boolean; latestVersion?: string }): VersionActions {
  const upgrade = p.updateAvailable && p.latestVersion ? p.latestVersion : null
  let rollback: VersionActions['rollback'] = null
  if (p.uninstallable && p.previousVersion) {
    if (!p.previousNewer) rollback = { version: p.previousVersion, verb: '回滚' }
    else if (!upgrade) rollback = { version: p.previousVersion, verb: '切回' }
  }
  return { rollback, upgrade }
}

/**
 * 已装插件卡片右上角状态标签的颜色与说明。只有确认能用（运行中 / 已就绪）才是绿色；
 * “未检查”（重启或改配置后还没用到过）是中性色，“待填写设置”是黄色，“运行异常”是红色。
 */
export function pluginStateTag(p: { enabled: boolean; state?: string; setup?: string }): { text: string; cls: string; title?: string } {
  if (!p.enabled) return { text: '已停用', cls: 'tag-muted' }
  const text = p.state || '已启用'
  if (p.setup) return { text, cls: 'tag-warn' }
  if (text === '未检查') return { text, cls: 'tag-muted', title: '插件按需启动：重启或改配置之后还没用到过，第一次用到时（例如打开首页）才检查能不能用' }
  if (text === '运行异常') return { text, cls: 'tag-bad' }
  return { text, cls: 'tag-ok' }
}

/**
 * v5 终审 P1-1：插件卡上的进程错误行。正文只写白话，原始错误串（多为 Go 的英文错误）和时间放进 L1 悬停。
 * 宿主只在插件自身出错（超时、崩溃、协议错误）时记 lastError，调用方取消不记，插件之后正常应答即清空，
 * 所以这里有值就表示“出过错、还没有恢复”。
 */
export function pluginProcessError(proc?: { lastError?: string; lastErrorAt?: string } | null): { text: string; raw: string; at?: string } | null {
  const raw = proc?.lastError?.trim()
  if (!raw) return null
  return { text: '插件最近一次调用失败，下次调用成功后自动恢复', raw, at: proc?.lastErrorAt || undefined }
}

// ---- v5 W10（方案 6.8、D1）：插件卡的“打开 …”主按钮 ----
// 插件清单里没有“入口”字段，由前端维护一个静态映射：插件名（id 里 “/” 后面那段）→ 路由；
// 其次按插件启用后点亮的模块（uiModule）映射。没有映射的插件不显示这个按钮。

type PluginEntry = { href: string; label: string }

const ENTRY_BY_NAME: Record<string, PluginEntry> = {
  'us-market': { href: '#/us', label: '打开美股看盘' },
}

const ENTRY_BY_MODULE: Record<string, PluginEntry> = {
  crypto: { href: '#/markets/crypto', label: '打开加密行情' },
  predict: { href: '#/markets/predict', label: '打开 Polymarket' },
}

type EntryInput = { id: string; name?: string; uiModule?: string; installed: boolean; enabled: boolean; setup?: string }

/** 插件名：优先 name，其次 id 里 “/” 后面那段（market_source/us-market → us-market）。 */
export function pluginShortName(p: { id: string; name?: string }): string {
  return p.name || p.id.slice(p.id.lastIndexOf('/') + 1)
}

/** 卡片主按钮：已安装、已启用、设置已填好时才给（否则点进去也是空页）。 */
export function pluginEntry(p: EntryInput): PluginEntry | null {
  if (!p.installed || !p.enabled || p.setup) return null
  return ENTRY_BY_NAME[pluginShortName(p)] ?? (p.uiModule ? ENTRY_BY_MODULE[p.uiModule] ?? null : null)
}
