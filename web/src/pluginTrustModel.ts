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
