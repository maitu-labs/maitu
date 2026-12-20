import assert from 'node:assert/strict'
import test from 'node:test'
import * as aiSettings from './aiSettings.ts'
import { AI_PROVIDER, aiEnabledBody, aiProbeBody, aiSaveBody, aiStatusText, apiKeyInputProps, hostChanged, readAIForm, validateAIForm, withSavedAI } from './aiSettings.ts'

const savedResp = () => ({
  config: { enabled: true, provider: 'deepseek', baseUrl: 'https://api.deepseek.com/v1', model: 'deepseek-chat', timeoutSec: 60, temperature: 0.2, maxToolSteps: 8, dailyLimit: 100, useProxy: false },
  status: { source: 'db', effectiveConfigured: true, effectiveModel: 'deepseek-chat', apiKeySet: true, apiKeyMask: 'sk-***1234', envConfigured: false, envApiKeySet: false },
  apiKey: '', apiKeySet: true, apiKeyMask: 'sk-***1234', source: 'db', effectiveConfigured: true, newsLlmTags: true,
})

test('form never prefills the key and save body omits it unless typed or cleared', () => {
  const form = readAIForm(savedResp())
  assert.equal(form.apiKey, '', 'mask is never put into the input')
  assert.equal(form.newsLlmTags, true)
  const body = aiSaveBody(form)
  assert.equal('apiKey' in body, false, 'untouched key is not sent, so the backend keeps the stored one')
  assert.equal('clearApiKey' in body, false)
  assert.deepEqual(Object.keys(body).sort(), ['baseUrl', 'dailyLimit', 'enabled', 'extraBody', 'maxToolSteps', 'model', 'newsLlmTags', 'provider', 'temperature', 'thinking', 'timeoutSec', 'useProxy'])
  assert.equal(aiSaveBody({ ...form, apiKey: ' sk-new ' }).apiKey, 'sk-new')
  const cleared = aiSaveBody({ ...form, apiKey: 'sk-new', clearApiKey: true })
  assert.equal(cleared.clearApiKey, true)
  assert.equal('apiKey' in cleared, false)
})

test('v4 D3: generic OpenAI-compatible only — no vendor presets, provider is always custom', () => {
  const form = readAIForm(savedResp())
  assert.equal('AI_PRESETS' in aiSettings, false, 'no vendor preset list is exported')
  assert.equal('applyPreset' in aiSettings, false)
  assert.equal(AI_PROVIDER, 'custom')
  assert.equal(aiSaveBody(form).provider, 'custom', 'a config saved under an old vendor preset is re-saved as custom')
  const other = { ...form, baseUrl: 'https://llm.example.org/v1' }
  assert.equal(hostChanged(other, savedResp().config.baseUrl), true)
  assert.equal(hostChanged({ ...form, baseUrl: 'https://API.deepseek.com/beta' }, savedResp().config.baseUrl), false)
  assert.equal(hostChanged(form, ''), false)
})

test('v4 P7: the instant enable switch sends only saved values and never a key or an unsaved draft', () => {
  const resp = savedResp()
  const off = aiEnabledBody(resp, false)
  assert.equal(off.enabled, false)
  assert.equal(off.baseUrl, resp.config.baseUrl)
  assert.equal(off.model, resp.config.model)
  assert.equal(off.newsLlmTags, true, 'news auto-tagging keeps the server value')
  assert.equal('apiKey' in off, false)
  assert.equal('clearApiKey' in off, false)
  assert.equal(aiEnabledBody({ ...resp, newsLlmTags: false }, true).newsLlmTags, false)
})

test('validation rejects unsafe urls, masks and out-of-range numbers', () => {
  const form = readAIForm(savedResp())
  assert.equal(validateAIForm(form), '')
  assert.match(validateAIForm({ ...form, baseUrl: 'ftp://x' }), /http/)
  assert.match(validateAIForm({ ...form, baseUrl: 'https://u:p@x.example.com/v1' }), /账号口令/)
  assert.match(validateAIForm({ ...form, baseUrl: 'https://x.example.com/v1?k=1' }), /查询参数/)
  assert.match(validateAIForm({ ...form, model: '' }), /模型 id/)
  assert.match(validateAIForm({ ...form, temperature: 3 }), /温度/)
  assert.match(validateAIForm({ ...form, maxToolSteps: 50 }), /工具步数/)
  assert.match(validateAIForm({ ...form, apiKey: 'sk-***1234' }), /掩码/)
  assert.equal(validateAIForm({ ...form, enabled: false, baseUrl: '', model: '' }), '')
})

