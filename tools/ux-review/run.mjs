#!/usr/bin/env node
// V0 产品体验评审：场景脚本入口。用法见 tools/ux-review/README.md 第 7 节。
//
// 环境变量：
//   PLAYWRIGHT_DIR   必填，playwright 的临时安装目录（其中有 node_modules/playwright），不进仓库依赖
//   MT_BASE_URL      必填，被评审实例的地址（经 SSH 隧道转发到本机的地址）
//   MT_PASSWORD      登录口令；只在内存中使用，不写入任何输出（与 MT_SESSION 二选一）
//   MT_SESSION       已登录的会话（mt_session cookie 的值）。在共享主实例上评审时用它：口令只经管道喂给 curl 换会话，
//                    不进本进程的环境变量；给了它就不再登录
//   MT_SETUP_TOKEN   可选，空库实例首次初始化口令时使用（同样不落盘）
//   UX_OUT_DIR       输出目录（默认系统临时目录下的 mt-ux-review-<时间>）
//   UX_SCENARIOS     要跑的场景，逗号分隔（默认 S1–S25，UX_FRESH=1 时默认只跑 S7）；小写 v4 / v5 / v6（或 suite:v6）是整套：
//                    v4 = S1–S25，v5 = U1–U13 加全站普查 CENSUS，v6 = V1–V14；all 表示全部。大写 V4 是单个场景 V4
//   UX_THEMES        dark,light（默认两套都跑）
//   UX_VIEWPORT      1440x900（默认）
//   UX_CODE          看盘场景用的证券代码（默认 600519）
//   UX_FRESH         1 表示被评审实例是空库新部署（S7）
//   UX_S7_MINUTES    S7 观察时长，默认 5
//   UX_ALLOW_WRITE   1 时才执行会写入的步骤（一键修复、模拟盘调仓、S23/S24 插件安装升级回滚，后者还要 MT_PASSWORD）；默认只读
//   UX_HEADED        1 时显示浏览器窗口
//   UX_TARGET_LABEL  被评审版本的说明（例如镜像标签 main-86fc8a3），写进报告开头；不要写地址
//   UX_PERF_JSON     perf.mjs 输出的 perf.json 路径；S18 用它对照方案 10.4 的目标值
//   UX_US_CODES      S20 美股看盘要看的代码，逗号分隔（默认 QQQ,SPX）
//   UX_BLOCK_AI      1 时拦掉所有会触发模型的请求（/api/ai/ 和首页聚合 /api/home/bundle）。在共享主实例上跑时必须打开：打开看盘页、云图会自动请求 AI 摘要，真的调用模型
//                    （共享主实例的三条规则见 tools/ux-review/README.md 第 7 节：只走回环地址、一次登录复用并注销、拦掉模型请求）
//   UX_AI_STUB       1 表示被评审实例的 AI 接口指向 tools/ux-review/ai-stub.py 回放桩（V7、V8 才会按样本原话调模型接口）
import { createRequire } from 'node:module'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import {
  CODE_SOURCE, STATUS_LABEL, STEP_LABEL, classifyApiRequests, evaluateFirstScreen, evaluatePerfTargets, evaluateTopBar, formatFIds, marketPhase,
  readOnlyBlock, triggersModel, requestBudgetFindings, runPageChecks, runV6Checks, shanghaiParts, shanghaiStamp,
} from './checks.mjs'
import { detectFirstScreenBlocks, extractPage, extractTopBar, extractV5, extractV6, installCanvasTextHook } from './extract.mjs'
import { SCENARIOS, resolveScenarioIds } from './scenarios.mjs'
import { renderReport } from './report.mjs'

const env = process.env
function required(name) {
  const value = env[name]
  if (!value) {
    console.error(`缺少环境变量 ${name}（见 tools/ux-review/README.md 第 7 节）`)
    process.exit(2)
  }
  return value
}

