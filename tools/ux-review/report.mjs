// 产品体验评审：把 results.json 渲染成报告草稿（Markdown）。
// 草稿只包含脚本观测到的事实与自动检查结果；分数与问题清单由评审者看截图后填写（README 第 3、4 节）。
// 报告里不出现被评审实例的地址、端口或任何口令。
// v4 P0：加维度 H（可发现性）、I（AI 可核对），场景状态（页面尚未上线 / 未配置模型 / 未观察），
// 帮助条目、AI 卡片标记、设置页保存按钮与原生文件框、每次导航的外壳请求数与首屏 API 数。
// 旧版 results.json（没有这些字段）照常能渲染。
// v5 W0：每页解释性小字与 F 角标（7.2 节第 1、2 条）、7.2 节其余检查、顶栏计数、U 场景每一步的状态。
// v6 W0：v6 方案 7.2 节的检查（来源标签、禁用词、策略卡、整页高度与面板数、调仓预览）与 V 场景每一步的状态。
import { DIMENSIONS, SMALL_TEXT, STATUS_LABEL, STEP_LABEL, V6_FORBIDDEN, V6_LIMITS, autoFindingSeverity, formatFIds, v6PageKind } from './checks.mjs'

const PHASE_LABEL = { pre: '盘前', intraday: '盘中', midday: '午休', post: '盘后', closed: '休市', any: '任意', both: '盘中 + 盘后' }
const HELP_LABEL = { 'not-wired': '未接入', none: '无面板', ok: '全覆盖', partial: '部分' }

function helpCell(checks) {
  const helps = checks.map((ch) => ch.help).filter(Boolean)
  if (!helps.length) return '—'
  if (helps.every((x) => x.status === 'not-wired' || x.status === 'none')) return helps.some((x) => x.status === 'not-wired') ? '未接入' : '—'
  const total = helps.reduce((n, x) => n + x.total, 0)
  const covered = helps.reduce((n, x) => n + x.covered, 0)
  return `${covered}/${total}`
}

function statusCell(r) {
  const kinds = Array.from(new Set((r.status ?? []).map((s) => s.kind)))
  return kinds.map((k) => STATUS_LABEL[k] ?? k).join('、') || '—'
}

