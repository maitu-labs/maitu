import { useCallback, useEffect, useRef, useState } from 'react'
import { Copy, PlugZap, RefreshCw, Trash2 } from 'lucide-react'
import { api, ApiError, type AICallRecord, type AIConfigResp, type AIProbeResult, type AIThinkingLevel, type AIToolsResp, type AIUsage, type AppConfig } from './api'
import { AI_EXTRA_BODY_MAX, AI_REASONING_PURPOSES, AI_THINKING_LEVELS, AI_THINKING_OFF_PURPOSES, aiCallDetail, aiEnabledBody, aiFailTitle, aiProbeBody, aiSaveBody, aiStatusText, apiKeyInputProps, callTimeText, claudeCodeCommand, hostChanged, mcpServersJSON, probeFromError, probeHeadline, readAIForm, thinkingDetail, thinkingLabel, thinkingVerdict, validateAIForm, type AIForm } from './aiSettings'
import { useConfigPatch } from './hooks/useConfigPatch'
import { settingText } from './settings/settingsIndex'
import { Desc, InfoTip } from './settings/SettingInfo'
import { useInstant } from './settings/useInstant'
import { useToast } from './ui/Feedback'
import { SettingGroup } from './ui/SettingGroup'
import { SettingRow, SwitchRow } from './ui/SettingRow'
import { Switch } from './ui/Switch'
import { ErrorState, LoadingState } from './ui/StateViews'
import MCPRemoteAccess from './MCPRemoteAccess'

/**
 * 系统设置 · AI（方案 7.10、决策 D3：只做通用 OpenAI 兼容接口，不预置厂商）。
 * 启用开关与资讯自动打标即时生效（可撤销）；接口地址、模型 id、密钥与高级参数显式保存，保存前可先测试连接。
 * 密钥只进不出：输入框永不回填掩码，已设置状态只在提示文字中展示。
 */