const PLAYWRIGHT_DIR = resolve(required('PLAYWRIGHT_DIR'))
const BASE = required('MT_BASE_URL').replace(/\/+$/, '')
const SESSION = env.MT_SESSION || ''
const PASSWORD = SESSION ? '' : required('MT_PASSWORD')
const FRESH = env.UX_FRESH === '1'
const ALLOW_WRITE = env.UX_ALLOW_WRITE === '1'
const [VW, VH] = (env.UX_VIEWPORT || '1440x900').split('x').map(Number)
const THEMES = (env.UX_THEMES || 'dark,light').split(',').map((s) => s.trim()).filter(Boolean)
const WANTED = resolveScenarioIds(env.UX_SCENARIOS || (FRESH ? 'S7' : 'v4'))
const OUT = resolve(env.UX_OUT_DIR || join(tmpdir(), `mt-ux-review-${shanghaiStamp()}`))
const CODE = env.UX_CODE || '600519'
const S7_MINUTES = Number(env.UX_S7_MINUTES || 5)
const AI_STUB = env.UX_AI_STUB === '1'
const BLOCK_AI = env.UX_BLOCK_AI === '1'
// v4 P0：S18 读 perf.mjs 的结果（perf.json）对照方案 10.4 的目标值；不提供时 S18 只记线索。
const PERF = (() => {
  if (!env.UX_PERF_JSON) return null
  try {
    return evaluatePerfTargets(JSON.parse(readFileSync(resolve(env.UX_PERF_JSON), 'utf8')).summary)
  } catch (err) {
    console.error(`读取 UX_PERF_JSON 失败：${String(err?.message || err).split('\n')[0]}`)
    return null
  }
})()

const require = createRequire(join(PLAYWRIGHT_DIR, 'package.json'))
const { chromium } = require('playwright')

// ---------------------------------------------------------------------------
// 每个场景 × 主题一个 Session
// ---------------------------------------------------------------------------
class Session {
  constructor(page, scenario, theme) {
    this.page = page
    this.scenario = scenario
    this.theme = theme
    this.code = CODE
    this.fresh = FRESH
    this.allowWrite = ALLOW_WRITE
    // 插件安装、升级、回滚要再输一次管理员口令（S23、S24）；只在临时容器上用 MT_PASSWORD 登录时有值，用 MT_SESSION 时为空。
    this.password = ALLOW_WRITE ? PASSWORD : ''
    this.s7Minutes = S7_MINUTES
    this.aiStub = AI_STUB
    // 本轮是不是第一个主题（V7：第二个主题那一轮全命中缓存，用量不判）
    this.firstTheme = theme === THEMES[0]
    this.viewport = { width: VW, height: VH }
    this.perf = PERF
    this.clicks = 0
    this.steps = []
    this.shots = []
    this.checks = []
    this.firstScreenResult = null
    this.seq = 0
    // v4 P0：场景状态（页面尚未上线 / 未配置模型 / 未观察）、维度线索、每次导航的请求统计。
    this.status = []
    this.clues = []
    this.requests = []
    this.navUrls = []
    // v5 W0：每一步的状态（通过 / 未通过 / 未上线 / 未观察 / 观测）与顶栏计数。
    this.v5Steps = []
    this.topBars = []
    page.on('request', (req) => this.navUrls.push(req.url()))
  }

  /**
   * v5 场景的一步：status 取 checks.mjs 的 STEP_LABEL 键。“未上线”只记录，不让场景失败；
   * 同时写进步骤列表，报告里按场景列出。
   */
  record(status, label, text = '') {
    this.v5Steps.push({ status, label, text })
    this.steps.push({ type: 'v5', text: `【${STEP_LABEL[status] ?? status}】${label}${text ? `：${text}` : ''}` })
    if (status === 'not-live' && !this.status.some((x) => x.kind === 'not-live' && x.text === label)) this.status.push({ kind: 'not-live', text: label })
  }

