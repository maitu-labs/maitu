import { useCallback, useEffect, useState } from 'react'
import { Copy, KeyRound, ShieldAlert, Trash2 } from 'lucide-react'
import { api } from '../api'
import {
  MCP_EXPIRY_OPTIONS,
  MCP_TOKEN_STATE_TEXT,
  mcpTokenState,
  remoteClaudeCodeCommand,
  remoteMCPServersJSON,
  remoteMCPURL,
  remoteURLAccepted,
  validateIssueForm,
  type MCPToken,
} from '../mcpRemote'
import { useConfirm, useToast } from '../ui/Feedback'

const fmtTime = (iso: string) => (iso ? iso.replace('T', ' ').replace(/(:\d{2})(\.\d+)?Z$/, '$1 UTC') : '—')

// WP-13：远程只读 MCP。签发 Bearer 令牌（需再输口令，只显示一次）、吊销，以及 mt mcp -remote 的复制模板。
export default function MCPRemoteAccess({ copy }: { copy: (text: string, label: string) => void }) {
  const [tokens, setTokens] = useState<MCPToken[] | null>(null)
  const [endpoint, setEndpoint] = useState('/api/mcp')
  const [loadError, setLoadError] = useState('')
  const [name, setName] = useState('')
  const [days, setDays] = useState(90)
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [formError, setFormError] = useState('')
  const [issued, setIssued] = useState<{ name: string; token: string } | null>(null)
  const toast = useToast()
  const confirm = useConfirm()

  const load = useCallback(() => {
    api.mcpTokens().then(
      (r) => {
        setTokens(r.tokens)
        setEndpoint(r.endpoint || '/api/mcp')
        setLoadError('')
      },
      (e: Error) => setLoadError(e.message || '令牌列表加载失败'),
    )
  }, [])
  useEffect(load, [load])

  const issue = async () => {
    const err = validateIssueForm(name, password)
    setFormError(err)
    if (err) return
    setBusy(true)
    try {
      const r = await api.issueMCPToken(name.trim(), days, password)
      setIssued({ name: r.info.name, token: r.token })
      setName('')
      setPassword('')
      load()
    } catch (e) {
      setFormError((e as Error).message || '签发失败')
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (t: MCPToken) => {
    const ok = await confirm({
      title: '吊销远程 MCP 令牌',
      message: `吊销「${t.name}」后，使用它的客户端会立即收到 401，无法恢复。确认吊销？`,
      confirmText: '确认吊销',
      danger: true,
    })
    if (!ok) return
    try {
      await api.revokeMCPToken(t.id)
      toast.success(`已吊销「${t.name}」`)
      load()
    } catch (e) {
      toast.error((e as Error).message || '吊销失败')
    }
  }

  const url = remoteMCPURL(window.location.origin, endpoint)
  const urlOK = remoteURLAccepted(url)
  const command = remoteClaudeCodeCommand(url)
  const json = remoteMCPServersJSON(url)
  const now = new Date()

  return (
    <div className="flex flex-col gap-3 border-t border-[var(--line)] pt-3" id="mcp-remote">
      <div className="flex items-center gap-2">
        <KeyRound className="h-4 w-4 text-[var(--accent)]" />
        <strong className="text-sm">远程模式（另一台电脑通过 HTTPS 访问本服务）</strong>
      </div>
      <p className="muted m-0 text-xs">
        在另一台电脑上运行 <code>mt mcp -remote</code>，用 Bearer 令牌访问本服务的 <code>{endpoint}</code>。远程模式不打开那台电脑上的任何数据库。
        每个令牌最多 2 个并发请求、每分钟 30 次工具调用，每次调用都会写审计日志。
      </p>
      <p className="m-0 flex items-start gap-1.5 text-xs text-[var(--warn)]">
        <ShieldAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
        <span>
          <code>get_portfolio_and_sim</code> 和 <code>search_research_notes</code> 会返回你的持仓、模拟盘与研究笔记等私人数据。只把令牌交给你信任的客户端，不用时请吊销。
        </span>
      </p>

      {issued && (
        <div className="flex flex-col gap-1.5 rounded border border-[var(--accent)] p-3 text-xs" role="status">
          <strong>令牌「{issued.name}」已签发：只显示这一次，关闭后无法再次查看</strong>
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 break-all rounded bg-[var(--bg-subtle)] p-2">{issued.token}</code>
            <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => copy(issued.token, '令牌')}>
              <Copy className="h-3.5 w-3.5" />
              复制
            </button>
          </div>
          <span className="muted">
            把它保存到另一台电脑上的令牌文件（只含这一行，建议权限 600），或填入客户端配置的 <code>MT_MCP_TOKEN</code> 环境变量。
          </span>
          <button type="button" className="btn h-7 self-start px-2.5 text-xs" onClick={() => setIssued(null)}>
            已经记下，关闭
          </button>
        </div>
      )}

      <form
        className="flex flex-wrap items-end gap-3 text-xs"
        onSubmit={(e) => {
          e.preventDefault()
          void issue()
        }}
      >
        <label className="flex flex-col gap-1 text-[var(--ink-2)]">
          <span>令牌名称</span>
          <input className="input h-8 w-44" value={name} maxLength={40} disabled={busy} placeholder="如：办公室笔记本" onChange={(e) => setName(e.target.value)} />
        </label>
        <label className="flex flex-col gap-1 text-[var(--ink-2)]">
          <span>有效期</span>
          <select className="input h-8 w-28" value={days} disabled={busy} onChange={(e) => setDays(Number(e.target.value))}>
            {MCP_EXPIRY_OPTIONS.map((o) => (
              <option key={o.days} value={o.days}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
        <label className="flex flex-col gap-1 text-[var(--ink-2)]">
          <span>重新输入管理员口令</span>
          <input type="password" autoComplete="current-password" className="input h-8 w-44" value={password} disabled={busy} onChange={(e) => setPassword(e.target.value)} />
        </label>
        <button type="submit" className="btn btn-primary h-8" disabled={busy || !name.trim() || !password}>
          <KeyRound className="h-3.5 w-3.5" />
          {busy ? '签发中…' : '签发只读令牌'}
        </button>
        {formError && (
          <span className="bad-text basis-full" role="alert">
            {formError}
          </span>
        )}
      </form>

      {loadError && (
        <p className="bad-text m-0 text-xs" role="alert">
          {loadError}
        </p>
      )}
      {tokens && tokens.length > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="text-left text-[var(--ink-3)]">
                <th className="py-[calc(var(--density-row)/10.5)] pr-3 font-normal">名称</th>
                <th className="py-[calc(var(--density-row)/10.5)] pr-3 font-normal">状态</th>
                <th className="py-[calc(var(--density-row)/10.5)] pr-3 font-normal">签发</th>
                <th className="py-[calc(var(--density-row)/10.5)] pr-3 font-normal">过期</th>
                <th className="py-[calc(var(--density-row)/10.5)] pr-3 font-normal">最近使用</th>
                <th className="py-[calc(var(--density-row)/10.5)] font-normal" />
              </tr>
            </thead>
            <tbody>
              {tokens.map((t) => {
                const state = mcpTokenState(t, now)
                return (
                  <tr key={t.id} className="border-t border-[var(--line)]">
                    <td className="py-[calc(var(--density-row)/7)] pr-3">{t.name}</td>
                    <td className={`py-[calc(var(--density-row)/7)] pr-3 ${state === 'active' ? '' : 'muted'}`}>{MCP_TOKEN_STATE_TEXT[state]}</td>
                    <td className="py-[calc(var(--density-row)/7)] pr-3 tabular-nums">{fmtTime(t.createdAt)}</td>
                    <td className="py-[calc(var(--density-row)/7)] pr-3 tabular-nums">{t.expiresAt ? fmtTime(t.expiresAt) : '永不过期'}</td>
                    <td className="py-[calc(var(--density-row)/7)] pr-3 tabular-nums">{fmtTime(t.lastUsedAt)}</td>
                    <td className="py-[calc(var(--density-row)/7)] text-right">
                      {state === 'active' && (
                        <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={() => void revoke(t)}>
                          <Trash2 className="h-3.5 w-3.5" />
                          吊销
                        </button>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {tokens && tokens.length === 0 && <p className="muted m-0 text-xs">还没有签发过远程令牌。</p>}

      {!urlOK && (
        <p className="m-0 text-xs text-[var(--warn)]">
          当前页面地址不是 HTTPS：<code>mt mcp -remote</code> 只接受 https，或回环地址上的 http。请先配置 HTTPS 反向代理，或在另一台电脑上用 SSH 隧道把端口转发到本机回环地址，再把模板里的地址改成 <code>http://127.0.0.1:端口/api/mcp</code>。
        </p>
      )}
      <div className="flex flex-col gap-1">
        <div className="flex items-center gap-2">
          <span className="text-xs text-[var(--ink-2)]">Claude Code（远程模式，令牌放文件里）</span>
          <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => copy(command, ' 远程模式命令')}>
            <Copy className="h-3.5 w-3.5" />
            复制
          </button>
        </div>
        <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-all rounded bg-[var(--bg-subtle)] p-2 text-xs">{command}</pre>
      </div>
      <div className="flex flex-col gap-1">
        <div className="flex items-center gap-2">
          <span className="text-xs text-[var(--ink-2)]">Antigravity / Cursor / Claude Desktop（远程模式，令牌走环境变量）</span>
          <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => copy(json, ' 远程模式 mcpServers 配置')}>
            <Copy className="h-3.5 w-3.5" />
            复制
          </button>
        </div>
        <pre className="m-0 overflow-x-auto rounded bg-[var(--bg-subtle)] p-2 text-xs">{json}</pre>
      </div>
      <p className="muted m-0 text-xs">模板里的 <code>mt</code> 指另一台电脑上的 mt 可执行文件，令牌用占位符表示，请替换成签发时保存的令牌或令牌文件路径。</p>
    </div>
  )
}