export default function AISettingsTab({ onSaved, onConfig, onAudit }: {
  onSaved: (resp: AIConfigResp) => void
  /** 资讯自动打标经 PATCH /api/config 即时保存后的最新配置。 */
  onConfig?: (config: AppConfig) => void
  onAudit?: () => void
}) {
  const [resp, setResp] = useState<AIConfigResp | null>(null)
  const [form, setForm] = useState<AIForm>(() => readAIForm(null))
  const [loadError, setLoadError] = useState('')
  const [busy, setBusy] = useState(false)
  const [toggling, setToggling] = useState('')
  const [testing, setTesting] = useState(false)
  const [probe, setProbe] = useState<AIProbeResult | null>(null)
  const [callsVersion, setCallsVersion] = useState(0)
  const [error, setError] = useState('')
  const toast = useToast()
  const instant = useInstant()
  // 即时开关的写入与撤销都按**当时**已保存的配置拼请求体（撤销在 5 秒后执行，期间可能又改了资讯打标或保存了模型）。
  const respRef = useRef<AIConfigResp | null>(null)
  useEffect(() => { respRef.current = resp }, [resp])

  const load = useCallback(() => {
    setLoadError('')
    api.aiConfig().then(
      (r) => { setResp(r); setForm(readAIForm(r)) },
      (e: Error) => setLoadError(e.message || 'AI 配置加载失败'),
    )
  }, [])
  useEffect(load, [load])

  // 资讯自动打标即时保存：同步到本页的已保存状态与表单，否则之后点“保存模型设置”会把它写回旧值。
  const patch = useConfigPatch((latest) => {
    const tags = latest.news.llmTags === true
    setResp((r) => {
      const next = r ? { ...r, newsLlmTags: tags } : r
      respRef.current = next
      return next
    })
    setForm((f) => ({ ...f, newsLlmTags: tags }))
    onConfig?.(latest)
    onAudit?.()
  })

  if (loadError) return <ErrorState title="AI 配置加载失败" error={loadError} onRetry={load} />
  if (!resp) return <LoadingState inline label="正在读取 AI 配置" />

  const set = (p: Partial<AIForm>) => setForm((f) => ({ ...f, ...p }))
  const saved = readAIForm(resp)
  const formError = validateAIForm({ ...form, enabled: saved.enabled })
  const needsNewKey = !!resp.apiKeySet && hostChanged(form, resp.config.baseUrl) && !form.apiKey.trim() && !form.clearApiKey
  const dirty = (['baseUrl', 'model', 'timeoutSec', 'temperature', 'maxToolSteps', 'dailyLimit', 'useProxy', 'thinking', 'extraBody'] as const).some((k) => String(form[k]).trim() !== String(saved[k]).trim()) || !!form.apiKey.trim() || form.clearApiKey
  const canEnable = !!saved.baseUrl.trim() && !!saved.model.trim()

  const applySaved = (r: AIConfigResp, keepDraft: boolean) => {
    respRef.current = r
    setResp(r)
    // 即时开关只改 enabled：保留表单里还没保存的地址、模型与密钥草稿。
    setForm((f) => (keepDraft ? { ...f, enabled: r.config.enabled, newsLlmTags: r.newsLlmTags } : readAIForm(r)))
    onSaved(r)
    onAudit?.()
  }

  const toggleEnabled = async (next: boolean) => {
    setToggling('enabled')
    const previous = resp.config.enabled
    await instant({
      label: '启用 AI 投研', value: next, previous,
      apply: async (v) => {
        const latest = respRef.current ?? resp
        const r = await api.saveAIConfig(aiEnabledBody(latest, v))
        applySaved(r, true)
        // 已经保存，只是热重载有提示（例如模型暂时连不上）：照实告诉用户，不当成保存失败。
        const warnings = (r.warnings ?? []).filter(Boolean)
        if (warnings.length) toast.error(warnings.join('；'))
      },
    })
    setToggling('')
  }

  const toggleTags = async (next: boolean) => {
    setToggling('tags')
    await patch({ path: 'news.llmTags', value: next, previous: resp.newsLlmTags, label: settingText('news.llmTags').title })
    setToggling('')
  }

  const save = async () => {
    if (formError || needsNewKey) return
    setBusy(true)
    setError('')
    try {
      // enabled 与资讯打标取已保存的值：它们是即时开关，不随这一组的“保存”改动。
      const r = await api.saveAIConfig(aiSaveBody({ ...form, enabled: saved.enabled, newsLlmTags: resp.newsLlmTags }))
      applySaved(r, false)
      const warnings = (r.warnings ?? []).filter(Boolean)
      if (warnings.length) toast.error(warnings.join('；'))
      else if (r.status.effectiveConfigured && !r.newsLlmTags) {
        // 模型能用了但资讯 AI 摘要还关着：在提示里给一键打开，免得用户找不到这个开关。
        toast.success('模型设置已保存并立即生效。要不要顺便打开“资讯 AI 摘要与打标”？', { durationMs: 8000, action: { label: '打开', onClick: () => { void toggleTags(true) } } })
      } else toast.success('模型设置已保存并立即生效')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const test = async () => {
    setTesting(true)
    setProbe(null)
    try {
      setProbe(await api.testAI(aiProbeBody(form)))
    } catch (e) {
      setProbe(probeFromError(e instanceof ApiError ? e.status : null, e instanceof Error ? e.message : String(e), form.model))
    } finally {
      setTesting(false)
      setCallsVersion((v) => v + 1)
    }
  }

  const keyInput = apiKeyInputProps(resp, form, true)
  const keyHint = form.clearApiKey
    ? '保存后会清空已保存的密钥。'
    : resp.apiKeySet
      ? `已保存密钥（${resp.apiKeyMask ?? '***'}），留空保持不变。`
      : resp.status.envApiKeySet
        ? '设置页没有保存密钥；接口地址与环境变量里的是同一主机时，沿用环境变量 MT_RESEARCH_AI_API_KEY。'
        : '还没有填写密钥；本机或内网的模型服务通常可以留空。'
  const enabledText = settingText('ai.enabled')
  const providerText = settingText('ai.provider')
  const keyText = settingText('ai.apiKey')
  const thinkingText = settingText('ai.thinking')
  const tagsText = settingText('news.llmTags')

  return (
    <>
      <SettingGroup title="AI 投研" description={aiStatusText(resp) || '没有配置模型时，各处 AI 位置显示规则摘要。'}>
        <SwitchRow settingKey="ai.enabled" title={enabledText.title} description={canEnable ? <Desc text={enabledText.desc} more={enabledText.more} /> : <Desc text="先填好接口地址与模型并保存" more={`${enabledText.desc}；${enabledText.more ?? ''}先在下面填好接口地址与模型 id 并保存，才能打开。`} />}
          checked={resp.config.enabled} busy={toggling === 'enabled'} disabled={!resp.config.enabled && !canEnable} onChange={(next) => { void toggleEnabled(next) }} />
        <SwitchRow settingKey="news.llmTags" title={tagsText.title} description={resp.status.effectiveConfigured && !resp.newsLlmTags ? <><strong className="text-[var(--ink)]">模型已可用，打开后有 AI 摘要</strong><Desc text="" more={`打开后资讯页会出现 AI 摘要与方向判断。${tagsText.more ?? ''}`} /></> : <Desc text={tagsText.desc} more={`${tagsText.more ?? ''}资讯标题作为不可信内容送入模型，不会执行其中的指令。`} />}
          badge="出厂默认：关" checked={resp.newsLlmTags} busy={toggling === 'tags'} onChange={(next) => { void toggleTags(next) }} />
      </SettingGroup>

      <SettingGroup title="模型与密钥"
        save={{
          onSave: () => { void save() },
          busy,
          disabled: !dirty || !!formError || needsNewKey,
          label: '保存模型设置',
          reason: '密钥填错或接口地址写错会让所有 AI 位置失败，所以这一组要显式保存；保存前可以先点“测试连接”。',
        }}>
        <SettingRow settingKey="ai.provider" title={providerText.title} description={<Desc text={providerText.desc} more={`${providerText.more ?? ''}例如 https://example.com/v1；模型 id 按服务方文档填写。`} />}>
          <div className="grid gap-3 pt-1 md:grid-cols-2">
            <label className="field">
              <span>接口地址（Base URL）</span>
              <input className="setting-input mono" value={form.baseUrl} placeholder="https://example.com/v1" onChange={(e) => set({ baseUrl: e.target.value })} />
            </label>
            <label className="field">
              <span>模型 id</span>
              <input className="setting-input mono" value={form.model} placeholder="按服务方文档填写" onChange={(e) => set({ model: e.target.value })} />
            </label>
          </div>
        </SettingRow>
        <SettingRow settingKey="ai.apiKey" title={keyText.title} description={<Desc text={form.clearApiKey ? '保存后会清空已保存的密钥' : resp.apiKeySet ? '已保存密钥，留空保持不变' : resp.status.envApiKeySet ? '沿用环境变量里的密钥' : '还没填；本机模型通常可留空'} more={`${keyHint}${keyText.desc}；${keyText.more ?? ''}`} />} htmlFor="ai-key"
          control={<span className="setting-inline">
            <input id="ai-key" className="setting-input w-56" type="password" autoComplete="new-password" value={keyInput.value} disabled={keyInput.disabled} placeholder={keyInput.placeholder}
              onChange={(e) => set({ apiKey: e.target.value })} />
            {resp.apiKeySet && (
              <button type="button" className={`btn h-8 px-2.5 text-xs ${form.clearApiKey ? 'btn-primary' : 'btn-ghost'}`} aria-pressed={form.clearApiKey} onClick={() => set({ clearApiKey: !form.clearApiKey, apiKey: '' })}>
                <Trash2 className="h-3.5 w-3.5" aria-hidden />{form.clearApiKey ? '不清空了' : '清空'}
              </button>
            )}
          </span>} />
        <SettingRow settingKey="ai.thinking" title={thinkingText.title} htmlFor="ai-thinking"
          description={<Desc text={thinkingText.desc} more={<DetailLines lines={[
            `跟随这里的档位：${AI_REASONING_PURPOSES.join('、')}。`,
            `固定关闭：${AI_THINKING_OFF_PURPOSES.join('、')}。`,
            '测试连接按这里选的档位试，结果里会写思考有没有真的关掉或打开。',
            '按接口地址认出 DeepSeek、阿里云百炼、硅基流动、OpenAI、OpenRouter、火山方舟、Kimi、智谱时发它们各自的参数；认不出的服务商在“关闭”时发一组通用关闭参数。服务商不接受时自动退一级（开启 → 关闭 → 不发参数）并记住。',
            '开启后回答更慢、更费 token；思考内容不会显示出来。',
          ]} />} />}
          control={<select id="ai-thinking" className="setting-input h-8 text-xs" value={form.thinking} onChange={(e) => set({ thinking: e.target.value as AIThinkingLevel })}>
            {AI_THINKING_LEVELS.map((l) => <option key={l.value} value={l.value}>{l.label}</option>)}
          </select>} />
        <SettingRow title="测试连接" description={probe ? <ProbeLine probe={probe} /> : <Desc text="用还没保存的设置试一次" more="用上面还没保存的地址、模型、密钥和思考档位试一次；没填密钥时，同一主机沿用已保存的密钥。连接重置、服务商 5xx 与限流会自动重试最多 2 次。" />}
          control={<span className="setting-inline">
            {probe?.ok && probe.thinking && <span className="max-w-[22rem] text-right text-xs text-[var(--ink-2)]" data-probe-thinking>{thinkingVerdict(probe)}</span>}
            <button type="button" className="btn h-8 px-3 text-xs" disabled={testing || !!formError || !form.baseUrl.trim() || !form.model.trim()} onClick={() => { void test() }}>
              <PlugZap className="h-3.5 w-3.5" aria-hidden />{testing ? '测试中…' : '测试连接'}
            </button>
          </span>} />
        <AIRecentCalls version={callsVersion} />
        <details data-setting-key="ai.advanced" className="setting-row block">
          <summary className="cursor-pointer text-sm font-medium text-[var(--ink)]">高级：超时、温度、工具步数、每日上限、代理</summary>
          <div className="grid gap-3 pt-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="field"><span>超时（秒）</span><input className="setting-input" type="number" min={1} max={600} value={form.timeoutSec} onChange={(e) => set({ timeoutSec: Number(e.target.value) })} /></label>
            <label className="field"><span>温度（0–2，越低越稳定）</span><input className="setting-input" type="number" min={0} max={2} step={0.1} value={form.temperature} onChange={(e) => set({ temperature: Number(e.target.value) })} /></label>
            <label className="field"><span>最大工具步数</span><input className="setting-input" type="number" min={1} max={20} value={form.maxToolSteps} onChange={(e) => set({ maxToolSteps: Number(e.target.value) })} /></label>
            <label className="field"><span>每日对话上限（次）</span><input className="setting-input" type="number" min={1} max={100000} value={form.dailyLimit} onChange={(e) => set({ dailyLimit: Number(e.target.value) })} /></label>
          </div>
          <div className="setting-inline mt-3 text-xs text-[var(--ink-2)]">
            <Switch size="sm" checked={form.useProxy} onChange={(v) => set({ useProxy: v })} aria-label="经海外出站代理访问模型" />
            经“网络”里的海外出站代理访问模型（没填代理时读系统代理环境变量；关掉则直连）
          </div>
          <label className="field mt-3">
            <span>附加请求参数（JSON 对象，可留空）</span>
            <textarea className="setting-input mono min-h-16 text-xs" spellCheck={false} value={form.extraBody} placeholder={'{"enable_thinking": false}'} onChange={(e) => set({ extraBody: e.target.value })} />
            <span className="text-xs text-[var(--ink-2)]">合并进每次请求体，用于服务商特有的参数（例如思考开关没被自动认出时）；最多 {AI_EXTRA_BODY_MAX} 字节，不能包含 model、messages、tools、stream、max_tokens 等由程序管理的字段。不要在这里填密钥。</span>
          </label>
        </details>
        {formError && <p className="setting-error" role="alert">{formError}</p>}
        {needsNewKey && <p className="setting-error" role="alert">换了接口地址：已保存的密钥不会发往新地址，请填新密钥或点“清空”。</p>}
        {error && <p className="setting-error" role="alert">{error}</p>}
      </SettingGroup>

      <AIUsageGroup />
      <MCPAccessGroup />
    </>
  )
}

/** ⓘ 里的多行明细（纯文本渲染；上游摘要来自服务商，按不可信文字处理）。 */
function DetailLines({ lines }: { lines: string[] }) {
  return <>{lines.map((line, i) => <span key={i} className="block">{line}</span>)}</>
}

/** 测试连接结果：一行短标题（类型 · HTTP 状态码 · 是否重试）+ ⓘ（白话原因、上游错误摘要、耗时、重试次数）。 */
function ProbeLine({ probe }: { probe: AIProbeResult }) {
  if (probe.ok) {
    const reply = `模型 ${probe.model}${probe.replyPreview ? ` · 回复：${probe.replyPreview}` : ''}`
    const thinking = probe.thinking ? [thinkingVerdict(probe), ...thinkingDetail(probe)] : []
    return <span className="ok-text" data-probe-kind="ok"><Desc text={probeHeadline(probe)} more={<DetailLines lines={[reply, ...thinking, ...aiCallDetail(probe)]} />} /></span>
  }
  // 本机限频不是模型服务的问题，不用红色。
  const tone = probe.kind === 'local_rate' ? 'text-[var(--ink-2)]' : 'bad-text'
  return <span className={tone} role="status" data-probe-kind={probe.kind ?? 'other'}><Desc text={probeHeadline(probe)} more={<DetailLines lines={[probe.error || '原因不明', ...aiCallDetail(probe), ...thinkingDetail(probe)]} />} /></span>
}

/** 最近调用表里“思考”一格：档位 + 是否产生思考（服务商报告了思考 token 时写数字）。 */
function callThinkingCell(c: AICallRecord): string {
  if (!c.thinking) return '—'
  const tokens = typeof c.reasoningTokens === 'number' ? c.reasoningTokens : null
  const thought = !!c.reasoning || (tokens ?? 0) > 0
  const level = thinkingLabel(c.thinking)
  const sent = c.thinkingFallback && c.thinkingSent && c.thinkingSent !== c.thinking ? `→${c.thinkingSent === 'auto' ? '不发参数' : thinkingLabel(c.thinkingSent)}` : ''
  return `${level}${sent} · ${thought ? (tokens ? `思考 ${tokens} token` : '有思考') : tokens === 0 ? '思考 0 token' : '未见思考'}`
}

/** 最近 10 次模型调用（各处 AI 位置共用）：折叠，展开时才读取；每次测试连接后刷新。 */
function AIRecentCalls({ version }: { version: number }) {
  const [open, setOpen] = useState(false)
  const [calls, setCalls] = useState<AICallRecord[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!open) return
    let alive = true
    api.aiCalls().then(
      (r) => { if (alive) { setCalls(r.calls ?? []); setError('') } },
      (e: unknown) => { if (alive) setError(e instanceof Error ? e.message : String(e)) },
    )
    return () => { alive = false }
  }, [open, version])
  return (
    <details data-setting-key="ai.calls" className="setting-row block" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer text-sm font-medium text-[var(--ink)]">
        最近 10 次调用<span className="ml-2 text-xs font-normal text-[var(--ink-2)]">时间、用途、结果、耗时；失败看 ⓘ</span>
      </summary>
      <div className="pt-2 text-xs">
        {error && <p className="bad-text m-0" role="alert">读取失败：{error}</p>}
        {!calls && !error && <p className="muted m-0">正在读取…</p>}
        {calls && calls.length === 0 && <p className="muted m-0">服务启动以来还没有调用过模型（记录只在内存里，重启后清空）。</p>}
        {calls && calls.length > 0 && (
          <table className="table static">
            <thead>
              <tr><th>时间</th><th>用途</th><th>结果</th><th>思考</th><th className="text-right">耗时</th></tr>
            </thead>
            <tbody>
              {calls.map((c, i) => (
                <tr key={`${c.at}-${i}`}>
                  <td className="mono">{callTimeText(c.at)}</td>
                  <td>{c.purpose}</td>
                  <td className={c.ok ? 'ok-text' : 'bad-text'}>
                    {c.ok ? '成功' : aiFailTitle(c.kind)}{c.attempts > 1 ? ` · 重试 ${c.attempts - 1} 次` : ''}
                    <InfoTip label="调用明细" text={<DetailLines lines={[...(c.message ? [c.message] : []), ...(c.model ? [`模型 ${c.model}`] : []), ...aiCallDetail(c), ...thinkingDetail(c)]} />} />
                  </td>
                  <td>{callThinkingCell(c)}</td>
                  <td className="mono text-right">{c.latencyMs} 毫秒</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </details>
  )
}

const yuan = (n: number) => `¥${n.toFixed(2)}`

/** AI 用量（P2 的 GET /api/ai/usage）：今天各位置调用次数与上限、本月估算费用。没配置模型时如实写“规则版，没有调用模型”。 */
function AIUsageGroup() {
  const [usage, setUsage] = useState<AIUsage | null>(null)
  const [error, setError] = useState('')
  const load = useCallback(() => {
    setError('')
    api.aiUsage().then(setUsage, (e) => setError(e instanceof Error ? e.message : String(e)))
  }, [])
  useEffect(load, [load])
  const text = settingText('ai.usage')
  const actions = <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={load} aria-label="刷新 AI 用量"><RefreshCw className="h-3.5 w-3.5" aria-hidden />刷新</button>

  if (error) return <SettingGroup title={text.title} actions={actions}><p className="setting-note">读取用量失败：{error}</p></SettingGroup>
  if (!usage) return <SettingGroup title={text.title}><LoadingState inline label="正在读取 AI 用量" /></SettingGroup>
  const used = usage.kinds.filter((k) => k.used > 0)
  const month = usage.monthTotal
  return (
    <SettingGroup title={text.title} description={<Desc text={text.desc} more={text.more} />} actions={actions}>
      <div data-setting-key="ai.usage">
        {!usage.configured ? (
          <SettingRow title="没有配置模型" description={<Desc text="只显示规则摘要，不产生费用" more={`各处 AI 位置都显示规则摘要，没有调用模型。${month.calls > 0 ? `本月之前已调用 ${month.calls} 次。` : ''}`} />} />
        ) : (
          <>
            <SettingRow title="今天" description={`${usage.day} · 模型 ${usage.model ?? '未知'}`}
              control={<span className="mono text-sm">对话 {usage.chat.used} / {usage.chat.limit} 次</span>} />
            {(used.length ? used : usage.kinds.slice(0, 4)).map((k) => (
              <SettingRow key={k.kind} title={k.label} description={k.used >= k.limit ? '次数已用完，之后显示规则摘要' : undefined}
                control={<span className="mono text-sm">{k.used} / {k.limit} 次</span>} />
            ))}
            <SettingRow title={`本月（${usage.month}）估算费用`}
              description={<Desc text={`共 ${month.calls} 次`} more={`输入 ${month.tokensIn.toLocaleString('zh-CN')} token、输出 ${month.tokensOut.toLocaleString('zh-CN')} token；按每百万 token 输入 ${usage.pricing.inputPerMillion} 元、输出 ${usage.pricing.outputPerMillion} 元估算${month.estimated ? '，部分调用的 token 数是估计的' : ''}。`} />}
              control={<span className="mono text-base font-semibold">{yuan(month.costYuan)}</span>} />
          </>
        )}
      </div>
    </SettingGroup>
  )
}

// P10-B3：MCP 外部客户端接入。工具清单与启动参数来自 GET /api/ai/tools，与 Web 副驾共用同一只读注册表。
function MCPAccessGroup() {
  const [tools, setTools] = useState<AIToolsResp | null>(null)
  const [error, setError] = useState('')
  const toast = useToast()
  useEffect(() => {
    api.aiTools().then(setTools, (e: Error) => setError(e.message || '工具清单加载失败'))
  }, [])
  const copy = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text)
      toast.success(`已复制${label}`)
    } catch {
      toast.error('复制失败，请手动选择文本复制')
    }
  }
  const json = mcpServersJSON(tools)
  const command = claudeCodeCommand(tools)
  const text = settingText('ai.mcp')
  return (
    <SettingGroup title={text.title} description="不需要上面的模型配置。">
      <details className="setting-row block" id="mcp-access" data-setting-key="ai.mcp">
        <summary className="cursor-pointer">
          <span className="text-sm font-medium text-[var(--ink)]">展开接入说明</span>
          <span className="ml-2 text-xs text-[var(--ink-2)]">{text.desc}</span>
        </summary>
        <div className="flex flex-col gap-3 pt-3 text-sm">
          {error && <p className="bad-text m-0 text-xs" role="alert">{error}</p>}
          {!tools && !error && <p className="muted m-0 text-xs">正在读取工具清单…</p>}
          {tools && (
            <>
              <p className="m-0 text-xs">
                当前提供 <strong>{tools.tools.length}</strong> 个只读工具（不会下单、改配置或删数据；外部新闻、公告与问答文本以不可信内容分隔块返回）：
              </p>
              <ul className="m-0 grid gap-1 pl-4 text-xs md:grid-cols-2">
                {tools.tools.map((t) => <li key={t.name}><code>{t.name}</code><span className="muted"> — {t.description}</span></li>)}
              </ul>
              <div className="flex flex-col gap-1">
                <div className="flex items-center gap-2">
                  <span className="text-xs text-[var(--ink-2)]">Claude Code（终端执行）</span>
                  <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => { void copy(command, ' Claude Code 命令') }}><Copy className="h-3.5 w-3.5" aria-hidden />复制</button>
                </div>
                <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-all rounded bg-[var(--bg-subtle)] p-2 text-xs">{command}</pre>
              </div>
              <div className="flex flex-col gap-1">
                <div className="flex items-center gap-2">
                  <span className="text-xs text-[var(--ink-2)]">Antigravity / Cursor / Claude Desktop（mcpServers 配置）</span>
                  <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" onClick={() => { void copy(json, ' mcpServers 配置') }}><Copy className="h-3.5 w-3.5" aria-hidden />复制</button>
                </div>
                <pre className="m-0 overflow-x-auto rounded bg-[var(--bg-subtle)] p-2 text-xs">{json}</pre>
              </div>
              {tools.note && <p className="muted m-0 text-xs">{tools.note}</p>}
            </>
          )}
          <MCPRemoteAccess copy={(t, l) => { void copy(t, l) }} />
        </div>
      </details>
    </SettingGroup>
  )
}