  /** 顶栏控件计数（7.2 节第 3 条）：在当前宽度量一次；widths 里的其他宽度临时改视口再量，量完恢复。 */
  async topBar(widths = [], expect = {}) {
    const results = []
    const measure = async () => {
      const bar = await this.page.evaluate(extractTopBar).catch(() => ({ found: false }))
      return evaluateTopBar(bar, expect)
    }
    results.push(await measure())
    for (const [w, hgt] of widths) {
      await this.page.setViewportSize({ width: w, height: hgt })
      await this.page.waitForTimeout(800)
      results.push(await measure())
    }
    if (widths.length) {
      await this.page.setViewportSize(this.viewport)
      await this.page.waitForTimeout(500)
    }
    for (const r of results) {
      this.topBars.push(r)
      this.steps.push({ type: 'check', text: `顶栏（${r.width ?? '—'} 宽）：文字项 ${r.nav?.length ?? 0}（${(r.nav ?? []).join(' ')}）、右侧控件 ${r.controls?.length ?? 0}${r.findings?.length ? `；${r.findings.join('；')}` : '；符合 5.1、5.2 节'}` })
    }
    return results
  }

  /** 标记场景状态（kind 取 checks.mjs 的 STATUS_LABEL 键），同时写进步骤。 */
  markStatus(kind, text) {
    if (!this.status.some((s) => s.kind === kind && s.text === text)) this.status.push({ kind, text })
    this.steps.push({ type: 'status', text: `【${STATUS_LABEL[kind] ?? kind}】${text}` })
  }

  /** 给评审者的维度线索（H 可发现性、I AI 可核对等），报告里按维度汇总。 */
  clue(dim, text) {
    this.clues.push({ dim, text })
    this.steps.push({ type: 'clue', text: `维度 ${dim}：${text}` })
  }

  /** 一次导航（goto / 点击）期间的 API 请求：外壳请求数与首屏 API 数。 */
  async recordRequests(label) {
    const hash = await this.page.evaluate(() => location.hash).catch(() => '')
    const stats = classifyApiRequests(this.navUrls)
    this.requests.push({ label, hash, api: stats.api, shell: stats.shell, pageOwn: stats.pageOwn, stream: stats.stream, shellByPath: stats.shellByPath, duplicates: stats.duplicates, findings: requestBudgetFindings(stats, { hash }) })
  }

  /** 以登录后的会话读一个只读接口（与页面共享 Cookie）。失败返回 null。 */
  async apiJSON(path) {
    try {
      const res = await this.page.request.get(`${BASE}${path}`)
      return res.ok() ? await res.json() : null
    } catch {
      return null
    }
  }

  /**
   * 以登录后的会话调一个接口（POST / PUT / DELETE），返回 { status, data }，网络失败时 status 为 0。
   * 只在场景明确需要时用：预览类接口（不带 confirm 的调仓预览、策略草稿）和 UX_ALLOW_WRITE=1 时的写入步骤。
   */
  async apiSend(method, path, body) {
    // 没开 UX_ALLOW_WRITE 时只放行不落库的预览类请求（checks.mjs 的 readOnlyBlock），防止场景写错把主实例写了。
    const blocked = ALLOW_WRITE ? null : readOnlyBlock(method, path, body)
    if (blocked) {
      this.note(`apiSend 拦下：${blocked}`)
      return { status: 0, data: { error: blocked } }
    }
    try {
      const res = await this.page.request.fetch(`${BASE}${path}`, { method, data: body ?? {}, timeout: 120000 })
      let data = null
      try { data = await res.json() } catch { data = null }
      return { status: res.status(), data }
    } catch (err) {
      return { status: 0, data: { error: String(err?.message || err).split('\n')[0].slice(0, 120) } }
    }
  }