test('probe body uses the unsaved form and only sends a typed key', () => {
  const form = { ...readAIForm(savedResp()), baseUrl: 'http://127.0.0.1:11434/v1', model: 'local-model' }
  assert.deepEqual(aiProbeBody(form), { baseUrl: 'http://127.0.0.1:11434/v1', model: 'local-model', useProxy: false, thinking: 'off', extraBody: '' })
  assert.equal(aiProbeBody({ ...form, apiKey: 'sk-typed' }).apiKey, 'sk-typed')
  assert.equal('apiKey' in aiProbeBody({ ...form, apiKey: 'sk-typed', clearApiKey: true }), false)
})

test('AI save is merged into the shared AppConfig snapshot so later full saves do not roll it back', () => {
  const latest = { listen: '127.0.0.1:8080', news: { enabled: true, sources: ['sina_724'], llmTags: false }, ai: { enabled: false, model: '' } }
  const merged = withSavedAI(latest, savedResp())
  assert.equal(merged.ai.model, 'deepseek-chat')
  assert.equal(merged.ai.enabled, true)
  assert.equal(merged.news.llmTags, true)
  assert.deepEqual(merged.news.sources, ['sina_724'])
  assert.equal('apiKey' in merged.ai, false)
  assert.equal(withSavedAI(null, savedResp()), null)
})

test('status text names the effective source', () => {
  assert.match(aiStatusText(savedResp()), /设置页配置/)
  assert.match(aiStatusText({ status: { source: 'env', effectiveConfigured: true, effectiveModel: 'm' } }), /环境变量/)
  assert.match(aiStatusText({ status: { source: 'none', effectiveConfigured: false, reason: '未配置模型地址与模型名' } }), /未生效/)
})

test('MCP snippets carry the executable and db path from /api/ai/tools', async () => {
  const { mcpServersJSON, claudeCodeCommand } = await import('./aiSettings.ts')
  const exe = String.raw`D:\apps\mt\mt.exe`
  const db = String.raw`D:\data dir\mt.db`
  const resp = { serverName: 'market-thermometer', tools: [], command: exe, args: ['mcp', '-db', db] }
  const parsed = JSON.parse(mcpServersJSON(resp))
  assert.deepEqual(parsed, { mcpServers: { 'market-thermometer': { command: exe, args: ['mcp', '-db', db] } } })
  assert.equal(claudeCodeCommand(resp), `claude mcp add market-thermometer -- "${exe}" mcp -db "${db}"`)
  assert.equal(claudeCodeCommand({ ...resp, command: '/usr/local/bin/mt', args: ['mcp', '-db', '/srv/mt.db'] }), 'claude mcp add market-thermometer -- /usr/local/bin/mt mcp -db /srv/mt.db')
  assert.equal(mcpServersJSON(null), '')
  assert.equal(claudeCodeCommand(null), '')
})

test('the stored key mask never becomes the API key input value', () => {
  const resp = savedResp()
  const mask = resp.apiKeyMask
  const form = readAIForm(resp)
  // 由响应生成的表单初值里任何字段都不含掩码。
  for (const [field, value] of Object.entries(form)) assert.ok(!String(value).includes(mask), `form.${field} must not carry the mask`)
  const input = apiKeyInputProps(resp, form, true)
  assert.equal(input.value, '')
  assert.equal(input.disabled, false)
  assert.ok(input.placeholder.includes(mask), 'the mask is only shown as placeholder text')
  // 换了接口地址、清空密钥后输入框的值仍然不是掩码。
  assert.equal(apiKeyInputProps(resp, { ...form, baseUrl: 'https://llm.example.org/v1' }, true).value, '')
  const cleared = apiKeyInputProps(resp, { ...form, clearApiKey: true, apiKey: '' }, true)
  assert.equal(cleared.value, '')
  assert.equal(cleared.disabled, true)
  // 只有用户本次输入才会进入输入框。
  assert.equal(apiKeyInputProps(resp, { ...form, apiKey: 'sk-typed' }, true).value, 'sk-typed')
  // 保存结果写回共享配置快照时同样不带掩码。
  assert.ok(!JSON.stringify(withSavedAI({ listen: ':8080', news: {} }, resp)).includes(mask))
})