export function renderReport(run) {
  const lines = []
  const push = (...xs) => lines.push(...xs)
  push(`# 体验评审报告草稿（${run.startedAtShanghai} 北京时间）`, '')
  push(`- 时段：${PHASE_LABEL[run.marketPhase] ?? run.marketPhase}；视口 ${run.viewport}；主题 ${run.themes.join('、')}；${run.fresh ? '空库新部署实例' : '常规实例'}；${run.allowWrite ? '允许写入' : '只读'}`)
  if (run.target) push(`- 被评审版本：${run.target}`)
  if (run.aiStub) push('- AI 接口指向回放桩（tools/ux-review/ai-stub.py，样本在 fixtures/ai）；模型相关结论只代表样本内容，不代表真实模型')
  push('- 分数与问题清单由评审者填写；下面只有脚本观测到的事实。', '')

  const c = run.completeness
  if (c) {
    push('## 数据完整度（评审前置条件，README 第 2 节）', '')
    push('| 数据域 | 状态 | 最新日期 | 覆盖 |', '|---|---|---|---|')
    for (const d of c.domains ?? []) push(`| ${d.name} | ${d.status} | ${d.latest || '—'} | ${d.covered}/${d.total} |`)
    const core = c.coreMetrics ?? []
    if (core.length) {
      const ok = core.filter((m) => m.behind === 0).length
      push('', `核心与日线指标：${ok}/${core.length} 项最新；缺失或落后：${core.filter((m) => m.behind !== 0).map((m) => m.name).join('、') || '无'}`)
    }
    if (c.stocks) push(`个股 ${c.stocks.stocks} 只（有日线 ${c.stocks.withBars} 只），场内基金 ${c.stocks.funds} 只`)
    if (c.overview) push(`打分：${c.overview.date}，温度 ${c.overview.tS ?? '空'}，估值档 ${c.overview.tier || '空'}，仓位 ${c.overview.position ?? '空'}`)
    push(`自选：${c.watchCount ?? '未知'} 只`)
    if (c.aiConfigured != null) push(`AI 模型：${c.aiConfigured ? '已配置' : '未配置模型（AI 场景按规则版验收）'}`)
    push('')
  }

  push('## 汇总', '')
  push('| 场景 | 主题 | 适用维度 | 状态 | 点击 | 首屏三块 | 裸代码 | 0 墙 | 原始错误串 | 帮助条目 | AI 卡片未标注 | 设置页问题 | 通知遮挡 | 外壳请求（最多） | 截图数 | 分数 |',
    '|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|')
  for (const r of run.results) {
    const sum = (key) => r.checks.reduce((n, ch) => n + (ch[key] ?? []).length, 0)
    const first = r.firstScreen ? (r.firstScreen.pass ? '通过' : `缺 ${r.firstScreen.missing.join('、')}`) : '—'
    const shellMax = (r.requests ?? []).reduce((n, q) => Math.max(n, q.shell), -1)
    push(`| ${r.id} | ${r.theme} | ${(r.dims ?? []).join('') || '—'} | ${statusCell(r)} | ${r.clicks} | ${first} | ${sum('bareCodes')} | ${sum('zeroWalls')} | ${sum('rawErrors')} | ${helpCell(r.checks)} | ${sum('aiUnmarked')} | ${sum('settings')} | ${sum('notifyOverlap')} | ${shellMax < 0 ? '—' : shellMax} | ${r.shots.length} | 待评 |`)
  }
  push('')
  push(`维度：${Object.entries(DIMENSIONS).map(([k, v]) => `${k} ${v}`).join('，')}（H、I 为 v4 新增，见 README 第 3 节）。`)
  push('状态不为空的场景：页面尚未上线、未配置模型的部分不打分；未观察的维度不打分，写“需盘中复跑”。', '')
  renderV5Summary(run, push)
  renderV6Summary(run, push)

  for (const r of run.results) {
    push(`## ${r.id} ${r.title}（${r.theme}）`, '')
    push(`- 时段：${PHASE_LABEL[r.phase] ?? r.phase}；通过标准：${r.pass}`)
    if (r.dims?.length) push(`- 适用维度：${r.dims.map((d) => `${d} ${DIMENSIONS[d] ?? ''}`).join('、')}`)
    for (const s of r.status ?? []) push(`- ${STATUS_LABEL[s.kind] ?? s.kind}：${s.text}`)
    push(`- 用时 ${r.seconds} 秒，点击 ${r.clicks} 次${r.error ? `；脚本出错：${r.error}` : ''}`, '')
    push('步骤与观测：', '')
    for (const s of r.steps) push(`- ${s.text}`)
    if (r.clues?.length) {
      push('', '维度线索：', '')
      for (const cl of r.clues) push(`- ${cl.dim} ${DIMENSIONS[cl.dim] ?? ''}：${cl.text}`)
    }
    if (r.requests?.length) {
      push('', '每次导航的请求（外壳 / API / 长连接）：', '')
      for (const q of r.requests) push(`- ${q.label}（${q.hash || '—'}）：外壳 ${q.shell}${q.shell > 1 && q.shellByPath ? `（${Object.keys(q.shellByPath).map((p) => p.replace('/api/', '')).join('、')}）` : ''}${q.pageOwn ? `（另有页面自身请求落在外壳路径 ${q.pageOwn} 个）` : ''}、API ${q.api}、长连接 ${q.stream}${q.duplicates?.length ? `；外壳重复：${q.duplicates.map((p) => p.replace('/api/', '')).join('、')}` : ''}`)
    }
    const findings = []
    if (r.firstScreen && !r.firstScreen.pass) findings.push(`[${autoFindingSeverity('firstScreen')}] 首屏缺 ${r.firstScreen.missing.join('、')}`)
    for (const ch of r.checks) {
      for (const b of ch.bareCodes ?? []) findings.push(`[${autoFindingSeverity('bareCode')}] 裸代码 ${b.code} @ ${b.where}（${ch.label}）：${b.sample}`)
      for (const p of ch.pendingNames ?? []) findings.push(`[${autoFindingSeverity('pendingName')}] 名称同步中 ${p.code} @ ${p.where}（${ch.label}）`)
      for (const z of ch.zeroWalls ?? []) findings.push(`[${autoFindingSeverity('zeroWall')}] 0 墙 @ 表格「${z.where}」（${ch.label}）：${z.zeroCells}/${z.numericCells} 个数值单元格为 0 或“—”`)
      for (const z of ch.zeroRows ?? []) findings.push(`[${autoFindingSeverity('zeroRow')}] 整行为 0 @ 表格「${z.where}」（${ch.label}）：${z.zeroRows} 行`)
      for (const e of ch.rawErrors ?? []) findings.push(`[${autoFindingSeverity('rawError')}] 原始错误串「${e.key}」（${ch.label}）：…${e.snippet}…`)
      for (const j of ch.rawJson ?? []) findings.push(`[${autoFindingSeverity('rawJson')}] 原始 JSON（${ch.label}）：${j.snippet}`)
      for (const a of ch.aiUnmarked ?? []) findings.push(`[${autoFindingSeverity('aiUnmarked')}] AI 卡片既没有引用也没标“规则摘要” @ ${a.where}（${ch.label}）：${a.sample}`)
      for (const s of ch.settings ?? []) {
        findings.push(s.kind === 'multiSave'
          ? `[${autoFindingSeverity('multiSave')}] 设置分组「${s.group}」有 ${s.count} 个保存按钮（${ch.label}）：${s.sample}`
          : `[${autoFindingSeverity('nativeFile')}] ${s.sample}（${ch.label}）`)
      }
      for (const n of ch.notifyOverlap ?? []) findings.push(`[${autoFindingSeverity('notifyOverlap')}] 悬浮通知（${n.notice === 'notification-collapsed' ? '“还有 N 条”小条' : '卡片'}）盖住「${n.covered}」（${ch.label}）`)
      for (const f of v5Findings(ch)) findings.push(f)
      for (const f of v6Findings(ch)) findings.push(f)
      if (ch.help?.status === 'partial') findings.push(`[${autoFindingSeverity('helpMissing')}] 面板缺帮助条目（${ch.label}）：${ch.help.missing.join('、')}`)
    }
    for (const q of r.requests ?? []) {
      for (const f of q.findings ?? []) findings.push(`[${autoFindingSeverity(f.kind)}] ${f.text}（${q.label}）`)
    }
    if (findings.length) {
      push('', '自动检查发现：', '')
      const shown = findings.slice(0, 30)
      for (const f of shown) push(`- ${f}`)
      if (findings.length > shown.length) push(`- 另有 ${findings.length - shown.length} 条，见 results.json`)
    }
    if (r.v5Steps?.length) {
      push('', '场景步骤：', '', '| 状态 | 看什么 | 观测 |', '|---|---|---|')
      for (const st of r.v5Steps) push(`| ${STEP_LABEL[st.status] ?? st.status} | ${cell(st.label)} | ${cell(st.text) || '—'} |`)
    }
    const helpStates = r.checks.filter((ch) => ch.help && ch.help.status !== 'none').map((ch) => `${ch.label} ${HELP_LABEL[ch.help.status]}${ch.help.total ? `（${ch.help.covered}/${ch.help.total}）` : ''}`)
    if (helpStates.length) push('', `帮助条目：${helpStates.join('；')}`)
    push('', `截图：${r.shots.map((s) => `\`${s}\``).join('、') || '无'}`, '')
  }
  return `${lines.join('\n')}\n`
}

// ---------------------------------------------------------------------------
// v5 W0：7.2 节检查的汇总（每页小字与 F 角标、顶栏、U 场景步骤统计）。旧 results.json 没有这些字段时整段不出现。
// ---------------------------------------------------------------------------

const cell = (text) => String(text ?? '').replace(/\|/g, '/').replace(/\s+/g, ' ').trim()

/** 一次检查的 v5 发现（写进每个场景的“自动检查发现”）。 */
function v5Findings(ch) {
  const v5 = ch.v5
  if (!v5) return []
  const out = []
  const sev = autoFindingSeverity
  if (!ch.scoped && !v5.smallText.pass) out.push(`[${sev('smallText')}] 首屏解释性小字 ${v5.smallText.firstScreen} 条，超过 ${v5.smallText.limit}（${ch.label}）`)
  if (v5.fBadges.count) out.push(`[${sev('fBadge')}] 可见 F 角标 ${v5.fBadges.count} 个：${formatFIds(v5.fBadges.ids)}（${ch.label}）`)
  for (const m of v5.nameCode.missingName) out.push(`[${sev('nameCode')}] 有代码没名称 ${m.code} @ ${m.where}（${ch.label}）：${m.sample}`)
  for (const m of v5.nameCode.missingCode) out.push(`[${sev('nameCode')}] 有名称没代码 @ ${m.where}（${ch.label}）：${m.sample}`)
  for (const c of v5.nameCode.canvas) out.push(`[${sev('nameCode')}] 图表坐标轴只有代码 @ 「${c.where}」（${ch.label}）：${c.codes.join('、')}`)
  for (const b of v5.placeholders) out.push(`[${sev('placeholderBlock')}] 满屏 0 和 — @ 「${b.where}」（${ch.label}）：${b.bad}/${b.values} 个值格子是 0 或“—”`)
  for (const e of v5.emptyTall) out.push(`[${sev('emptyTall')}] 空状态高 ${e.height}px（>160）@ ${e.where}（${ch.label}）：${e.text}`)
  for (const n of v5.subnavSingle) out.push(`[${sev('subnavSingle')}] 只有一页的工作区出现二级导航「${n.label}」（${ch.label}）`)
  for (const o of v5.occlusion.hits) out.push(`[${sev('occlusion')}] 紧急资讯（${o.notice}）盖住「${o.covered}」（${ch.label}）`)
  return out
}

/** 每页一行：优先取全站普查（CENSUS）的检查；没跑普查时按页面地址汇总各场景里的整页检查。 */
export function pageRows(run) {
  const rows = []
  const census = (run.results ?? []).filter((r) => r.id === 'CENSUS')
  const source = census.length ? census : (run.results ?? [])
  const seen = new Map()
  for (const r of source) {
    for (const ch of r.checks ?? []) {
      if (!ch.v5 || ch.scoped) continue
      const page = census.length ? ch.label : (ch.hash || ch.label).split('?')[0]
      const key = `${page}|${r.theme}`
      const row = { page, theme: r.theme, hash: ch.hash ?? '', v5: ch.v5, bareCodes: (ch.bareCodes ?? []).length }
      if (seen.has(key)) rows[seen.get(key)] = row
      else { seen.set(key, rows.length); rows.push(row) }
    }
  }
  return rows
}

function renderV5Summary(run, push) {
  const rows = pageRows(run)
  const bars = (run.results ?? []).flatMap((r) => (r.topBars ?? []).map((b) => ({ ...b, theme: r.theme })))
  const steps = (run.results ?? []).filter((r) => r.v5Steps?.length)
  if (!rows.length && !bars.length && !steps.length) return
  push('## v5 自动检查（方案 7.2）', '')
  if (rows.length) {
    push('### 每页解释性小字与 F 角标', '')
    push(`口径：文本块 = 同一个块级祖先（display 不是 inline / contents）下的直接可见文字；小字 = 块里至少一半的字字号 ≤12px，且块长度（去空白）≥${SMALL_TEXT.minLen} 字。`
      + '“README 口径”只按这两条数，和截图 README 的脚本统计（今日 71、信号战绩 66、持仓 44、数据健康 86）同口径，只作对照。'
      + '“解释性小字”（7.2 节门槛口径）再排除表格（含表头）与 role=grid/row/cell、证券名（data-sec、.sec、指向看盘的链接）、按钮与标签页等控件、提示浮层、pre/code、资讯条目与详情、悬浮通知、AI / 规则摘要正文，'
      + `并把汉字少于 ${SMALL_TEXT.minHan} 个且英文单词少于 ${SMALL_TEXT.minWords} 个的块、以及“键 值”数据行（每段汉字 ≤4 个且数字不少于汉字段数，如“涨停 64 · 跌停 28 · 炸板率 32%”）按“数据”排除。首屏 = 滚动条在顶部时块的顶部在视口内。`
      + `门槛：首屏 ≤${SMALL_TEXT.limit}，数据健康页 ≤${SMALL_TEXT.dataHealthLimit}。“像白名单”是首屏里写着过期、缺失、模拟、休市、不构成投资建议这类常驻白名单内容的条数（只统计，不从计数里减）。`, '')
    push('F 角标：可见、文字正好是 F12 或 [F12] 的元素（“依据”证据表里的编号不算），加上正文里漏成纯文字的 [F12]。', '')
    push('| 页面 | 主题 | 首屏解释性小字（门槛） | 整页解释性小字 | README 口径 整页 / 首屏 | 其中像白名单 | F 角标（编号） | 名称 + 代码问题 | 满屏 0 和 — | 空状态 >160px | 单页二级导航 |',
      '|---|---|---|---|---|---|---|---|---|---|---|')
    for (const row of rows) {
      const v = row.v5
      const st = v.smallText
      const fb = v.fBadges
      push(`| ${cell(row.page)} | ${row.theme} | ${st.firstScreen}（≤${st.limit}）${st.pass ? '' : ' ✗'} | ${st.page} | ${st.raw.page} / ${st.raw.firstScreen} | ${st.whitelist} | ${fb.count}${fb.ids.length ? `（${formatFIds(fb.ids)}）` : ''} | ${v.nameCode.total} | ${v.placeholders.length} | ${v.emptyTall.length}${v.emptySource === 'empty-class' && v.empties ? '（按 .empty）' : ''} | ${v.subnavSingle.length} |`)
    }
    push('')
    const hookless = rows.filter((row) => !row.v5.nameCode.canvasHook)
    if (hookless.length) push(`图表坐标轴没有读到（画布文字钩子没装上）：${hookless.map((row) => row.page).join('、')}`, '')
    const secSources = Array.from(new Set(rows.map((row) => row.v5.nameCode.secSource).filter((x) => x && x !== 'none')))
    push(`名称 + 代码的证券行来源：${secSources.map((x) => (x === 'data-sec' ? 'data-sec（v5 约定）' : '.sec（现状 SecName，v5 的 data-sec 尚未接入）')).join('、') || '—'}；问题数 = 证券行缺名称或缺代码 + 图表坐标轴只有代码 + 旧口径裸代码。`, '')
    const samples = rows.filter((row) => row.v5.smallText.items.length).slice(0, 12)
    if (samples.length) {
      push('首屏解释性小字样本（每页最多 5 条，完整列表见 results.json）：', '')
      const done = new Set()
      for (const row of samples) {
        if (done.has(row.page)) continue
        done.add(row.page)
        push(`- ${cell(row.page)}：${row.v5.smallText.items.slice(0, 5).map((i) => `「${cell(i.text)}」`).join('')}`)
      }
      push('')
    }
  }
  if (bars.length) {
    push('### 顶栏（5.1、5.2 节）', '')
    push('| 主题 | 宽度 | 一级导航文字项 | 右侧控件（不含搜索） | 结论 |', '|---|---|---|---|---|')
    for (const b of bars) push(`| ${b.theme} | ${b.width ?? '—'} | ${(b.nav ?? []).length}：${cell((b.nav ?? []).join(' '))} | ${(b.controls ?? []).length}：${cell((b.controls ?? []).join('；'))} | ${b.notLive?.length ? `W2 标记 ${b.notLive.join('、')} 未上线，按现状结构量；` : ''}${b.pass ? '符合' : cell((b.findings ?? []).join('；'))} |`)
    push('')
  }
  if (steps.length) {
    push('### 场景步骤统计（v5 的 U、v6 的 V）', '')
    push('| 场景 | 主题 | 通过 | 未通过 | 未上线 | 未观察 | 观测 | 分数 |', '|---|---|---|---|---|---|---|---|')
    for (const r of steps) {
      const n = (k) => r.v5Steps.filter((st) => st.status === k).length
      push(`| ${r.id} | ${r.theme} | ${n('pass')} | ${n('fail')} | ${n('not-live')} | ${n('not-observed')} | ${n('info')} | 待评 |`)
    }
    push('')
  }
}

// ---------------------------------------------------------------------------
// v6 W0：方案 7.2 节的 v6 检查（来源标签、禁用词、策略卡、整页高度与面板数、调仓预览）。旧 results.json 没有时整段不出现。
// ---------------------------------------------------------------------------

/** 一次检查的 v6 发现（写进每个场景的“自动检查发现”）。 */
function v6Findings(ch) {
  const v6 = ch.v6
  if (!v6) return []
  const out = []
  const sev = autoFindingSeverity
  for (const m of v6.evidence.missing) out.push(`[${sev('evidenceLabel')}] ${m.kind === 'backtest' ? '回测' : '上线'}数字所在列头或卡片里没有“${m.need}”（${ch.label}）：${m.sample}`)
  for (const m of v6.evidence.mixed) out.push(`[${sev('evidenceMixed')}] 回测和上线放在同一格（${ch.label}）：${m.text}`)
  if (v6.forbidden.total) out.push(`[${sev('forbiddenWord')}] 禁用词 ${v6.forbidden.total} 处：${Object.entries(v6.forbidden.words).map(([w, n]) => `${w}×${n}`).join('、')}（${ch.label}）`)
  for (const c of v6.cards.issues) out.push(`[${sev('strategyCard')}] 策略卡「${c.name || c.key}」缺 ${c.lack.join('、')}（${ch.label}）`)
  if (!ch.scoped) for (const f of v6.size.findings) out.push(`[${sev('pageSize')}] ${f}（${ch.label}）`)
  for (const p of v6.preview.issues) out.push(`[${sev('rebalancePreview')}] 调仓预览缺 ${p.lack.join('、')}（${ch.label}）`)
  return out
}

/** 每页一行的 v6 度量：同一页面 × 主题只留最后一次整页检查。 */
export function v6PageRows(run) {
  const rows = []
  const seen = new Map()
  for (const r of run.results ?? []) {
    for (const ch of r.checks ?? []) {
      if (!ch.v6 || ch.scoped) continue
      const key = `${ch.hash || ch.label}|${r.theme}`
      const row = { scenario: r.id, label: ch.label, hash: ch.hash ?? '', theme: r.theme, v6: ch.v6 }
      if (seen.has(key)) rows[seen.get(key)] = row
      else { seen.set(key, rows.length); rows.push(row) }
    }
  }
  return rows
}

function renderV6Summary(run, push) {
  const rows = v6PageRows(run)
  if (!rows.length) return
  push('## v6 自动检查（方案 7.2）', '')
  push(`口径（README 第 8c 节）：整页高 = 1440 宽下滚动到底后的文档高度；面板数先认 data-ux-panel，没有时取最外层、高度 ≥24px 的 .panel / section / article / role=region / data-ux-block（页头、导航、对话框除外；包着 2 个以上 .panel 的布局外壳往里拆），同一容器里并排、高度 ≤140px 的小卡片合成 1 块。`
    + `禁用词（${V6_FORBIDDEN.join('、')}）只在策略、持仓两个工作区数。门槛：持仓分段 ≤${V6_LIMITS.holdings.height}px 且 ≤${V6_LIMITS.holdings.panels} 个面板，策略跟踪 ≤${V6_LIMITS.follow.height}px，复盘 ≤${V6_LIMITS.review.height}px，信号表现 ≤${V6_LIMITS.signals.height}px。`, '')
  push('| 页面 | 地址 | 主题 | 整页高（门槛） | 面板数（门槛） | 禁用词 | 来源标签（缺字 / 混放） | 策略卡（缺项） | 调仓预览（缺项） |', '|---|---|---|---|---|---|---|---|---|')
  for (const row of rows) {
    const v = row.v6
    const lim = v.size.limits ?? {}
    const words = v.forbidden.skipped ? '不适用' : `${v.forbidden.total}${v.forbidden.total ? `（${Object.entries(v.forbidden.words).map(([w, n]) => `${w}×${n}`).join('、')}）` : ''}`
    push(`| ${cell(row.label)} | \`${cell(row.hash)}\` | ${row.theme} | ${v.size.height}${lim.height ? `（≤${lim.height}）${v.size.height > lim.height ? ' ✗' : ''}` : ''} | ${v.panels.count}${v.panels.source === 'marked' ? ' 按标记' : ''}${lim.panels ? `（≤${lim.panels}）${v.panels.count > lim.panels ? ' ✗' : ''}` : ''} | ${words} | ${v.evidence.total ? `${v.evidence.total}（${v.evidence.missing.length} / ${v.evidence.mixed.length}）` : '—'} | ${v.cards.total ? `${v.cards.total}（${v.cards.issues.length}）` : '—'} | ${v.preview.total ? `${v.preview.total}（${v.preview.issues.length}）` : '—'} |`)
  }
  push('')
  const listed = rows.filter((row) => v6PageKind(row.hash) === 'holdings').slice(0, 1)
  for (const row of listed) {
    push(`持仓页面板清单（${row.theme}，${row.v6.panels.count} 个）：${row.v6.panels.panels.map((p) => `${cell(p.label)}@${p.top}`).join('；')}`, '')
  }
  const samples = rows.filter((row) => row.v6.forbidden.samples?.length).slice(0, 4)
  for (const row of samples) push(`禁用词上下文（${cell(row.label)}）：${row.v6.forbidden.samples.slice(0, 4).map((x) => `「${cell(x)}」`).join('')}`)
  if (samples.length) push('')
}