  /** v6 W0：整页度量（高度、面板数、禁用词），不跑整套检查；场景里只需要数字时用。 */
  async metrics() {
    await this.scrollThrough()
    const v6 = await this.page.evaluate(extractV6, { scopeSelector: '' }).catch(() => undefined)
    const hash = await this.page.evaluate(() => location.hash)
    return v6 ? { hash, ...runV6Checks(v6, { hash }) } : null
  }

  /**
   * 打开一个 v4 新页面；落点不是该路由、或页面根标记不在时记“页面尚未上线”并返回 null（不让场景失败）。
   * roots：页面根的候选选择器（data-ux-block 优先，文字兜底）。
   */
  async gotoFeature(hash, roots, what) {
    const landed = await this.goto(hash)
    const base = hash.split('?')[0]
    const onRoute = landed === base || landed.startsWith(`${base}/`) || landed.startsWith(`${base}?`)
    const root = onRoute ? await this.find(roots, { timeout: 4000 }) : null
    if (!root) {
      this.markStatus('not-live', `${what}（打开 ${hash}${onRoute ? '，页面根标记不在' : `，实际落在 ${landed || '（空）'}`}）`)
      await this.shot('not-live')
      return null
    }
    return root
  }

  note(text) {
    this.steps.push({ type: 'note', text })
  }

  async goto(hash) {
    this.navUrls = []
    // 同一页面里再次 goto 只改 hash，浏览器不重新加载（相当于站内跳转），请求统计里分开标注。
    const inApp = this.page.url().split('#')[0] === `${BASE}/`
    await this.page.goto(`${BASE}/${hash}`, { waitUntil: 'domcontentloaded' })
    await this.settle()
    const landed = await this.page.evaluate(() => location.hash)
    this.steps.push({ type: 'goto', text: `打开 ${hash}${landed !== hash ? `，实际落在 ${landed}` : ''}` })
    await this.recordRequests(`${inApp ? '站内跳转到' : '打开'} ${hash}`)
    return landed
  }

  // 不用 networkidle：SSE 长连接会让它永远不触发。等可见文本稳定 1.5 秒且没有加载中标记。
  async settle(maxMs = 20000) {
    const deadline = Date.now() + maxMs
    let last = -1
    let stableSince = Date.now()
    while (Date.now() < deadline) {
      const state = await this.page.evaluate(() => {
        const text = document.body ? document.body.innerText : ''
        // 加载标记：aria-busy、带“加载/验证”标签的 role=status、转圈图标、骨架屏，以及加载中文案。
        const marks = Array.from(document.querySelectorAll('[aria-busy="true"],[role=status][aria-label*="加载"],[role=status][aria-label*="验证"],.animate-spin,[class*="skeleton"],.animate-pulse'))
          .filter((el) => el.getClientRects().length > 0)
        return { len: text.length, busy: marks.length + (/(正在加载|加载中…|计算中…|正在验证登录状态)/.test(text) ? 1 : 0) }
      }).catch(() => ({ len: -2, busy: 1 }))
      if (state.len !== last || state.busy) { last = state.len; stableSince = Date.now() }
      else if (Date.now() - stableSince >= 1500) return
      await this.page.waitForTimeout(300)
    }
  }

  // 依次尝试候选选择器，返回第一个可见的 locator。scroll=true 时先整页滚动一遍触发懒加载。
  async find(selectors, { timeout = 5000, scroll = false } = {}) {
    if (scroll) await this.scrollThrough()
    const deadline = Date.now() + timeout
    do {
      for (const sel of selectors) {
        const loc = this.page.locator(sel).first()
        if (await loc.isVisible().catch(() => false)) return loc
      }
      await this.page.waitForTimeout(300)
    } while (Date.now() < deadline)
    return null
  }

  async waitLoaded(locator, maxMs = 15000) {
    const deadline = Date.now() + maxMs
    while (Date.now() < deadline) {
      const text = await locator.innerText().catch(() => '')
      if (!/加载中|正在加载|采集中|正在获取/.test(text)) return
      await this.page.waitForTimeout(500)
    }
  }

