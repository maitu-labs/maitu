import test from 'node:test'
import assert from 'node:assert/strict'
import { aiPageContext, conversationMarkdown, createSSEParser, describeAIContext, noteTarget, normalizeToolCalls, publishAIContext, quickPrompts, stripThink, toolLabel } from './aiChat.ts'

test('SSE 解析器处理任意切分、CRLF、注释与坏数据', () => {
  const events = []
  const parser = createSSEParser((name, data) => events.push([name, data]))
  const stream = 'event: session\r\ndata: {"session":{"id":1},"created":true}\r\n\r\n: keepalive\n\nevent: delta\ndata: {"text":"你好"}\n\nevent: delta\ndata: not-json\n\nevent: done\ndata: {"text":"你好","sessionId":1}\n\n'
  for (let i = 0; i < stream.length; i += 7) parser.push(stream.slice(i, i + 7))
  parser.end()
  assert.deepEqual(events.map(([name]) => name), ['session', 'delta', 'done'])
  assert.equal(events[1][1].text, '你好')
  const tail = []
  const p2 = createSSEParser((name, data) => tail.push([name, data]))
  p2.push('event: error\ndata: {"code":"daily_limit"}')
  p2.end()
  assert.deepEqual(tail, [['error', { code: 'daily_limit' }]])
})

test('页面上下文从 hash 推导，非法值丢弃，并合并页面发布的上下文', () => {
  assert.deepEqual(aiPageContext('#/quote?kind=fund&code=510300'), { page: 'quote', kind: 'fund', code: '510300' })
  assert.deepEqual(aiPageContext('#/quote/stock/600519'), { page: 'quote', kind: 'stock', code: '600519' })
  assert.deepEqual(aiPageContext('#/quote?code=60051<script>'), { page: 'quote' })
  assert.deepEqual(aiPageContext('#/crypto?symbol=btcusdt&venue=okx'), { page: 'crypto', symbol: 'BTCUSDT' })
  assert.deepEqual(aiPageContext('#/portfolio?id=3'), { page: 'portfolio', portfolioId: 3 })
  assert.deepEqual(aiPageContext('#/portfolio?id=-1'), { page: 'portfolio' })
  publishAIContext('sim', { accountId: 7 })
  assert.deepEqual(aiPageContext('#/sim'), { page: 'sim', accountId: 7 })
  publishAIContext('sim', null)
  assert.deepEqual(aiPageContext('#/sim'), { page: 'sim' })
  assert.deepEqual(aiPageContext(''), {})
  // V7 新路由：页面键不随路由改名。
  assert.deepEqual(aiPageContext('#/watch?kind=fund&code=510300'), { page: 'quote', kind: 'fund', code: '510300' })
  assert.deepEqual(aiPageContext('#/watch/stock/600519'), { page: 'quote', kind: 'stock', code: '600519' })
  assert.deepEqual(aiPageContext('#/watch/600519'), { page: 'quote', kind: 'stock', code: '600519' })
  assert.deepEqual(aiPageContext('#/research/crypto?symbol=ethusdt'), { page: 'crypto', symbol: 'ETHUSDT' })
  assert.deepEqual(aiPageContext('#/today'), { page: 'overview' })
  publishAIContext('sim', { accountId: 9 })
  assert.deepEqual(aiPageContext('#/portfolio/sim'), { page: 'sim', accountId: 9 })
  publishAIContext('sim', null)
  assert.equal(describeAIContext({ page: 'quote', kind: 'stock', code: '600519' }), '股票 600519')
  assert.match(quickPrompts({ page: 'quote', code: '600519' })[0], /600519/)
  assert.ok(quickPrompts({}).length > 0)
})