// ---------------------------------------------------------------------------
// v4 P0：perf.mjs 的报告（S18）。只写页面键、访问方式与版本说明，不写地址。
// ---------------------------------------------------------------------------
const MODE_LABEL = { cold: '冷（无缓存）', warm: '热（缓存命中）' }
const fmt = (x, unit = '') => (x == null ? '—' : `${x}${unit}`)
const pair = (m, unit = '') => (m ? `${fmt(m.median, unit)} / ${fmt(m.p75, unit)}` : '—')

export function renderPerfReport(run) {
  const lines = []
  const push = (...xs) => lines.push(...xs)
  const labelOf = Object.fromEntries((run.pages ?? []).map((p) => [p.key, p.label]))
  push(`# 首屏性能（${run.startedAtShanghai} 北京时间）`, '')
  push(`- 访问方式：${run.access}；已登录；视口 1440×900；冷 / 热上下文各 ${run.rounds} 轮，按页面交替`)
  push(`- 时段：${PHASE_LABEL[run.marketPhase] ?? run.marketPhase}${run.target ? `；被测版本：${run.target}` : ''}`)
  push('- 每格为“中位数 / P75”，单位毫秒；字节为传输体积（缓存命中计 0）。TLS 握手只在新建连接时有意义（复用连接记 0，取不到记“—”）。', '')
  push('| 页面 | 上下文 | 轮数 | DOMContentLoaded | 关键区块可见 | 网络空闲 | 请求数 | 传输 KB | 外壳请求 | 首屏 API | index.html TTFB | TLS 握手 | 协议 |',
    '|---|---|---|---|---|---|---|---|---|---|---|---|---|')
  for (const row of run.summary ?? []) {
    push(`| ${labelOf[row.page] ?? row.page} | ${MODE_LABEL[row.mode] ?? row.mode} | ${row.rounds} | ${pair(row.dcl)} | ${pair(row.key)}${row.key?.missing ? `（${row.key.missing} 轮未出现）` : ''} | ${pair(row.idle)} | ${pair(row.requests)} | ${pair(row.kb)} | ${pair(row.shell)} | ${pair(row.api)} | ${pair(row.ttfb)} | ${pair(row.tls)} | ${(row.protocols ?? []).join('、') || '—'} |`)
  }
  const skipped = (run.samples ?? []).filter((s) => s.skipped)
  const errors = (run.samples ?? []).filter((s) => s.error)
  if (skipped.length) push('', `跳过：${Array.from(new Set(skipped.map((s) => `${labelOf[s.page] ?? s.page} ${s.skipped}`))).join('；')}`)
  if (errors.length) push('', `出错的样本：${errors.map((s) => `${labelOf[s.page] ?? s.page}/${s.mode}/第 ${s.round} 轮：${s.error}`).join('；')}`)
  push('', '## 对照方案 10.4 目标值（P75）', '')
  if (!(run.targets ?? []).length) push('- 没有可对照的数据')
  for (const t of run.targets ?? []) push(`- ${t.pass ? '达标' : '**未达标**'}：${t.text}`)
  push('')
  return `${lines.join('\n')}\n`
}
