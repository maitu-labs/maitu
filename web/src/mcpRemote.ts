// WP-13 远程只读 MCP：令牌状态与「一键复制」远程模式模板。
// 模板中的令牌一律用占位符，真实令牌只在签发成功时显示一次，绝不写进模板。
// 本文件保持零依赖、无 JSX，便于 Node 原生测试直接加载。

export type MCPToken = {
  id: number
  name: string
  scope: string
  createdAt: string
  expiresAt: string
  lastUsedAt: string
  revoked: boolean
}

export type MCPTokenList = { tokens: MCPToken[]; endpoint: string }
export type MCPTokenIssued = { token: string; info: MCPToken }

export const MCP_REMOTE_SERVER_NAME = 'maitu-remote'
export const MCP_TOKEN_FILE_PLACEHOLDER = '<令牌文件路径>'
export const MCP_TOKEN_PLACEHOLDER = '<在此粘贴令牌>'
export const MCP_LOCAL_BINARY = 'mt'

export const MCP_EXPIRY_OPTIONS: { days: number; label: string }[] = [
  { days: 30, label: '30 天' },
  { days: 90, label: '90 天' },
  { days: 365, label: '1 年' },
  { days: 0, label: '永不过期' },
]

/** 远端 /api/mcp 地址：取当前页面的 origin（经反向代理时即对外地址）。 */
export function remoteMCPURL(origin: string, endpoint = '/api/mcp'): string {
  return `${String(origin || '').replace(/\/+$/, '')}${endpoint}`
}

/** 远程地址是否会被 mt mcp -remote 接受：https，或回环地址上的 http（如 SSH 隧道）。 */
export function remoteURLAccepted(url: string): boolean {
  let u: URL
  try {
    u = new URL(url)
  } catch {
    return false
  }
  if (u.protocol === 'https:') return true
  if (u.protocol !== 'http:') return false
  const host = u.hostname.replace(/^\[|\]$/g, '').toLowerCase()
  return host === 'localhost' || host === '::1' || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host)
}

const shellQuote = (value: string) => (/^[A-Za-z0-9_./:\-]+$/.test(value) ? value : `"${value.replace(/"/g, '\\"')}"`)

/** Claude Code 一行添加命令（本机 mt，令牌放文件里）。 */
export function remoteClaudeCodeCommand(url: string): string {
  return ['claude', 'mcp', 'add', MCP_REMOTE_SERVER_NAME, '--', MCP_LOCAL_BINARY, 'mcp', '-remote', url, '-token-file', MCP_TOKEN_FILE_PLACEHOLDER]
    .map(shellQuote)
    .join(' ')
}

/** mcpServers JSON（Antigravity / Cursor / Claude Desktop），令牌经环境变量 MT_MCP_TOKEN 传入。 */
export function remoteMCPServersJSON(url: string): string {
  return JSON.stringify(
    {
      mcpServers: {
        [MCP_REMOTE_SERVER_NAME]: {
          command: MCP_LOCAL_BINARY,
          args: ['mcp', '-remote', url],
          env: { MT_MCP_TOKEN: MCP_TOKEN_PLACEHOLDER },
        },
      },
    },
    null,
    2,
  )
}

export type MCPTokenState = 'active' | 'revoked' | 'expired'

export function mcpTokenState(t: Pick<MCPToken, 'revoked' | 'expiresAt'>, now: Date = new Date()): MCPTokenState {
  if (t.revoked) return 'revoked'
  if (t.expiresAt) {
    const exp = Date.parse(t.expiresAt)
    if (!Number.isFinite(exp) || exp <= now.getTime()) return 'expired'
  }
  return 'active'
}

export const MCP_TOKEN_STATE_TEXT: Record<MCPTokenState, string> = { active: '有效', revoked: '已吊销', expired: '已过期' }

/** 签发表单校验：返回错误文案，通过时返回空串。 */
export function validateIssueForm(name: string, password: string): string {
  const trimmed = name.trim()
  if (!trimmed) return '请填写令牌名称（如：办公室笔记本）'
  if ([...trimmed].length > 40) return '名称不超过 40 个字符'
  if (!password) return '请重新输入管理员口令'
  return ''
}