test('API key placeholder without a stored key depends on whether the provider needs one', () => {
  const form = readAIForm(null)
  assert.deepEqual(apiKeyInputProps({ apiKeySet: false }, form, true), { value: '', disabled: false, placeholder: 'sk-...' })
  assert.equal(apiKeyInputProps({ apiKeySet: false }, form, false).placeholder, '可留空')
  assert.equal(apiKeyInputProps({ apiKeySet: true }, form, true).placeholder, '***（留空保持不变）')
})

// ---- fix/ai-connection：失败原因可见、重试可见、本机限频不显示成“连不上” ----

test('probe headline is short (≤20 chars, v5 D2c) and says the kind, HTTP status and retries', () => {
  const len = (s) => s.replace(/\s+/g, '').length
  const ok = aiSettings.probeHeadline({ ok: true, latencyMs: 343, model: 'm', attempts: 1 })
  assert.equal(ok, '连接成功 · 343 毫秒')
  assert.equal(aiSettings.probeHeadline({ ok: true, latencyMs: 980, model: 'm', attempts: 2 }), '连接成功 · 980 毫秒 · 重试 1 次')
  const limited = aiSettings.probeHeadline({ ok: false, latencyMs: 2100, model: 'm', kind: 'rate_limit', status: 429, attempts: 3, error: '被服务商限流（HTTP 429），请稍后再试' })
  assert.equal(limited, '被服务商限流 · HTTP 429 · 重试 2 次')
  for (const kind of Object.keys(aiSettings.AI_FAIL_TITLE)) {
    const h = aiSettings.probeHeadline({ ok: false, latencyMs: 1, model: 'm', kind, status: 503, attempts: 3, error: 'x' })
    assert.ok(len(h) <= 20, `${kind}: ${h}`)
    assert.ok(!h.includes('连不上') || kind === 'network', `${kind} must not say 连不上: ${h}`)
  }
  assert.equal(aiSettings.probeHeadline({ ok: false, latencyMs: 0, model: 'm', error: 'x' }), '调用失败', 'unknown kind falls back without claiming 连不上')
})

test('detail lines carry HTTP status, upstream summary, latency and retry count', () => {
  const lines = aiSettings.aiCallDetail({ ok: false, kind: 'auth', status: 401, upstream: 'invalid_api_key：Authentication Fails', latencyMs: 342.4, attempts: 1 })
  assert.deepEqual(lines, ['类型：密钥无效', 'HTTP 状态码：401', '上游错误：invalid_api_key：Authentication Fails', '耗时：342 毫秒', '请求 1 次，没有重试'])
  const retried = aiSettings.aiCallDetail({ ok: true, latencyMs: 1500, attempts: 3, note: '模型思考时用光了输出上限，已自动加大上限补发 1 次' })
  assert.deepEqual(retried, ['耗时：1500 毫秒', '共请求 3 次（重试 2 次）', '模型思考时用光了输出上限，已自动加大上限补发 1 次'])
  assert.equal(aiSettings.retryText(1), '')
})

test('request-level failures: local rate limit (429) is its own kind, not 连不上', () => {
  const local = aiSettings.probeFromError(429, '测试太频繁：请 10 秒后再试（这是本机限频，不是模型服务的问题）', 'm')
  assert.equal(local.kind, 'local_rate')
  assert.equal(aiSettings.probeHeadline(local), '测试太频繁')
  assert.equal(aiSettings.probeFromError(408, '请求超时（30 秒未响应），请稍后重试', 'm').kind, 'timeout')
  assert.equal(aiSettings.probeFromError(null, 'Failed to fetch', 'm').error, 'Failed to fetch')
})