  async click(locator, label) {
    await locator.scrollIntoViewIfNeeded().catch(() => {})
    this.navUrls = []
    await locator.click()
    this.clicks += 1
    await this.settle()
    const landed = await this.page.evaluate(() => location.hash)
    this.steps.push({ type: 'click', text: `第 ${this.clicks} 次点击：${label}（当前 ${landed}）` })
    await this.recordRequests(label)
  }

  // 页面主体（main）里是否有匹配的可见元素。只看 main：跨页面不关的抽屉、弹层里的同一条文字不算落地页内容。
  async textVisible(re) {
    const loc = this.page.locator('main').getByText(re).first()
    return loc.isVisible().catch(() => false)
  }

  // 链接所在条目（表格行、列表项、卡片）的文本，用于点击后在落地页上核对同一条内容。
  async itemText(locator) {
    return (await locator.evaluate((el) => {
      const item = el.closest('tr,li,[role=listitem],[role=row],article') || el.parentElement || el
      return item.innerText
    }).catch(() => '')).replace(/\s+/g, ' ').trim()
  }

  async blockText(key) {
    const loc = this.page.locator(`[data-ux-block="${key}"]`).first()
    if (!(await loc.count())) return null
    return (await loc.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
  }

  async scrollThrough() {
    await this.page.evaluate(async () => {
      const step = window.innerHeight * 0.8
      for (let y = 0; y < document.documentElement.scrollHeight; y += step) {
        window.scrollTo(0, y)
        await new Promise((r) => setTimeout(r, 350))
      }
    })
    await this.settle(15000)
  }

  // keepScroll：保留当前滚动位置（先把某处滚进视口再截整屏时用）。
  async shot(name, { fullPage = false, locator, keepScroll = false } = {}) {
    this.seq += 1
    const file = `${this.scenario.id}-${this.theme}-${String(this.seq).padStart(2, '0')}-${name}.png`
    const path = join(OUT, file)
    if (locator) await locator.screenshot({ path }).catch(async () => this.page.screenshot({ path }))
    else {
      if (!fullPage && !keepScroll) await this.page.evaluate(() => window.scrollTo(0, 0))
      await this.page.screenshot({ path, fullPage })
    }
    this.shots.push(file)
    return file
  }

  // 依次用每个主题截同一画面（只在 allThemes 场景里用），截完恢复本轮主题。
  async shotThemes(name, options) {
    const files = [await this.shot(name, options)]
    for (const alt of THEMES.filter((t) => t !== this.theme)) {
      await this.page.evaluate((t) => sessionStorage.setItem('mt-ux-theme', t), alt)
      await this.page.reload({ waitUntil: 'domcontentloaded' })
      await this.settle()
      const saved = this.theme
      this.theme = alt
      files.push(await this.shot(name, options))
      this.theme = saved
    }
    if (THEMES.length > 1) {
      await this.page.evaluate(() => sessionStorage.removeItem('mt-ux-theme'))
      await this.page.reload({ waitUntil: 'domcontentloaded' })
      await this.settle()
    }
    return files
  }

  async firstScreen() {
    await this.page.evaluate(() => window.scrollTo(0, 0))
    const blocks = await this.page.evaluate(detectFirstScreenBlocks)
    this.firstScreenResult = evaluateFirstScreen(blocks, VH)
    this.steps.push({ type: 'check', text: `首屏三块：${this.firstScreenResult.pass ? '全部可见' : `缺 ${this.firstScreenResult.missing.join('、')}`}` })
  }

  // 自动检查。scope 为 locator 时只看这一块；否则整页滚动一遍（触发懒加载）后检查整页。
  async check(label, scope, options = {}) {
    if (!scope) await this.scrollThrough()
    let scopeSelector = ''
    if (scope) {
      await scope.evaluate((root) => root.setAttribute('data-ux-scope-root', '1'))
      scopeSelector = '[data-ux-scope-root="1"]'
    }
    const snapshot = await this.page.evaluate(extractPage, { codeSource: CODE_SOURCE, scopeSelector })
    // v5 W0：小字、F 角标、名称 + 代码、满屏 0 和 —、空状态、二级导航、遮挡（方案 7.2）。提取失败不影响旧检查。
    snapshot.v5 = await this.page.evaluate(extractV5, { scopeSelector }).catch(() => undefined)
    // v6 W0：来源标签、禁用词、策略卡、整页高度与面板数、调仓预览（方案 7.2）。
    snapshot.v6 = await this.page.evaluate(extractV6, { scopeSelector }).catch(() => undefined)
    if (scope) await scope.evaluate((root) => root.removeAttribute('data-ux-scope-root')).catch(() => {})
    const hash = await this.page.evaluate(() => location.hash)
    const result = runPageChecks(snapshot, { ...options, hash })
    this.checks.push({ label, hash, scoped: !!scope, tables: snapshot.tables.length, ...result })
    const parts = [`裸代码 ${result.bareCodes.length}`, `名称同步中 ${result.pendingNames.length}`, `0 墙 ${result.zeroWalls.length}`, `原始错误串 ${result.rawErrors.length}`]
    const help = result.help
    parts.push(`帮助条目 ${help.status === 'not-wired' ? '未接入' : help.status === 'none' ? '无面板' : `${help.covered}/${help.total}`}`)
    if (result.aiCards.length) parts.push(`AI 卡片 ${result.aiCards.length}（未标注 ${result.aiUnmarked.length}）`)
    if (result.settings.length) parts.push(`设置页问题 ${result.settings.length}`)
    const v5 = result.v5
    if (v5) {
      parts.push(`解释性小字 首屏 ${v5.smallText.firstScreen}/${v5.smallText.limit}（整页 ${v5.smallText.page}；README 口径 ${v5.smallText.raw.page}）`)
      parts.push(`F 角标 ${v5.fBadges.count}${v5.fBadges.ids.length ? `（${formatFIds(v5.fBadges.ids)}）` : ''}`)
      parts.push(`名称 + 代码问题 ${v5.nameCode.total}`)
      if (v5.placeholders.length) parts.push(`满屏 0/— 区块 ${v5.placeholders.length}`)
    }
    const v6 = result.v6
    if (v6) {
      if (!scope) parts.push(`整页高 ${v6.size.height}px、面板 ${v6.panels.count}${v6.panels.source === 'marked' ? '（按 data-ux-panel）' : ''}`)
      if (!v6.forbidden.skipped) parts.push(`禁用词 ${v6.forbidden.total}${v6.forbidden.total ? `（${Object.entries(v6.forbidden.words).map(([w, n]) => `${w}×${n}`).join('、')}）` : ''}`)
      if (v6.evidence.total) parts.push(`来源标签 ${v6.evidence.total}（缺字 ${v6.evidence.missing.length}、同格混放 ${v6.evidence.mixed.length}）`)
      if (v6.cards.total) parts.push(`策略卡 ${v6.cards.total}（缺项 ${v6.cards.issues.length}）`)
      if (v6.preview.total) parts.push(`调仓预览 ${v6.preview.total}（缺项 ${v6.preview.issues.length}）`)
    }
    this.steps.push({ type: 'check', text: `自动检查「${label}」：${parts.join('，')}` })
    return result
  }

  /** 按下快捷键（不计点击）；用于 ⌘K、云图的 S / Space / Enter。 */
  async press(key, label) {
    this.navUrls = []
    await this.page.keyboard.press(key)
    await this.settle(8000)
    const landed = await this.page.evaluate(() => location.hash)
    this.steps.push({ type: 'key', text: `按键 ${key}：${label}（当前 ${landed}）` })
  }
}

// ---------------------------------------------------------------------------
// 登录（每次运行只登录一次，会话只保存在内存里）
// ---------------------------------------------------------------------------
async function login(context) {
  if (SESSION) {
    const url = new URL(BASE)
    await context.addCookies([{ name: 'mt_session', value: SESSION, domain: url.hostname, path: '/', secure: url.protocol === 'https:', httpOnly: true, sameSite: 'Lax' }])
    const res = await context.request.get(`${BASE}/api/auth/status`)
    const status = res.ok() ? await res.json() : {}
    if (status.authenticated !== true) throw new Error('MT_SESSION 无效或已过期，请重新用 curl 换一个会话')
    return
  }
  const status = await (await context.request.get(`${BASE}/api/auth/status`)).json()
  if (!status.initialized) {
    if (!FRESH) throw new Error('实例尚未初始化口令；空库实例请设置 UX_FRESH=1 与 MT_SETUP_TOKEN')
    const res = await context.request.post(`${BASE}/api/auth/setup`, { data: { password: PASSWORD, setupToken: env.MT_SETUP_TOKEN || '' } })
    if (!res.ok()) throw new Error(`初始化口令失败：HTTP ${res.status()}`)
  }
  const res = await context.request.post(`${BASE}/api/auth/login`, { data: { password: PASSWORD } })
  if (!res.ok()) throw new Error(`登录失败：HTTP ${res.status()}（429 表示失败次数过多，请稍后再试，不要重复尝试）`)
}

async function dataCompleteness(context) {
  const get = async (path) => {
    try {
      const res = await context.request.get(`${BASE}${path}`)
      return res.ok() ? await res.json() : { error: `HTTP ${res.status()}` }
    } catch (err) {
      return { error: String(err?.message || err).slice(0, 80) }
    }
  }
  const [freshness, quality, stats, overview, watch, aiConfig, build] = await Promise.all([
    get('/api/data/freshness'), get('/api/quality'), get('/api/stocks/stats'), get('/api/overview'), get('/api/stocks/watch'), get('/api/ai/config'), get('/api/version'),
  ])
  return {
    // v6.1 P2-9：被评审实例自己报的版本号和提交号（旧版本没有这个接口时为 null）。
    build: build.error || !build.commit ? null : { version: build.version, commit: build.commit },
    // v4 P0：AI 相关场景（S15、S16）在没配模型时按规则版验收，报告开头写明（不含任何密钥字段）。
    aiConfigured: aiConfig.error ? null : aiConfig.effectiveConfigured === true,
    domains: (freshness.domains ?? []).map((d) => ({ name: d.name, status: d.status, latest: d.latest, covered: d.covered, total: d.total })),
    coreMetrics: (quality.freshness ?? []).map((f) => ({ name: f.name, last: f.last || '', behind: f.behind })),
    stocks: stats.stats ?? null,
    overview: overview.last ? { date: overview.last.date, tS: overview.last.tS, tier: overview.last.tier, degraded: overview.last.degraded, position: overview.position?.weight ?? null } : null,
    watchCount: Array.isArray(watch) ? watch.length : null,
  }
}

// ---------------------------------------------------------------------------
// 主流程
// ---------------------------------------------------------------------------
function writeOutputs(startedAt, completeness, results) {
  const p = shanghaiParts(startedAt)
  const run = {
    generatedAt: new Date().toISOString(),
    startedAtShanghai: `${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}`,
    marketPhase: marketPhase(startedAt),
    viewport: `${VW}x${VH}`, themes: THEMES, fresh: FRESH, allowWrite: ALLOW_WRITE, aiStub: AI_STUB,
    // 被评审版本的说明（如镜像标签），只写版本，不写地址；没给时用实例 /api/version 报的版本号和提交号。
    target: env.UX_TARGET_LABEL || (completeness?.build ? `${completeness.build.version} · ${completeness.build.commit}` : ''),
    completeness, results,
  }
  writeFileSync(join(OUT, 'results.json'), JSON.stringify(run, null, 2))
  writeFileSync(join(OUT, 'report-draft.md'), renderReport(run))
}

async function main() {
  mkdirSync(OUT, { recursive: true })
  const selected = SCENARIOS.filter((s) => WANTED.includes(s.id))
  const startedAt = new Date()
  const browser = await chromium.launch({ headless: env.UX_HEADED !== '1' })
  const results = []
  let authState = null
  let completeness = null
  try {
    for (const theme of THEMES) {
      const context = await browser.newContext({
        viewport: { width: VW, height: VH }, locale: 'zh-CN', timezoneId: 'Asia/Shanghai', colorScheme: theme === 'light' ? 'light' : 'dark',
        ...(authState ? { storageState: authState } : {}),
      })
      // v5 W0：在页面脚本之前装上画布文字钩子，读 ECharts 画在 canvas 上的坐标轴标签（名称 + 代码检查）。
      if (BLOCK_AI) await context.route((url) => triggersModel(url.href), (route) => route.abort())
      await context.addInitScript(installCanvasTextHook)
      await context.addInitScript(({ theme: t, fresh }) => {
        try {
          // 场景内临时切换主题（shotThemes）时用 sessionStorage 覆盖，否则用本轮主题。
          localStorage.setItem('mt-theme', sessionStorage.getItem('mt-ux-theme') || t)
          if (!fresh) localStorage.setItem('mt-onboarded-v1', '1')
        } catch { /* 隐私模式等场景下忽略 */ }
      }, { theme, fresh: FRESH })
      if (!authState) {
        await login(context)
        authState = await context.storageState() // 只在内存里复用，不写文件
        completeness = await dataCompleteness(context)
      }
      for (const scenario of selected) {
        // allThemes 场景（S7）只跑一轮，在同一次观察里自己截所有主题。
        if (scenario.allThemes && theme !== THEMES[0]) continue
        const page = await context.newPage()
        const h = new Session(page, scenario, theme)
        const t0 = Date.now()
        let error = ''
        // 盘中场景不在交易时段跑：脚本照跑（按收盘后表现记录），实时性一律记“未观察”，不编数字。
        if (['intraday', 'both'].includes(scenario.phase) && marketPhase(new Date()) !== 'intraday') {
          h.markStatus('not-observed', '盘中表现（G 实时性）：本次不在交易时段，需盘中复跑')
        }
        try {
          await scenario.run(h)
        } catch (err) {
          error = String(err?.message || err).split('\n')[0].slice(0, 200)
          await h.shot('error').catch(() => {})
        }
        results.push({
          id: scenario.id, title: scenario.title, phase: scenario.phase, pass: scenario.pass, theme,
          clicks: h.clicks, seconds: Math.round((Date.now() - t0) / 100) / 10, steps: h.steps, shots: h.shots,
          checks: h.checks, firstScreen: h.firstScreenResult, error,
          dims: scenario.dims ?? [], status: h.status, clues: h.clues, requests: h.requests,
          ...(scenario.suite ? { suite: scenario.suite } : {}),
          ...(h.v5Steps.length ? { v5Steps: h.v5Steps } : {}),
          ...(h.topBars.length ? { topBars: h.topBars } : {}),
        })
        console.log(`${scenario.id} ${theme} 完成${error ? `（出错：${error}）` : ''}`)
        writeOutputs(startedAt, completeness, results) // 每个场景结束都落盘，中途被打断也不丢结果
        await page.close()
      }
      await context.close()
    }
  } finally {
    await browser.close()
  }
  writeOutputs(startedAt, completeness, results)
  console.log(`输出目录：${OUT}`)
}

main().catch((err) => {
  console.error(String(err?.message || err).split('\n')[0])
  process.exit(1)
})