test('研究笔记归属、导出 Markdown 与工具轨迹规范化', () => {
  assert.equal(noteTarget({ code: '600519', kind: 'stock' }), 'stock:600519')
  assert.equal(noteTarget({ code: '510300', kind: 'fund' }), 'fund:510300')
  assert.equal(noteTarget({ portfolioId: 2 }), 'portfolio:2')
  assert.equal(noteTarget({ symbol: 'BTCUSDT' }), 'general')
  const md = conversationMarkdown('茅台', [
    { role: 'user', content: '估值？' },
    { role: 'assistant', content: '偏低', tools: [{ tool: 'get_stock_profile', ok: true }, { tool: 'x_unknown', ok: false }] },
    { role: 'assistant', content: '' },
  ], '2026-12-06')
  assert.match(md, /^# 茅台/)
  assert.match(md, /## 提问\n\n估值？/)
  assert.match(md, /调用的本地工具：个股档案、x_unknown（失败）/)
  assert.match(md, /不构成投资建议/)
  assert.equal(toolLabel('query_screener'), '选股器')
  const tools = normalizeToolCalls([{ step: 1, tool: 'query_screener', args: '{}', ok: true, durationMs: 12 }, null, { nope: 1 }])
  assert.equal(tools.length, 1)
  assert.equal(tools[0].running, false)
  assert.deepEqual(normalizeToolCalls(null), [])
})

test('v4 P13：加密页带交易对上下文（旧永续地址跳到加密页），抽屉标签写可读页面名而不是页面键', async () => {
  const { aiContextLabel, aiConfigState } = await import('./aiChat.ts')
  assert.deepEqual(aiPageContext('#/markets/perp?market=perp&symbol=btcusdt'), { page: 'crypto', symbol: 'BTCUSDT' })
  assert.equal(aiContextLabel({ page: 'crypto', symbol: 'BTCUSDT' }), '加密行情 · BTCUSDT')
  assert.equal(aiContextLabel({ page: 'quote', kind: 'stock', code: '600519' }), '自选与看盘 · 股票 600519')
  assert.equal(aiContextLabel({ page: 'not-a-page' }), '')
  assert.match(quickPrompts({ page: 'crypto', symbol: 'BTCUSDT' })[0], /BTCUSDT/)
  assert.equal(aiConfigState(undefined, undefined), 'loading')
  assert.equal(aiConfigState({ effectiveConfigured: false }, undefined), 'no')
  assert.equal(aiConfigState({ effectiveConfigured: true }, new Error('x')), 'yes')
  assert.equal(aiConfigState(undefined, new Error('x')), 'error')
})

test('v5 W9: setup examples are at most three page-aware prompts', async () => {
  const { aiSetupExamples } = await import('./aiChat.ts')
  assert.equal(aiSetupExamples({}).length, 3)
  assert.ok(aiSetupExamples({ page: 'quote', code: '600519' }).every((q) => q.includes('600519')))
  assert.ok(aiSetupExamples({ page: 'sim' }).length <= 3)
})

test('v5 W9: session times read 今天 / MM-DD / YYYY-MM-DD in Beijing time', async () => {
  const { aiSessionWhen } = await import('./aiChat.ts')
  const now = Date.parse('2026-12-18T07:00:00Z') // 北京 15:00
  assert.equal(aiSessionWhen('2026-12-18T01:30:00Z', now), '今天 09:30')
  assert.equal(aiSessionWhen('2026-12-17T17:30:00Z', now), '今天 01:30', '按北京时间算日期')
  assert.equal(aiSessionWhen('2026-12-17T06:30:00Z', now), '12-17 14:30')
  assert.equal(aiSessionWhen('2025-12-17T06:30:00Z', now), '2025-12-17')
  assert.equal(aiSessionWhen('bad', now), '')
})

test('v5 W9: fullscreen requests parse to none / no session / a session id', async () => {
  const { parseFullscreenRequest } = await import('./aiChat.ts')
  assert.equal(parseFullscreenRequest(null), null)
  assert.equal(parseFullscreenRequest(''), null)
  assert.equal(parseFullscreenRequest('0'), 0)
  assert.equal(parseFullscreenRequest('42'), 42)
  assert.equal(parseFullscreenRequest('-1'), null)
  assert.equal(parseFullscreenRequest('x'), null)
})

test('stripThink 只去掉正文开头的思考块（流式中途、截断、模板预填），正文里提到标签不动', () => {
  assert.equal(stripThink('普通回答 a<b'), '普通回答 a<b')
  assert.equal(stripThink('<think>先想想\n</think>\n\n结论：偏高。'), '结论：偏高。')
  assert.equal(stripThink('\n<think>开头空白</think>答'), '答')
  assert.equal(stripThink('<think>还在思考'), '')
  assert.equal(stripThink('模板预填的思考\n</think>\n答案'), '答案')
  assert.equal(stripThink('只有思考</think>'), '')
  // 正文里正常提到标签：不剥。
  assert.equal(stripThink('前言<think>中间</think>后文'), '前言<think>中间</think>后文')
  assert.equal(stripThink('`<think>` 和 `</think>` 是思考标签'), '`<think>` 和 `</think>` 是思考标签')
  assert.equal(stripThink('结束标签是 </think> 吗'), '结束标签是 </think> 吗')
  // 流式：标签被拆在增量之间，半截标签先不显示；流结束后的正文不受影响。
  assert.equal(stripThink('<thi', true), '')
  assert.equal(stripThink('思考</th', true), '思考')
  assert.equal(stripThink('a<', true), 'a<')
  assert.equal(stripThink('<thi'), '<thi')
  const stream = '<think>内部推理</think>\n结论：偏高'
  for (let i = 1; i <= stream.length; i++) {
    const shown = stripThink(stream.slice(0, i), true)
    assert.ok(!shown.includes('推理') && !shown.includes('<'), `prefix ${i}: ${shown}`)
  }
  const md = conversationMarkdown('t', [{ role: 'assistant', content: '<think>x</think>答案' }])
  assert.ok(md.includes('答案') && !md.includes('think'))
})