test('call time renders in Beijing time as MM-DD HH:MM:SS and tolerates bad input', () => {
  assert.equal(aiSettings.callTimeText('2026-12-20T08:15:39Z'), '12-20 16:15:39')
  assert.equal(aiSettings.callTimeText('nope'), '—')
})

// ---- fix/ai-thinking：思考档位与附加请求参数 ----

test('thinking level defaults to off, round-trips through save, probe and the instant enable switch', () => {
  assert.equal(readAIForm(savedResp()).thinking, 'off', 'old configs without the field read as off')
  const resp = savedResp()
  resp.config.thinking = 'high'
  resp.config.extraBody = '{"top_k": 20}'
  const form = readAIForm(resp)
  assert.equal(form.thinking, 'high')
  assert.equal(aiSaveBody(form).thinking, 'high')
  assert.equal(aiSaveBody(form).extraBody, '{"top_k": 20}')
  assert.equal(aiProbeBody(form).thinking, 'high', 'test connection tries the level picked in the form')
  // 即时开关按已保存配置整份重拼：不能把档位和附加参数冲掉。
  const toggled = aiEnabledBody(resp, false)
  assert.equal(toggled.thinking, 'high')
  assert.equal(toggled.extraBody, '{"top_k": 20}')
  resp.config.thinking = 'weird'
  assert.equal(readAIForm(resp).thinking, 'off')
})

test('extra body must be a small JSON object without managed fields', () => {
  assert.equal(aiSettings.extraBodyError(''), '')
  assert.equal(aiSettings.extraBodyError('{"enable_thinking": false}'), '')
  assert.match(aiSettings.extraBodyError('[1]'), /JSON 对象/)
  assert.match(aiSettings.extraBodyError('{bad'), /JSON 对象/)
  assert.match(aiSettings.extraBodyError('{"model": "x", "messages": []}'), /model、messages/)
  assert.match(aiSettings.extraBodyError(JSON.stringify({ a: 'x'.repeat(3000) })), /2048/)
  const form = readAIForm(savedResp())
  assert.match(validateAIForm({ ...form, extraBody: '{"stream": true}' }), /stream/)
})

test('thinking verdict says whether the setting really took effect', () => {
  const v = aiSettings.thinkingVerdict
  assert.equal(v({ thinking: 'off', thinkingSent: 'off', reasoningTokens: 0 }), '思考：已关闭（思考 0 token）')
  assert.equal(v({ thinking: 'off', thinkingSent: 'off' }), '思考：已关闭（未见思考内容）', 'no usage reported: do not claim it is confirmed')
  assert.equal(v({ thinking: 'off', thinkingSent: 'off', reasoning: true, reasoningTokens: 120 }), '思考：已发关闭参数，但模型仍在思考 · 思考 120 token')
  assert.equal(v({ thinking: 'low', thinkingSent: 'low', reasoning: true, reasoningTokens: 88 }), '思考：已开启（低） · 思考 88 token')
  assert.equal(v({ thinking: 'high', thinkingSent: 'high' }), '思考：已开启（高），本次没有思考内容')
  assert.equal(v({ thinking: 'medium', thinkingSent: 'off', thinkingFallback: true }), '思考：服务商不接受“中”，已改为关闭')
  assert.equal(v({ thinking: 'off', thinkingSent: 'auto', thinkingFallback: true }), '思考：服务商不接受关闭参数，本次没有思考')
  assert.equal(v({ thinking: 'auto', thinkingSent: 'auto', reasoning: true }), '思考：跟随服务商默认 · 本次有思考')
  assert.deepEqual(aiSettings.thinkingDetail({ thinking: 'off', provider: 'DeepSeek', thinkingParams: 'thinking.type=disabled' }), ['服务商：DeepSeek', '思考参数：thinking.type=disabled'])
  assert.deepEqual(aiSettings.thinkingDetail({ thinking: 'auto' }), ['服务商：未识别（发通用参数）', '思考参数：没有发送'])
  assert.deepEqual(aiSettings.thinkingDetail({}), [])
})
