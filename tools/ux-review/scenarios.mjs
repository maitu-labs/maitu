// 产品体验评审：场景 S1–S10（v3 V0）、S11–S19（v4 P0）、S20–S25（Z1：插件、美股、同花顺）、
// U1–U13 与全站普查 CENSUS（v5 W0，方案 7.1 节）的操作脚本；V1–V14（v6 W0）在 scenarios-v6.mjs。
// v6 W0 重写了 S5、S9、U7（目标页面被 v6 换掉），更新了 S6、U6 对战绩徽章文字的判断与 S10 的旧入口。
// 每个场景只通过 h（run.mjs 里的 Session）操作页面：goto / click / shot / check / firstScreen / note / find。
// 定位优先用 data-ux-block 标记（新界面约定，见 docs/ux-review/README.md 第 6 节），其次按现有界面的文字兜底，
// 因此同一份脚本既能评审当前 main，也能评审 V7/V8 之后的新界面。
// 默认只读：不下模拟单、不点修复与同步按钮、不改配置；需要写入的步骤只在 UX_ALLOW_WRITE=1 时执行。

import { formatFIds, marketPhase } from './checks.mjs'
import { V6_SCENARIOS, recordV6Gates } from './scenarios-v6.mjs'
import { chartGeometry, hoverPoints, installHoverSampler, sampleHoverPoints, sweepHover, sweepWidths } from './kline-hover.mjs'
import { installShiftLog, summarizeShift } from './layout-shift.mjs'

const UNUSUAL = ['[data-ux-block="unusual"]', 'section:has-text("盘中异动")', '.panel:has-text("盘中异动")']
const NEWS_BELL = ['[data-ux-block="news-bell"]', 'header button:has-text("资讯")', 'header button:has-text("快讯")', 'header button[aria-label*="通知"]']
const HEALTH_DOT = ['[data-ux-block="health-dot"]', 'header [aria-label*="数据状态"]', 'header [aria-label*="数据健康"]']
const POSITION = ['[data-ux-block="position"]', 'section[aria-label="市场概况"]', 'section:has-text("仓位")']
const TRACK_RECORD = /战绩|跑输|跑赢|基线|回测年化|回测超额|上线以来/

/** 战绩徽章的文字口径：v6（W3）写“回测超额 … · 上线 n/30”；v5 只写“超额 … · 上线 n/30”（超额其实是回测数字）。 */
export function badgeWording(text) {
  const t = String(text ?? '').replace(/\s+/g, ' ')
  if (/回测超额/.test(t) && /上线\s*\d+\s*\/\s*\d+/.test(t)) return 'v6'
  if (/超额/.test(t) && /上线/.test(t)) return 'v5'
  return /战绩|回测|上线/.test(t) ? 'other' : 'none'
}
const BADGE_NOTE = { v6: '写“回测超额 … · 上线 n/30”（v6 口径）', v5: '还是 v5 文字“超额 … · 上线 n/30”，超额是回测数字却没写“回测”（v6 W3 改）', other: '有战绩文字但不是徽章口径', none: '没有战绩徽章' }
const PRESET = ['[data-ux-block="preset"]', 'section:has-text("选股方案") button[aria-pressed]']
const RUN_BACKTEST = ['[data-ux-block="run-backtest"]', 'button:has-text("运行回测")', 'button:has-text("开始回测")']
const SEC_LINK = 'a[href*="#/quote"],a[href*="#/watch"]'
// v4 场景用到的定位与常量
const NAV_LINK = (label) => [`[data-ux-block="top-nav"] a:has-text("${label}")`, `nav[aria-label="一级导航"] a:has-text("${label}")`, `header a:has-text("${label}")`]
const CLOUD_ROOT = ['[data-ux-block="cloud"]', '[data-ux-block="cloud-map"]']
// 可核对的引用：v5（D2a）是 EvidenceText 的淡虚线数字与 ※（[data-evidence]，aria-describedby 指向 role=tooltip，悬停“来源 · 原值 · 时间”），
// 不一定在 ai-insight 卡片里（今日速览、个股“今天发生了什么”）；v4 是 AIInsight 的引用小按钮。
// v6 W0：data-evidence="backtest" / "live" 是信号表现等页的来源标签（方案 7.2 第 1 条），不算引用。
const AI_CITES = 'main [data-evidence]:not([data-evidence="backtest"]):not([data-evidence="live"]), :is([data-ux-block="ai-insight"]) :is([data-cite],[data-citation],[data-ux-block="ai-cite"],sup,button[aria-describedby])'
const AI_VERDICT = { cited: '带引用', rule: '规则摘要', unmarked: '未标注' }
const NL_SCREEN = '市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股'
const PALETTE_QUERIES = [
  { q: '通知阈值', expect: /通知|阈值/, want: '设置项，直达通知阈值那一行' },
  { q: '回测这只', expect: /回测/, want: '动作，回测当前个股' },
  { q: '问 AI 这只为什么跌', expect: /问\s*AI|AI/, want: '问 AI，带当前页面上下文打开抽屉' },
]
// 插件、美股、同花顺场景（Z1）用到的定位与常量
// v5 W2/W4：美股是独立页面 #/us（旧的 #/watch?kind=us 会跳过去），入口是顶栏市场组的“美股”；看盘页签上不再有“美股”。
const US_HASH = (code) => `#/us?code=${encodeURIComponent(code)}`
const US_TAB = [...NAV_LINK('美股'), '[data-ux-block="top-nav"] a[href^="#/us"]', '.wtabs a:has(.tag-us)', 'a[title*="美股看盘"]']
// 美股的授权说明：v4 写“非交易所授权数据”；v5（方案 6.3）并进报价头的来源标签“腾讯 · 数据授权说明”，原文在它的悬停里。
const US_LICENSE = /非交易所授权|数据授权说明/
// 美股链接：v5 指向 #/us 或 #/us?code=…，v4 指向 #/watch?kind=us&code=…。
const US_SEC_LINK = 'a[href^="#/us"], a[href*="kind=us"]'
const OVERNIGHT = ['[data-ux-block="overnight-us"]', 'section[aria-label="隔夜美股"]']
const SITUATIONS = ['[data-ux-block="situations"]', 'section[aria-label="今天哪些股票有情况"]']
// v5（方案 6.1）：同花顺的“今天哪些股票有情况”卡改成今日右栏“该做什么”里的“涨停连板”标签，点开才渲染（data-ux-block=situations）。
const SITUATIONS_TAB = ['#today-tab-limit:has-text("涨停连板")', '[role=tab]:has-text("涨停连板")']
// 打开今日右栏的“涨停连板”标签（有这个标签时）；返回是否点到了。
async function openSituationsTab(h) {
  const tab = await h.find(SITUATIONS_TAB, { timeout: 3000 })
  if (!tab) return false
  if ((await tab.getAttribute('aria-selected')) !== 'true') await h.click(tab, '点今日右栏“涨停连板”标签')
  return true
}
// 首页有没有同花顺的“今天哪些股票有情况”：v5 是右栏的“涨停连板”标签，v4 是单独一张卡。
async function situationsSeen(h) {
  return !!(await h.find(SITUATIONS_TAB, { timeout: 1500 })) || !!(await h.find(SITUATIONS, { timeout: 500 }))
}
const PLUGIN_MARKET = ['[data-ux-block="plugin-market"]']
const PALETTE_INPUT = ['dialog[aria-label="投研命令面板"] [role=combobox]', '[role=dialog] [role=combobox]', 'dialog[open] input']
// 读盘区块里“只作描述”的说法（U3：美股五因子未通过回测），以及不该出现的买入字样。
const DESCRIBE_ONLY = /仅作描述|未通过回测|尚未经回测验证/
const BUY_WORDS = /可买|买入信号/

const V4_SCENARIOS = [
  {
    id: 'S1',
    dims: ['A', 'B', 'C', 'E', 'F'],
    title: '开盘前 1 分钟：今天市场和我的股票怎么样',
    phase: 'pre',
    pass: '不滚动、10 秒内答出 4 个问题（市场怎么样、我的股票有没有事、该加仓还是减仓、建议靠不靠谱）',
    async run(h) {
      await h.goto('#/today')
      await h.firstScreen()
      await h.shot('first-screen')
      await h.check('首页整页')
      await h.shot('full', { fullPage: true })
      h.note('10 秒测试：评审者只看 first-screen 截图，回答 4 个问题并记录答不出的项。')
    },
  },
  {
    id: 'S2',
    dims: ['A', 'B', 'C', 'D', 'G'],
    title: '盘中发现一只自选异动，弄清原因',
    phase: 'intraday',
    pass: '从首页 ≤2 次点击到原因和相关资讯',
    async run(h) {
      await h.goto('#/today')
      const card = await h.find(UNUSUAL, { scroll: true, timeout: 20000 })
      if (!card) return h.note('首页找不到盘中异动区块')
      await h.waitLoaded(card, 20000)
      await h.shot('unusual', { locator: card })
      await h.check('盘中异动区块', card)
      const link = card.locator(SEC_LINK).first()
      if (!(await link.count())) return h.note('异动区块没有可点击的证券')
      const rowText = await h.itemText(link)
      // 异动描述（如“大单压盘”）：行里除证券名称以外的中文词。
      const linkText = (await link.innerText().catch(() => '')).trim()
      const reasons = (rowText.match(/\p{Script=Han}{2,}/gu) ?? []).filter((w) => !linkText.includes(w))
      await h.click(link, '点击第一条异动的证券')
      await h.shot('target')
      const seen = await h.textVisible(new RegExp(reasons.map(escapeRe).join('|') || '异动'))
      h.note(`落地页${seen ? '能' : '不能'}看到这条异动（${reasons.join('、') || '无描述'}）`)
      h.note(`落地页${(await h.textVisible(/公告|资讯|新闻/)) ? '有' : '没有'}可见的资讯或公告区块`)
      await h.check('异动落地页')
    },
  },
  {
    id: 'S3',
    dims: ['A', 'B', 'F', 'G'],
    title: '看一只股票的分时、五档和逐笔',
    phase: 'intraday',
    pass: '当前价与当前这根 K 每个快照都在动；延迟显示在 3 秒以内',
    async run(h) {
      await h.goto(`#/quote/stock/${h.code}`)
      await h.shot('t0')
      const t0 = await h.blockText('last-price')
      await h.page.waitForTimeout(6000)
      await h.shot('t1')
      const t1 = await h.blockText('last-price')
      h.note(`现价区块（data-ux-block=last-price）：${t0 == null ? '未标记' : `6 秒前「${t0}」→ 现在「${t1}」，${t0 === t1 ? '未变化' : '有变化'}`}`)
      const status = await h.blockText('quote-status')
      if (status != null) h.note(`价格旁状态（data-ux-block=quote-status）：「${status}」`)
      for (const [label, re] of [['分时', /分时/], ['五档', /五档|盘口/], ['逐笔', /逐笔/], ['延迟或数据时间', /延迟|已收盘|交易中|数据时间/]]) {
        h.note(`${label}：${(await h.textVisible(re)) ? '可见' : '首屏不可见'}`)
      }
      await h.check('看盘页')
    },
  },
  {
    id: 'S4',
    dims: ['A', 'B', 'D'],
    title: '收到一条重要公告通知，跳到相关股票',
    phase: 'intraday',
    pass: '1 次点击到看盘页，并显示该公告',
    async run(h) {
      await h.goto('#/today')
      let toast = await h.find(['[data-ux-block="notification"]'], { timeout: 3000 })
      if (toast) {
        // 同时弹出多条时，优先点带相关股票的那条（“未读汇总”没有关联证券，点了只会去资讯页，测不到本场景）
        const all = h.page.locator('[data-ux-block="notification"]')
        for (let i = 0, n = await all.count(); i < n; i++) {
          if (await all.nth(i).locator(SEC_LINK).first().isVisible().catch(() => false)) {
            if (i > 0) h.note(`共 ${n} 条通知，选第 ${i + 1} 条带相关股票的通知`)
            toast = all.nth(i)
            break
          }
        }
        await h.shot('notification')
        const link = toast.locator(SEC_LINK).first()
        // 一行的紧凑通知（窄屏、首页右上角）不显示关联证券，点通知本身直达
        if (await link.isVisible().catch(() => false)) await h.click(link, '点击通知里的相关股票')
        else await h.click(toast, '点击通知')
        await h.shot('target')
        const focused = await h.find(['[data-ux-block="focused-news"]'], { timeout: 5000 })
        h.note(`落地页${focused ? '显示' : '没有显示'}这条资讯（data-ux-block=focused-news）`)
        return
      }
      h.note('评审期间没有弹出通知；改从资讯入口找一条带相关股票的资讯')
      const bell = await h.find(NEWS_BELL, { timeout: 5000 })
      if (!bell) return h.note('顶栏没有资讯或通知入口')
      await h.click(bell, '打开资讯入口')
      await h.shot('news-panel')
      const panel = await h.find(['[data-ux-block="news-panel"]', 'aside[aria-label*="快讯"]', 'aside[aria-label*="资讯"]', '[role=dialog]'], { timeout: 3000 })
      await h.check('资讯面板', panel ?? undefined)
      const link = (panel ? panel.locator(SEC_LINK) : h.page.locator(`aside ${SEC_LINK}, [role=dialog] ${SEC_LINK}`)).first()
      if (!(await link.count())) return h.note('资讯条目没有关联证券链接，无法一步跳到相关股票')
      const title = newsTitle(await h.itemText(link))
      await h.click(link, '点击资讯里的相关股票')
      await h.shot('target')
      h.note(`落地页主体${title && (await h.textVisible(new RegExp(escapeRe(title)))) ? '能' : '不能'}看到这条资讯（「${title}」）`)
      if (panel && (await panel.isVisible().catch(() => false))) h.note('跳转后资讯面板仍盖在落地页上')
    },
  },
  {
    id: 'S5',
    dims: ['A', 'B', 'C', 'E'],
    title: '判断首页的仓位建议该不该信',
    phase: 'any',
    pass: '不离开首页就能看到回测与上线战绩，以及和基线的对比；徽章把回测数字写成“回测超额 …”，和“上线 n/30”分开（v6 6.4 节）',
    async run(h) {
      await h.goto('#/today')
      const block = await h.find(POSITION, { timeout: 10000 })
      if (!block) return h.note('首页找不到仓位建议')
      await h.shot('position', { locator: block })
      const chip = block.locator('[data-ux-block="track-record"]').first()
      const chipText = (await chip.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
      const nearby = await block.innerText().catch(() => '')
      if (chipText) h.note(`战绩徽章「${chipText}」：${BADGE_NOTE[badgeWording(chipText)]}`)
      else h.note(`战绩徽章：${TRACK_RECORD.test(nearby) ? '没有 data-ux-block=track-record，仓位区块里有战绩相关文字' : '仓位区块旁没有战绩与基线对比'}`)
      const tip = chipText ? ((await chip.getAttribute('title').catch(() => '')) || '') : ''
      if (tip) h.note(`徽章悬停：${tip.replace(/\s+/g, ' ').slice(0, 120)}`)
      h.note(`仓位区块文字：${nearby.replace(/\s+/g, ' ').slice(0, 160)}`)
    },
  },
  {
    id: 'S6',
    dims: ['A', 'B', 'C', 'E', 'F'],
    title: '用一个选股方案找候选，并看这个方案过去的表现',
    phase: 'post',
    pass: '结果全部是名称加代码；方案卡片有战绩',
    async run(h) {
      await h.goto('#/screener')
      const preset = await h.find(PRESET, { timeout: 10000 })
      if (!preset) {
        h.note('找不到选股方案入口')
      } else {
        const cardText = await preset.innerText().catch(() => '')
        const chipText = (await preset.locator('[data-ux-block="track-record"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
        h.note(`第一个方案：「${cardText.replace(/\s+/g, ' ').slice(0, 60)}」，${TRACK_RECORD.test(cardText) ? '带战绩' : '没有战绩'}${chipText ? `；徽章「${chipText}」${BADGE_NOTE[badgeWording(chipText)]}` : ''}`)
        await h.click(preset, '点开第一个选股方案')
      }
      await h.shot('result')
      await h.check('选股结果')
      await h.shot('result-full', { fullPage: true })
      // 因子研究：现状是选股页的第二个 tab，V13 之后移到 #/research/factors。
      const tab = await h.find(['[data-ux-block="factor-research-tab"]', '[role=tab]:has-text("因子研究")'], { timeout: 3000 })
      if (tab) await h.click(tab, '切到因子研究')
      else await h.goto('#/research/factors')
      await h.page.waitForFunction(() => !/因子研究计算中/.test(document.body.innerText), null, { timeout: 120000 }).catch(() => h.note('因子研究 120 秒内没有算完'))
      await h.settle()
      await h.shot('factor-research')
      const conclusion = await h.find(['[data-ux-block="factor-conclusion"]'], { timeout: 3000 })
      h.note(conclusion ? `因子研究结论：${(await conclusion.innerText().catch(() => '')).replace(/\s+/g, ' ').slice(0, 120)}` : '因子研究没有一句话结论（数据不足时应显示缺什么、怎么补）')
      await h.check('因子研究')
    },
  },
  {
    id: 'S7',
    dims: ['A', 'B', 'F'],
    title: '全新部署，第一次打开',
    phase: 'any',
    pass: '不需要点任何同步按钮；5 分钟内首页核心区可用，其余区块显示进度而不是 0',
    fresh: true,
    allThemes: true, // 首次打开只有一次，同一次观察里截深浅两套
    async run(h) {
      if (!h.fresh) return h.note('S7 需要空库实例：设置 UX_FRESH=1 并指向临时实例后单独运行')
      const minutes = h.s7Minutes
      await h.goto('#/today')
      await h.shot('t0')
      if (await h.find(['[role=dialog]', 'dialog[open]'], { timeout: 2000 })) {
        h.note('首次打开弹出新手引导；按 Esc 关闭（不点其中任何同步按钮）')
        await h.page.keyboard.press('Escape')
      }
      const marks = [1, 3, minutes].filter((m, i, a) => m <= minutes && a.indexOf(m) === i)
      let ready = null
      const start = Date.now()
      for (const m of marks) {
        await h.page.waitForTimeout(Math.max(0, start + m * 60000 - Date.now()))
        await h.goto('#/today')
        const text = await h.page.locator('main').innerText().catch(() => '')
        const temp = /\d+(?:\.\d+)?\s*°/.test(text)
        // v5 右栏“仓位建议”卡的大字（.advice-num，例如“100%”）；v4 是“仓位 … 60%”一行文字。
        const advice = await h.page.locator('[data-ux-block="position"] .advice-num').first().innerText().catch(() => '')
        const pos = /\d{1,3}\s*%/.test(advice) || /仓位[^\n]{0,12}?\d{1,3}\s*%/.test(text)
        h.note(`${m} 分钟：温度${temp ? '有值' : '无值'}、仓位${pos ? '有值' : '无值'}、初始化进度${/初始化|正在准备|进度/.test(text) ? '可见' : '不可见'}`)
        await h.shotThemes(`t${m}m`)
        if (temp && pos && ready == null) ready = m
      }
      await h.check(`首页（第 ${minutes} 分钟）`)
      h.note(ready == null ? `${minutes} 分钟内首页没有同时出现温度与仓位` : `第 ${ready} 分钟时首页已同时出现温度与仓位`)
    },
  },
  {
    id: 'S8',
    dims: ['A', 'B', 'C', 'D'],
    title: '某项数据坏了，发现并修好',
    phase: 'any',
    pass: '顶栏状态点变色；≤2 次点击完成一键修复',
    async run(h) {
      await h.goto('#/today')
      const dot = await h.find(HEALTH_DOT, { timeout: 5000 })
      if (dot) {
        h.note(`顶栏数据状态点：${(await dot.getAttribute('data-status')) || (await dot.getAttribute('aria-label')) || '可见'}`)
        await h.click(dot, '点开数据状态点')
        await h.shot('health-popover')
        await h.check('数据状态弹层')
        const fix = h.page.locator('[data-ux-block="health-fix"], button:has-text("修复"), button:has-text("补齐")').first()
        if (!(await fix.count())) h.note('弹层里没有一键修复按钮')
        else if (!h.allowWrite) h.note('找到一键修复按钮（只读模式未点击；按 2 次点击计）')
        else {
          await h.click(fix, '点一键修复')
          await h.shot('after-fix')
        }
      } else {
        h.note('顶栏没有数据状态点；改走「系统 → 数据健康」')
      }
      // v4 P0：无论状态点是否存在，都打开数据健康页做一遍整页检查（当前任务日志里的英文错误串在这里，方案 11.4）。
      await h.goto('#/system/data')
      await h.page.waitForFunction(() => !/正在检查各项数据/.test(document.body.innerText), null, { timeout: 30000 }).catch(() => h.note('数据健康页 30 秒内没有检查完'))
      await h.settle()
      await h.shot('data-page')
      await h.check('数据健康页')
      await h.shot('data-full', { fullPage: true })
      if (!dot) h.note('现状至少需要 2 次导航点击才能看到问题，修复还要在页面里找对应按钮')
    },
  },
  {
    id: 'S9',
    dims: ['A', 'B', 'C', 'F'],
    title: '回测一个策略并读懂结论',
    phase: 'any',
    pass: '结果第一行是白话结论，讲的是当前打开的这条策略（v6：从策略库打开首页在用的那条）',
    async run(h) {
      // v6：策略库 → 打开首页在用的温度计策略 → 编辑页的结论条。策略库没上线时按 v5 的回测页评审。
      const landed = await h.goto('#/strategy/library')
      const lib = await h.find(['[data-ux-block="strategy-library"]'], { timeout: 3000 })
      if (lib) {
        const card = h.page.locator('[data-strategy-card][data-home="true"], [data-strategy-card]:has-text("首页在用")').first()
        const open = card.locator('[data-action="open"], a:has-text("打开"), button:has-text("打开")').first()
        if (await open.isVisible().catch(() => false)) await h.click(open, '打开首页在用的那条策略')
        else {
          h.note('策略库里没找到首页在用的那条（data-home="true"），改开 builtin:thermo-valuation')
          await h.goto('#/strategy/edit?key=builtin%3Athermo-valuation')
        }
        const name = (await h.page.locator('[data-ux-block="strategy-edit"] [data-strategy-name], [data-ux-block="strategy-edit"] h1, [data-ux-block="strategy-edit"] h2').first().innerText().catch(() => '')).trim()
        h.note(`编辑页：${name || '（没读到策略名）'}`)
      } else {
        h.markStatus('not-live', `策略库（v6 W6；打开 #/strategy/library 落在 ${landed}），按 v5 的回测页评审`)
        await h.goto('#/strategy/backtest')
      }
      const run = await h.find(RUN_BACKTEST, { timeout: lib ? 4000 : 10000 })
      if (run) await h.click(run, '点运行回测')
      else h.note('没有运行回测按钮（v6 编辑页打开时自动回测）')
      await h.page.waitForFunction(() => !/计算中…/.test(document.body.innerText), null, { timeout: 120000 }).catch(() => h.note('回测 120 秒内没有算完'))
      await h.settle()
      const conclusion = await h.blockText('conclusion')
      h.note(conclusion == null ? '结果区没有 data-ux-block=conclusion 的白话结论' : `白话结论：${conclusion.slice(0, 120)}`)
      await h.shot('result')
      await h.check('回测结果')
      await h.shot('result-full', { fullPage: true })
    },
  },
  {
    id: 'S10',
    dims: ['A', 'B', 'D', 'F'],
    title: '在模拟盘按建议调仓并看风控占用',
    phase: 'post',
    pass: '下单有反馈；风控额度用进度条显示',
    async run(h) {
      await h.goto('#/portfolio')
      await h.shot('portfolio')
      // v5 起旧地址 #/sim 跳到 #/portfolio；v6 保留 #/portfolio/sim 书签（v6 5.2 节）。
      await h.goto('#/portfolio/sim')
      await h.shot('sim')
      const bars = await h.page.locator('[data-ux-block="risk-quota"], [role=progressbar], progress').count()
      h.note(`风控额度进度条：${bars ? `${bars} 个` : '没有'}`)
      await h.check('模拟盘')
      if (!h.allowWrite) h.note('只读模式：未执行下单步骤（UX_ALLOW_WRITE=1 时才会尝试“按建议调仓”）')
      else {
        const rebalance = await h.find(['[data-ux-block="rebalance-menu"]', '[data-ux-block="rebalance"]', 'main button:has-text("模拟调仓")', 'main button:has-text("调仓")'], { timeout: 5000 })
        if (!rebalance) return h.note('找不到“按建议调仓”入口')
        await h.click(rebalance, '按建议调仓')
        await h.shot('rebalance')
      }
    },
  },
  // -------------------------------------------------------------------------
  // v4 场景 S11–S19（方案第 11.3 节）。新页面没上线时记“页面尚未上线”，不让场景失败；
  // AI 场景读 /api/ai/config 的 effectiveConfigured，没配模型时记“未配置模型”并按规则版验收。
  // -------------------------------------------------------------------------
  {
    id: 'S11',
    dims: ['A', 'B', 'F', 'G', 'H'],
    title: '打开云图，10 秒内说出今天钱往哪去、哪个行业拖累最大',
    phase: 'both',
    pass: '一屏不滚动；左栏有涨平跌、成交额与较昨日；能答出领涨 / 领跌一级行业及其涨跌',
    async run(h) {
      const root = await h.gotoFeature('#/cloud', CLOUD_ROOT, '云图一级页（P6）')
      const entry = await h.find(NAV_LINK('云图'), { timeout: 2000 })
      h.clue('H', entry ? '顶栏有“云图”一级入口（1 次点击可达）' : '顶栏没有“云图”一级入口')
      if (!root) return
      await h.shot('first-screen')
      const overflow = await h.page.evaluate(() => document.documentElement.scrollHeight - window.innerHeight)
      h.note(overflow > 8 ? `页面需要滚动（比视口高 ${overflow}px）` : '一屏不滚动')
      const side = (await h.blockText('cloud-sidebar')) ?? (await h.page.locator('main').innerText().catch(() => ''))
      h.note(`左栏涨平跌：${/涨\s*[\d,]+[\s\S]{0,12}平\s*[\d,]+[\s\S]{0,12}跌\s*[\d,]+/.test(side) ? '可见' : '不可见'}`)
      h.note(`成交额：${/成交[^\n]{0,10}?[\d.]+\s*(?:万亿|亿)/.test(side) ? '可见' : '不可见'}；较昨日：${/较昨日|放量|缩量/.test(side) ? '可见' : '不可见'}`)
      h.note(`刷新状态：${/最近刷新|每分钟|已收盘|定格/.test(side) ? '可见' : '不可见'}`)
      const leaders = await h.blockText('cloud-leaders')
      h.note(leaders ? `领涨 / 领跌：${leaders.slice(0, 120)}` : '没有 data-ux-block=cloud-leaders；评审者看截图里的一级行业标题行回答“钱往哪去、谁拖累最大”')
      await h.check('云图首屏', root)
    },
  },
  {
    id: 'S12',
    dims: ['A', 'B', 'D', 'G', 'H'],
    title: '在云图里看一只个股：悬停看日 K 和子行业排行，切换排序，固定浮窗，进看盘',
    phase: 'both',
    pass: '浮窗 ≤800ms 出现；S 切排序、Space 固定可用；Enter 或点击 1 次进看盘；浮窗内全部名称 + 代码；从别的页点顶栏“云图”进来后不点页面直接按 Space 也能固定',
    async run(h) {
      const root = await h.gotoFeature('#/cloud', CLOUD_ROOT, '云图一级页（P6）')
      if (!root) return
      const map = (await h.find(['[data-ux-block="cloud-map"]'], { timeout: 3000 })) ?? root
      const box = await map.boundingBox()
      const tile = h.page.locator('[data-ux-block="cloud-tile"]').first()
      const tip = h.page.locator('[data-ux-block="cloud-tooltip"]').first()
      const t0 = Date.now()
      // DOM 实现时悬停第一个个股格；canvas 实现时移到图的左上部（大市值行业通常在那里）。
      if (await tile.count()) await tile.hover()
      else if (box) await h.page.mouse.move(box.x + box.width * 0.25, box.y + box.height * 0.35, { steps: 4 })
      const shown = await tip.waitFor({ state: 'visible', timeout: 3000 }).then(() => true).catch(() => false)
      const ms = Date.now() - t0
      if (!shown) return h.note('悬停 3 秒内没有出现浮窗（data-ux-block=cloud-tooltip）')
      h.note(`悬停浮窗 ${ms}ms 出现（目标 ≤800ms；含脚本移动鼠标的开销）`)
      await h.shot('tooltip')
      await h.check('悬停浮窗', tip)
      const text = async () => (await tip.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
      // v7（12-21 反馈“云图悬浮 K 线没了”）：没固定的悬停浮窗里就要有日 K（LwcKline 画在 canvas 上），最多等 3 秒；
      // 子行业排行仍按 v5 W6（方案 6.9）固定后才展开。只认 canvas：浮窗里始终有图钉、关闭两个 svg 图标。
      const hoverKline = await tip.locator('[data-cloud-tip-kline] canvas').first().waitFor({ state: 'visible', timeout: 3000 }).then(() => true).catch(() => false)
      const hoverPh = hoverKline ? '' : (await tip.locator('.cloud-tip-kph').first().innerText().catch(() => '')).trim()
      if (hoverKline) h.record('pass', '悬停浮窗（未固定）出现日 K')
      else if (/本地还没有这只股票的日线|本地日线太少/.test(hoverPh)) h.record('info', '悬停浮窗（未固定）出现日 K', `这只股票本地没有足够日线：${hoverPh}`)
      else h.record('fail', '悬停浮窗（未固定）出现日 K', hoverPh ? `3 秒内没画出，浮窗写“${hoverPh}”` : '3 秒内浮窗里没有日 K 区块（日 K 又被收进“固定后”了？）')
      await h.shot('tooltip-kline')
      h.note(`紧凑浮窗：子行业 ${/子行业|所属/.test(await text()) ? '可见' : '不可见'}`)
      const sortBefore = (await tip.getAttribute('data-sort')) ?? (await text())
      await h.page.keyboard.press('s')
      await h.page.waitForTimeout(500)
      const sortAfter = (await tip.getAttribute('data-sort')) ?? (await text())
      h.note(`按 S 切排序：${sortBefore !== sortAfter ? '浮窗排行有变化' : '浮窗没有变化'}`)
      const pinnedText = await text()
      const pinnedLabel = (await tip.getAttribute('aria-label').catch(() => null)) ?? ''
      await h.page.keyboard.press('Space')
      await h.page.waitForTimeout(300)
      if (box) await h.page.mouse.move(box.x + box.width * 0.8, box.y + box.height * 0.8, { steps: 4 })
      await h.page.waitForTimeout(500)
      // v4 P17：优先读浮窗的 data-pinned 与证券名（浮窗里的日 K 异步加载，整段文字会变，只比文字会误判“没有固定”）。
      const pinnedAttr = await tip.getAttribute('data-pinned').catch(() => null)
      const label = async () => (await tip.getAttribute('aria-label').catch(() => null)) ?? ''
      const stillSame = (await tip.isVisible().catch(() => false)) && (pinnedAttr != null ? pinnedAttr === 'true' && (await label()) === pinnedLabel : (await text()) === pinnedText)
      h.note(`按 Space 固定后移开鼠标：浮窗${stillSame ? '保持不变（已固定）' : '跟着变了或消失（没有固定）'}`)
      // 固定后日 K 仍在（v7 起悬停时就已画出，固定不应把它弄丢），最多等 3 秒。浮窗里始终有图钉、关闭两个 svg 图标，
      // 所以只认 canvas；只有标题行“日 K · MA5…”时说明图还没画出或本地没有日线。
      const klineShown = await tip.locator('canvas').first().waitFor({ state: 'visible', timeout: 3000 }).then(() => true).catch(() => false)
      const klineCap = /日 K · MA5/.test(await text())
      h.note(`固定后的浮窗：日 K ${klineShown ? '可见' : klineCap ? '标题在、图没有画出（看浮窗里的原因）' : '不可见'}`)
      await h.shot('pinned')
      await h.press('Enter', '进看盘')
      const landed = await h.page.evaluate(() => location.hash)
      const ok = /^#\/(watch|quote)\//.test(landed)
      h.note(ok ? `Enter 进看盘：${landed}` : `Enter 没有进看盘（当前 ${landed}）`)
      h.clue('D', ok ? '悬停 → Enter 1 步进看盘' : '没能 1 步进看盘')
      // v7（12-21 反馈）：从别的页点顶栏“云图”进来，不点页面空白处，悬停后直接按空格就要固定浮窗
      // （以前焦点停在导航链接上，空格被链接吃掉）。
      const focus = await navClickIn(h, 'cloud', ['[data-ux-block="cloud-map"]'])
      if (!focus) return h.record('not-observed', '从导航进云图后直接按空格固定浮窗', '顶栏没有“云图”链接或云图没画出')
      const map2 = await h.find(['[data-ux-block="cloud-map"]'], { timeout: 3000 })
      const box2 = map2 ? await map2.boundingBox() : null
      if (box2) await h.page.mouse.move(box2.x + box2.width * 0.25, box2.y + box2.height * 0.35, { steps: 4 })
      const tip2 = h.page.locator('[data-ux-block="cloud-tooltip"]').first()
      if (!(await tip2.waitFor({ state: 'visible', timeout: 3000 }).then(() => true, () => false))) return h.record('not-observed', '从导航进云图后直接按空格固定浮窗', '悬停 3 秒内没有浮窗')
      await h.page.keyboard.press('Space')
      await h.page.waitForTimeout(400)
      const pinned2 = (await tip2.getAttribute('data-pinned').catch(() => null)) === 'true'
      h.record(pinned2 ? 'pass' : 'fail', '从导航进云图后直接按空格固定浮窗', `切页后焦点在 ${focus}；按空格后浮窗${pinned2 ? '已固定' : '没有固定'}`)
      if (pinned2) await h.page.keyboard.press('Escape')
    },
  },
  {
    id: 'S13',
    dims: ['A', 'C', 'H'],
    title: '新用户 10 分钟上手',
    phase: 'any',
    pass: '上手清单可见；按清单走完 5 项不迷路；每个首页面板都有 ⓘ 且说清“怎么帮你买卖”',
    async run(h) {
      await h.goto('#/today')
      await h.shot('first-screen')
      const list = await h.find(['[data-ux-block="onboarding"]', '[aria-label*="上手"]', 'section:has-text("上手清单")'], { timeout: 3000 })
      if (!list) h.markStatus('not-live', '上手清单（P14）：首页没有找到')
      else {
        const text = (await list.innerText().catch(() => '')).replace(/\s+/g, ' ')
        const progress = text.match(/(\d+)\s*\/\s*(\d+)/)
        h.note(`上手清单：${progress ? `进度 ${progress[1]}/${progress[2]}` : '没有进度'}；${text.slice(0, 120)}`)
        await h.shot('onboarding', { locator: list })
      }
      const result = await h.check('首页整页')
      const help = result.help
      h.clue('H', help.status === 'not-wired' ? '首页还没有接入就地帮助（没有任何 data-help-key）'
        : `首页面板帮助条目 ${help.covered}/${help.total}${help.missing.length ? `，缺：${help.missing.join('、')}` : ''}`)
      const trigger = h.page.locator('main button[data-help-key], main [data-help-key] button[aria-label*="帮助"], main [data-help-key] button[aria-label*="说明"], main [data-help-key] button[aria-label*="什么"]').first()
      if (!(await trigger.count())) {
        if (help.status === 'not-wired') h.markStatus('not-live', '就地帮助 ⓘ（P3 组件，各页面包挂载）：首页没有 data-help-key')
      } else {
        await h.click(trigger, '点开第一个面板的 ⓘ')
        // P3：ⓘ 按钮的 aria-controls 指向它的浮层（role=dialog）。
        const popId = await trigger.getAttribute('aria-controls').catch(() => null)
        const pop = await h.find([...(popId ? [`[id="${popId}"]`] : []), '[data-ux-block="help-tip"]', '[role=dialog]:not(dialog[aria-label="投研命令面板"])', '[role=tooltip]'], { timeout: 2000 })
        const text = pop ? (await pop.innerText().catch(() => '')).replace(/\s+/g, ' ') : ''
        h.note(pop ? `ⓘ 内容：${/怎么帮你买卖|帮你买卖|怎么用/.test(text) ? '有' : '没有'}“怎么帮你买卖”；${text.slice(0, 100)}` : 'ⓘ 点开后没有浮层')
        if (pop) await h.shot('help-tip')
        await h.page.keyboard.press('Escape')
      }
      const pageHelp = await h.find(['[data-page-help]', '[data-ux-block="page-help"]', 'main button:has-text("这页怎么用")'], { timeout: 1000 })
      h.note(`页面标题旁“这页怎么用”：${pageHelp ? '有' : '没有'}`)
    },
  },
  {
    id: 'S14',
    dims: ['A', 'C', 'D', 'H'],
    title: '改两个设置：关掉一个资讯源、把“行业”资讯阈值改为“≥重要”',
    phase: 'any',
    pass: '每项 ≤3 次点击；不需要找“保存”；有撤销；刷新后仍生效；操作记录是白话',
    async run(h) {
      await h.goto('#/today')
      // 从顶栏进入设置：系统菜单 → 系统设置。
      const sys = await h.find(['[data-ux-block="nav-settings"]', 'header button[aria-label^="系统"]', 'header a[href*="system/settings"]'], { timeout: 3000 })
      if (sys) {
        await h.click(sys, '点顶栏“系统”')
        const item = await h.find(['[role=menuitem]:has-text("系统设置")', 'a[href*="system/settings"]'], { timeout: 2000 })
        if (item && !/system\/settings/.test(await h.page.evaluate(() => location.hash))) await h.click(item, '点“系统设置”')
      } else {
        h.note('顶栏找不到系统设置入口，直接打开设置页')
        await h.goto('#/system/settings')
      }
      const entryClicks = h.clicks
      // v11 P5：不常用的分组收在“更多”里，先展开才数得全。
      const more = await h.find(['.settings-more[aria-expanded="false"]'], { timeout: 2000 })
      if (more) await h.click(more, '展开“更多”设置分组')
      const tabs = h.page.locator('[data-ux-block="settings-group"]')
      const n = await tabs.count()
      const groups = []
      for (let i = 0; i < n; i++) {
        const tab = tabs.nth(i)
        const label = (await tab.innerText().catch(() => '')).replace(/\s+/g, ' ').trim() || `分组 ${i + 1}`
        const selected = (await tab.getAttribute('aria-selected')) === 'true' || (await tab.getAttribute('aria-pressed')) === 'true'
        if (!selected) await h.click(tab, `切到设置分组「${label}」`)
        const text = await h.page.locator('main').innerText().catch(() => '')
        await h.shot(`group-${i + 1}`)
        const result = await h.check(`设置 · ${label}`, undefined, { settingsGroup: label })
        groups.push({ label, saves: result.saveButtons, source: /新闻源|资讯源/.test(text), threshold: /行业/.test(text) && /重要|阈值|级别/.test(text) })
      }
      if (!n) h.note('设置页没有分组标记（data-ux-block=settings-group）')
      h.note(`各分组“保存”按钮：${groups.map((g) => `${g.label} ${g.saves}`).join('，') || '—'}（目标每组 ≤1，开关与选项改了即生效）`)
      for (const [what, key] of [['关掉一个资讯源', 'source'], ['“行业”资讯阈值', 'threshold']]) {
        const g = groups.find((x) => x[key])
        if (!g) { h.note(`${what}：设置页里没找到`); continue }
        // 进入设置的点击 + 切分组 1 次（默认分组为 0）+ 改控件 1 次 + 需要保存时再 1 次。
        const tabClick = groups.indexOf(g) === 0 ? 0 : 1
        const total = entryClicks + tabClick + 1 + (g.saves > 0 ? 1 : 0)
        h.note(`${what}：在「${g.label}」，估计 ${total} 次点击${g.saves > 0 ? '（含 1 次“保存”）' : ''}`)
        h.clue('D', `${what} ${total} 次点击（目标 ≤3）`)
      }
      if (!h.allowWrite) {
        h.note('只读模式：未改设置，撤销与刷新后生效未验证（UX_ALLOW_WRITE=1 时在临时实例上验证）')
        return
      }
      // v4 P17：上面逐个分组走完停在最后一个分组，先回到资讯源所在分组；P7 起每个来源一行（data-setting-key="news.sources.<来源>"）。
      await h.goto('#/system/settings?tab=data')
      const firstSource = await h.find(['[data-setting-key^="news.sources."] [role=switch][aria-checked="true"]'], { timeout: 3000 })
      const sourceKey = firstSource ? await firstSource.evaluate((el) => el.closest('[data-setting-key]')?.getAttribute('data-setting-key') ?? '') : ''
      const SOURCE_SWITCH = [
        ...(sourceKey ? [`[data-setting-key="${sourceKey}"] [role=switch]`] : []),
        '[data-setting-key]:has-text("资讯源") [role=switch]', '[data-setting-key]:has-text("新闻源") [role=switch]', '[data-ux-block="setting-row"]:has-text("资讯源") [role=switch]',
      ]
      const sw = await h.find(SOURCE_SWITCH, { timeout: 2000 })
      if (!sw) return h.note('没有找到资讯源开关（P7 的设置行与开关尚未上线）')
      const before = await sw.getAttribute('aria-checked')
      await h.click(sw, `关掉一个资讯源${sourceKey ? `（${sourceKey}）` : ''}`)
      const undo = await h.find(['[data-ux-block="undo"]', 'button:has-text("撤销")'], { timeout: 3000 })
      h.note(`改完后撤销入口：${undo ? '有' : '没有'}`)
      await h.page.waitForTimeout(6000) // 等 5 秒撤销窗口过去，改动才算落定
      await h.page.reload({ waitUntil: 'domcontentloaded' })
      await h.settle()
      const again = await h.find(SOURCE_SWITCH, { timeout: 5000 })
      const after = again ? await again.getAttribute('aria-checked') : null
      h.note(`刷新后：${after != null && after !== before ? '仍生效' : '没有生效或找不到开关'}`)
      if (again && after !== before) await again.click() // 还原
    },
  },
  {
    id: 'S15',
    dims: ['A', 'B', 'C', 'I'],
    title: '用一句话选股：“市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股”',
    phase: 'post',
    pass: '生成的条件片与原话一致、可删改；不支持的说法有提示；结果全部名称 + 代码；没配模型时规则解析仍能处理这句',
    async run(h) {
      await h.goto('#/screener')
      const input = await h.find(['[data-ux-block="nl-screener"] textarea', '[data-ux-block="nl-screener"] input', 'main textarea[placeholder*="一句话"]', 'main input[placeholder*="一句话"]'], { timeout: 3000 })
      if (!input) {
        h.markStatus('not-live', '一句话选股（P11）：选股页没有一句话输入框')
        await h.shot('screener')
        return
      }
      const ai = await h.apiJSON('/api/ai/config')
      if (ai && ai.effectiveConfigured !== true) h.markStatus('no-model', '未配置模型：按规则解析验收')
      await input.fill(NL_SCREEN)
      await h.press('Enter', '提交一句话选股')
      await h.page.waitForTimeout(1500)
      await h.settle()
      const chips = (await h.page.locator('[data-ux-block="condition-chip"]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' ').trim())
      h.note(`条件片：${chips.join(' | ') || '没有'}`)
      for (const [label, re] of [['市值 ≥100 亿', /市值/], ['股息率 ≥3%', /股息/], ['近 20 天', /20\s*(?:天|日)/], ['银行', /银行/]]) {
        h.note(`${label}：${chips.some((c) => re.test(c)) ? '已转成条件' : '没有对应条件'}`)
      }
      const hint = await h.find(['[data-ux-block="nl-unsupported"]'], { timeout: 1000 })
      h.note(`不支持说法的提示：${hint ? (await hint.innerText()).replace(/\s+/g, ' ').slice(0, 80) : '没有（这句全部支持时可以没有）'}`)
      await h.shot('result')
      await h.check('一句话选股结果')
    },
  },
  {
    id: 'S16',
    dims: ['A', 'B', 'E', 'I'],
    title: '核对 AI 解读：首页今日一句话、个股“今天发生了什么”、一条资讯摘要',
    phase: 'both',
    pass: '维度 I ≥4；方向判断旁有战绩或“尚无战绩”；关闭 AI 后三处都显示规则摘要',
    async run(h) {
      const ai = await h.apiJSON('/api/ai/config')
      const configured = ai?.effectiveConfigured === true
      if (!configured) h.markStatus('no-model', '实例未配置模型：三处应显示“规则摘要”，不是空白或报错')
      const places = [
        { label: '首页今日一句话', hash: '#/today' },
        { label: '个股“今天发生了什么”', hash: `#/quote/stock/${h.code}` },
        { label: '资讯摘要', hash: '#/news', item: true },
      ]
      let cardsSeen = 0
      let hovered = 0
      for (const place of places) {
        await h.goto(place.hash)
        if (place.item) {
          const item = await h.find(['[data-ux-block="news-item"]'], { timeout: 8000 })
          if (item) await h.click(item, '点开第一条资讯')
        }
        const result = await h.check(place.label)
        await h.shot(`ai-${places.indexOf(place) + 1}`)
        const cards = result.aiCards
        if (!cards.length) {
          h.markStatus('not-live', `${place.label}：页面上没有 AI 卡片（对应页面包尚未接入）`)
          continue
        }
        cardsSeen += cards.length
        h.note(`${place.label}：AI 卡片 ${cards.length} 张（${cards.map((c) => AI_VERDICT[c.verdict]).join('、')}）`)
        const cites = h.page.locator(AI_CITES)
        const count = Math.min(3, await cites.count())
        for (let i = 0; i < count; i++) {
          const cite = cites.nth(i)
          await cite.scrollIntoViewIfNeeded().catch(() => {})
          await cite.hover().catch(() => {})
          await h.page.waitForTimeout(400)
          // P2：引用按钮的 aria-describedby 指向它自己的 role=tooltip；没有时取可见的 tooltip 或 title。
          const tipId = await cite.getAttribute('aria-describedby')
          const tip = tipId ? h.page.locator(`[id="${tipId}"]`) : h.page.locator('[role=tooltip]:visible').first()
          const tipText = (await tip.isVisible().catch(() => false)) ? await tip.innerText() : (await cite.getAttribute('title')) ?? ''
          h.note(`引用 ${i + 1}「${(await cite.innerText().catch(() => '')).trim().slice(0, 20)}」悬停：${tipText.replace(/\s+/g, ' ').slice(0, 80) || '没有原值与来源'}`)
          if (tipText) hovered += 1
        }
        const texts = cards.map((c) => c.text).join(' ')
        if (/利好|利空|偏多|偏空|看多|看空/.test(texts)) h.note(`方向判断旁：${/战绩|尚无战绩|命中率/.test(texts) ? '有战绩或“尚无战绩”' : '没有战绩'}`)
        if (count) await h.shot(`ai-${places.indexOf(place) + 1}-cites`)
      }
      h.clue('I', cardsSeen ? `${cardsSeen} 张 AI 卡片，${hovered} 个引用悬停能看到原值与来源` : '三处都没有 AI 卡片')
    },
  },
  {
    id: 'S17',
    dims: ['A', 'B', 'D', 'H'],
    title: '看加密和 Polymarket',
    phase: 'any',
    pass: '顶栏 1 次点击到“加密”（v4 叫“加密与预测”）；Polymarket 不是空页（有事件列表，或写清缺什么并能一键补）',
    async run(h) {
      await h.goto('#/today')
      // v5（D5、W2）：一级入口在顶栏市场组，叫“加密”；v4 叫“加密与预测”。
      let entry = await h.find([...NAV_LINK('加密'), ...NAV_LINK('加密与预测')], { timeout: 3000 })
      if (!entry) {
        // P5：宽度不到 1440 时“加密与预测”折进“更多 ▾”（data-ux-block=top-nav-more）。
        const more = await h.find(['[data-ux-block="top-nav-more"] button', 'nav[aria-label="一级导航"] button:has-text("更多")'], { timeout: 1000 })
        if (more) {
          await h.click(more, '点顶栏“更多 ▾”')
          entry = await h.find(['[role=menu] a[href*="#/markets/"]', '[role=menuitem]:has-text("加密")'], { timeout: 2000 })
        }
      }
      if (entry) {
        await h.click(entry, '点顶栏“加密”')
        h.clue('H', `顶栏 ${h.clicks} 次点击到“加密”`)
        await h.shot('markets')
        await h.check('加密落地页')
      } else {
        h.markStatus('not-live', '顶栏“加密”一级入口（v5 市场组）')
        h.clue('H', '顶栏没有“加密”入口')
      }
      // v5 W11b：“加密行情 ｜ Polymarket”是页内分段（加密页左栏顶部，data-ux-block=workspace-segment 里的单选按钮）。
      const tab = entry ? await h.find(['[data-ux-block="workspace-segment"] button:has-text("Polymarket")', '[role=tab]:has-text("Polymarket")', 'main a:has-text("Polymarket")'], { timeout: 2000 }) : null
      if (tab) await h.click(tab, '切到 Polymarket')
      else await h.goto(entry ? '#/markets/predict' : '#/research/predict')
      await h.shot('predict')
      const text = await h.page.locator('main').innerText().catch(() => '')
      const events = await h.page.locator('[data-ux-block="predict-event"], [data-ux-block="predict-events"] li').count()
      if (events) h.note(`Polymarket 事件 ${events} 条`)
      else if (/插件商店|一键安装|尚未安装或启用/.test(text)) {
        const plugins = await h.apiJSON('/api/plugins')
        const count = (x) => (Array.isArray(x) ? x.length : 0)
        h.note(`Polymarket 页让用户去插件商店安装；插件页现有插件 ${count(plugins?.items)} 个、插件源 ${count(plugins?.sources)} 个${count(plugins?.items) ? '' : '（死路）'}`)
      } else h.note(`没有事件列表；页面写的是：${text.replace(/\s+/g, ' ').slice(0, 100)}`)
      await h.check('Polymarket 页')
    },
  },
  {
    id: 'S18',
    dims: ['A', 'G'],
    title: '性能',
    phase: 'any',
    pass: 'tools/ux-review/perf.mjs 达到方案 10.4 的目标值（5 轮中位数与 P75）',
    async run(h) {
      h.note('完整口径用 perf.mjs（公网域名、已登录，冷 / 热各 5 轮，中位数与 P75，TLS 握手）；这里只记单次导航的请求数作线索')
      for (const hash of ['#/today', `#/quote/stock/${h.code}`]) {
        await h.page.goto('about:blank') // 每页都整页加载，DOMContentLoaded 与外壳请求才是这一页的
        await h.goto(hash)
        const nav = await h.page.evaluate(() => {
          const e = performance.getEntriesByType('navigation')[0]
          return e ? { dcl: Math.round(e.domContentLoadedEventEnd), proto: e.nextHopProtocol } : null
        })
        const req = h.requests[h.requests.length - 1]
        h.note(`${hash}：DOMContentLoaded ${nav?.dcl ?? '—'}ms（${nav?.proto || '—'}）；外壳请求 ${req?.shell ?? '—'}、API ${req?.api ?? '—'}、长连接 ${req?.stream ?? '—'}`)
      }
      if (h.perf) {
        for (const t of h.perf) h.note(`${t.pass ? '达标' : '未达标'}：${t.text}`)
      } else h.note('没有提供 perf.mjs 结果（UX_PERF_JSON），S18 以 perf 报告为准')
    },
  },
  {
    id: 'S19',
    dims: ['A', 'D', 'H'],
    title: '用 ⌘K 找功能：“通知阈值”“回测这只”“问 AI 这只为什么跌”',
    phase: 'any',
    pass: '每项 1 次搜索命中，回车直达或执行',
    async run(h) {
      const home = `#/quote/stock/${h.code}`
      let hits = 0
      for (const [i, item] of PALETTE_QUERIES.entries()) {
        await h.goto(home)
        const PALETTE = ['dialog[aria-label="投研命令面板"] [role=combobox]', '[role=dialog] [role=combobox]', 'dialog[open] input']
        await h.page.keyboard.press('Control+k')
        let input = await h.find(PALETTE, { timeout: 4000 })
        if (!input) { // 命令面板是懒加载分块，第一次按可能还没挂上监听，再按一次
          await h.page.keyboard.press('Control+k')
          input = await h.find(PALETTE, { timeout: 4000 })
        }
        if (!input) { h.note('Ctrl+K 没有打开命令面板'); break }
        // 结果只在命令面板里找：看盘页左栏自选也是 role=option。
        // has 里要用相对定位器：input 本身是从页面起算、以 dialog 开头的选择器，放进 has 永远匹配不到（v4 P13 修正）。
        const dialog = h.page.locator('dialog[open], [role=dialog]').filter({ has: h.page.locator('[role=combobox]') }).first()
        await input.fill(item.q)
        // 等搜索结束（有防抖与远程拼音查询）：不再显示“正在搜索…”，且有结果或“暂无匹配结果”，最多 8 秒。
        await dialog.evaluate((root) => new Promise((done) => {
          const t0 = Date.now()
          const tick = () => {
            const text = root.innerText
            if ((!/正在搜索/.test(text) && (root.querySelector('[role=option]') || /暂无匹配结果/.test(text))) || Date.now() - t0 > 8000) done()
            else setTimeout(tick, 150)
          }
          tick()
        })).catch(() => {})
        await h.page.waitForTimeout(300)
        const options = (await dialog.locator('[role=option]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' ').trim())
        const top = options[0] ?? ''
        const hit = item.expect.test(top)
        if (hit) hits += 1
        h.note(`⌘K「${item.q}」（期望：${item.want}）：首条「${top.slice(0, 40) || '暂无匹配结果'}」${hit ? '命中' : '未命中'}${options.length > 1 ? `；其后：${options.slice(1, 3).map((o) => o.slice(0, 20)).join(' / ')}` : ''}`)
        await h.shot(`palette-${i + 1}`)
        if (!hit) { await h.page.keyboard.press('Escape'); continue }
        await h.press('Enter', `执行「${top.slice(0, 20)}」`)
        const drawer = await h.find(['[data-ux-block="ai-drawer"]', 'aside[aria-label*="AI"]', '[role=dialog][aria-label*="AI"]'], { timeout: 1500 })
        h.note(`回车后：${await h.page.evaluate(() => location.hash)}${drawer ? '，AI 抽屉已打开' : ''}`)
        await h.shot(`palette-${i + 1}-after`)
      }
      h.clue('H', `${hits}/${PALETTE_QUERIES.length} 项 1 次搜索命中`)
    },
  },
  // ---- Z1：插件、美股、同花顺 ----
  {
    id: 'S20',
    dims: ['A', 'B', 'C', 'E'],
    title: '美股看盘：一只 ETF 和一个指数的报价、K 线与读盘',
    phase: 'any',
    pass: '顶栏“美股”1 次点击进美股（v4 是看盘页签）；报价旁写明数据来源性质（v5：来源标签“数据授权说明”；v4：非交易所授权）；读盘区块写明“评分未通过回测，仅作描述”，不出现“可买”；指数不给风险地图',
    async run(h) {
      const status = await h.apiJSON('/api/us/status')
      if (status?.installed !== true) {
        h.markStatus('not-live', '美股插件没有安装（/api/us/status installed=false），美股看盘场景不适用，见 S22')
        return
      }
      await h.goto(`#/watch?code=${h.code}`)
      const tab = await h.find(US_TAB, { timeout: 4000 })
      if (tab) await h.click(tab, '点顶栏“美股”（v4：看盘页签上的“美股”）')
      else h.note('顶栏和看盘页签上都没有“美股”入口')
      const codes = (process.env.UX_US_CODES || 'QQQ,SPX').split(',').map((s) => s.trim()).filter(Boolean)
      for (const [i, code] of codes.entries()) {
        await h.goto(US_HASH(code))
        const root = await h.find(['[data-ux-block="us-watch"]'], { timeout: 8000 })
        if (!root) { h.note(`${code}：没有打开美股看盘页`); await h.shot(`us-${code}-missing`); continue }
        await h.waitLoaded(root, 20000)
        await h.shot(`us-${code}`)
        const quote = await h.blockText('us-quote')
        h.note(`${code} 报价头：「${(quote ?? '未标记').slice(0, 120)}」`)
        h.note(`${code}：数据来源与授权说明${(await h.textVisible(US_LICENSE)) ? '可见' : '首屏不可见'}`)
        const readbar = await h.find(['[data-ux-block="us-readbar"]'], { timeout: 4000 })
        if (readbar) {
          await h.waitLoaded(readbar, 20000)
          await readbar.scrollIntoViewIfNeeded().catch(() => {})
          await h.page.waitForTimeout(800)
          await h.shot(`us-${code}-readbar`, { locator: readbar })
          const text = (await readbar.innerText().catch(() => '')).replace(/\s+/g, ' ')
          h.note(`${code} 读盘：${DESCRIBE_ONLY.test(text) ? '写明“仅作描述”' : '没有写“仅作描述”'}；${BUY_WORDS.test(text) ? `出现买入字样「${text.match(BUY_WORDS)[0]}」` : '没有“可买”'}`)
          h.note(`${code} 读盘摘要：${text.slice(0, 160)}`)
          // 读盘区块内部可滚动：把“仅作描述”那一处（五因子、风险地图）滚进视口再截一张整屏。
          const flag = readbar.getByText(DESCRIBE_ONLY).first()
          if (await flag.count()) {
            h.note(`${code}：“仅作描述”${(await flag.isVisible().catch(() => false)) && (await flag.boundingBox().then((b) => b && b.y + b.height <= h.viewport.height).catch(() => false)) ? '不滚动可见' : '要在读盘区块里往下滚才看到'}`)
            await flag.scrollIntoViewIfNeeded().catch(() => {})
            await h.page.waitForTimeout(600)
            await h.shot(`us-${code}-score`, { keepScroll: true })
          }
          // 风险地图卡：股票与 ETF 按美股规则给（1 股起买、没有涨跌停、美元），指数不给。
          const risk = readbar.locator('[data-ux-block="risk-map"]').first()
          if (await risk.count()) {
            await risk.scrollIntoViewIfNeeded().catch(() => {})
            await h.page.waitForTimeout(600)
            const riskText = (await risk.innerText().catch(() => '')).replace(/\s+/g, ' ')
            h.note(`${code} 风险地图：有；${/1 股|美元/.test(riskText) ? '写了美股规则（1 股 / 美元）' : '没看到美股规则字样'}；${/100 股|一手|涨停价/.test(riskText) ? '出现 A 股字样' : '没有 A 股字样'}；${BUY_WORDS.test(riskText) ? '有买入字样' : '没有“可买”'}`)
            await h.shot(`us-${code}-risk`, { keepScroll: true })
          } else h.note(`${code} 风险地图：没有${/指数/.test(text) ? '（读盘里写了指数不能直接买卖）' : ''}`)
          await h.check(`${code} 读盘区块`, readbar)
        } else h.note(`${code}：没有读盘区块`)
        if (i === 0) {
          const daily = await h.find(['[data-ux-block="chart-tools"] [role=tab]:has-text("日 K")', '[data-ux-block="chart-tools"] button:has-text("日 K")'], { timeout: 3000 })
          if (daily) {
            await h.click(daily, `${code} 切到日 K`)
            await h.page.waitForTimeout(1500)
            await h.shot(`us-${code}-daily`)
          }
        }
        await h.check(`${code} 美股看盘页`)
      }
    },
  },
  {
    id: 'S21',
    dims: ['A', 'B', 'C', 'D'],
    title: '开盘前看隔夜美股：主要指数、中概股和纳指 ETF 怎么收的',
    phase: 'pre',
    pass: '首页不滚动看到“隔夜美股”卡，写明美东收盘日与数据性质；点任一项 1 次到美股看盘页',
    async run(h) {
      const status = await h.apiJSON('/api/us/status')
      if (status?.installed !== true) {
        h.markStatus('not-live', '美股插件没有安装，隔夜美股卡不显示是预期行为，见 S22')
        return
      }
      const overnight = await h.apiJSON('/api/us/overnight')
      await h.goto('#/today')
      const card = await h.find(OVERNIGHT, { timeout: 8000 })
      if (!card) {
        await h.shot('today')
        if (overnight?.show === false) h.markStatus('not-observed', '不在隔夜美股卡的显示时段（美股收盘后到 A 股 09:30 开盘前），需在北京时间早上复跑')
        else h.note(`接口 show=${overnight?.show}，但首页没有“隔夜美股”卡`)
        return
      }
      const box = await card.boundingBox()
      h.note(`隔夜美股卡顶部在首屏 y=${Math.round(box?.y ?? -1)}（视口高 ${h.viewport.height}）${box && box.y + 24 <= h.viewport.height ? '，不滚动可见' : '，要滚动才看到'}`)
      await h.shot('first-screen')
      await h.shot('overnight', { locator: card })
      const text = (await card.innerText().catch(() => '')).replace(/\s+/g, ' ')
      h.note(`卡片文字：${text.slice(0, 200)}`)
      // v5：数据性质写在页脚“美股非交易所授权数据”一处（每页一次，方案 4.5 白名单），卡片本身只留数字。
      const license = US_LICENSE.test(text) || US_LICENSE.test(await h.page.locator('main .disclaimer').innerText().catch(() => ''))
      h.note(`美东收盘日${/美东\s*\d{2}-\d{2}\s*收盘/.test(text) ? '已写明' : '没写'}；数据性质${license ? '已写明' : '没写'}`)
      await h.check('隔夜美股卡', card)
      // v5 的隔夜美股是一整行链接（点进 #/us）；v4 卡片里每一项是一个链接（取第二个，第一个是标题）。
      const items = card.locator(US_SEC_LINK)
      const item = (await items.count()) > 1 ? items.nth(1) : items.first()
      if (await item.count()) {
        const label = (await item.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
        await h.click(item, `点隔夜美股卡里的「${label}」`)
        const root = await h.find(['[data-ux-block="us-watch"]'], { timeout: 8000 })
        h.note(`点击后${root ? '进入美股看盘页' : '没有进入美股看盘页'}（${h.clicks} 次点击）`)
        await h.shot('target')
      }
    },
  },
  {
    id: 'S22',
    dims: ['B', 'H'],
    title: '没装插件时，美股和同花顺的入口完全不出现（装上后才出现）',
    phase: 'any',
    pass: '没装美股插件时看盘页签、看盘搜索、⌘K、首页、设置里都没有美股；同花顺没装或没填 Key 时首页仍是“盘中异动”，数据健康页没有同花顺一行；装上美股插件后同一组入口出现',
    async run(h) {
      const plugins = await h.apiJSON('/api/plugins')
      const item = (name) => (plugins?.items ?? []).find((p) => p.name === name)
      const us = item('us-market')
      const ths = item('ths-finance')
      const usOn = (await h.apiJSON('/api/us/status'))?.installed === true
      h.note(`当前状态：美股插件${us?.installed ? `已装 v${us.version}${us.enabled ? '' : '（已停用）'}` : '没装'}（/api/us/status installed=${usOn}）；同花顺插件${ths?.installed ? `已装 v${ths.version}` : '没装'}`)
      const expect = (label, seen, want) => h.note(`${label}：${seen ? '出现' : '没有'}${seen === want ? '（符合预期）' : '（不符合预期）'}`)
      // 1. 看盘页签与看盘搜索
      await h.goto(`#/watch?code=${h.code}`)
      expect('顶栏 / 看盘页签“美股”', !!(await h.find(US_TAB, { timeout: 2500 })), usOn)
      const search = await h.find(['.wtabs input', 'input[aria-label*="搜索"]'], { timeout: 2000 })
      if (search) {
        await search.fill('AAPL')
        await h.page.waitForTimeout(1800)
        expect('看盘搜索“AAPL”的美股结果', await h.page.locator('.wtabs-hits .tag-us, [role=listbox] .tag-us').first().isVisible().catch(() => false), usOn)
        await h.shot('watch-search')
        await search.fill('')
      }
      // 2. ⌘K
      await h.page.keyboard.press('Control+k')
      let input = await h.find(PALETTE_INPUT, { timeout: 4000 })
      if (!input) { await h.page.keyboard.press('Control+k'); input = await h.find(PALETTE_INPUT, { timeout: 4000 }) }
      if (input) {
        await input.fill('苹果')
        await h.page.waitForTimeout(2000)
        const options = (await h.page.locator('[role=dialog] [role=option], dialog[open] [role=option]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' '))
        expect('⌘K 搜“苹果”的美股结果', options.some((o) => /美股|AAPL/.test(o)), usOn)
        await h.shot('palette')
        await h.page.keyboard.press('Escape')
      } else h.note('Ctrl+K 没有打开命令面板')
      // 3. 美股深链：没装时不能是空页、0 或静默跳走
      const landed = await h.goto('#/watch?kind=us&code=AAPL')
      const usRoot = await h.find(['[data-ux-block="us-watch"]'], { timeout: 6000 })
      const main = (await h.page.locator('main').innerText().catch(() => '')).replace(/\s+/g, ' ')
      h.note(`美股深链 #/watch?kind=us&code=AAPL：落在 ${landed}，${usRoot ? '打开了美股看盘页' : `没有美股看盘页；页面写的是：${main.slice(0, 120)}`}`)
      await h.shot('us-deeplink')
      await h.check('美股深链落地页')
      // 4. 首页：隔夜美股卡（只在早上显示，这里只核对“没装时不出现”）、同花顺卡与盘中异动
      await h.goto('#/today')
      await h.scrollThrough()
      const overnight = !!(await h.find(OVERNIGHT, { timeout: 1500 }))
      if (!usOn) expect('首页“隔夜美股”卡', overnight, false)
      else h.note(`首页“隔夜美股”卡：${overnight ? '出现' : '没有（不在显示时段时正常）'}`)
      const situations = await h.apiJSON('/api/home/situations')
      const sitSeen = await situationsSeen(h)
      h.note(`首页“今天哪些股票有情况”（同花顺）：${sitSeen ? '出现' : '没有'}；接口 available=${situations?.available ?? '—'}`)
      h.note(`首页“盘中异动”：${(await h.find(UNUSUAL, { timeout: 1500 })) ? '出现' : '没有'}`)
      await h.shot('today', { fullPage: true })
      // 5. 设置“通用”页签：美股配色与美股账户规模
      await h.goto('#/system/settings?tab=general')
      await h.scrollThrough()
      const settingsText = (await h.page.locator('main').innerText().catch(() => ''))
      // 只认美股插件带来的两项设置；资讯分类“海外：美股、港股、海外央行”不算美股入口。
      expect('设置里的“美股也用红涨绿跌”/“美股账户规模”', /美股也用红涨绿跌|美股账户规模/.test(settingsText), usOn)
      await h.shot('settings', { fullPage: true })
      // 6. 数据健康：同花顺一行只在已配置时出现
      await h.goto('#/system/data')
      await h.scrollThrough()
      const dataText = (await h.page.locator('main').innerText().catch(() => ''))
      h.note(`数据健康页：${/同花顺/.test(dataText) ? '有“同花顺”字样' : '没有“同花顺”'}；${/美股/.test(dataText) ? '有“美股”字样' : '没有“美股”'}；接口里同花顺一行${await pluginHealthRow(h, 'ths-finance')}、美股一行${await pluginHealthRow(h, 'us-market')}`)
      await h.shot('data-health', { fullPage: true })
      await h.check('数据健康页')
    },
  },
  {
    id: 'S23',
    dims: ['A', 'B', 'C', 'D'],
    title: '在插件页安装美股插件旧版本、升级、再回滚（临时容器）',
    phase: 'any',
    write: true,
    pass: '检查更新后能看到官方源与签名状态；安装、升级、回滚各一次对话框完成，卡片上看得到当前版本和“回滚到 vX”；失败时说清原因',
    async run(h) {
      if (!h.allowWrite || !h.password) {
        h.markStatus('not-observed', '写入步骤（安装、升级、回滚）只在临时容器上用 UX_ALLOW_WRITE=1 和 MT_PASSWORD 运行')
        return
      }
      const label = '美股行情'
      await h.goto('#/system/plugins')
      const refresh = await h.find(['button:has-text("检查更新")'], { timeout: 4000 })
      if (refresh) await h.click(refresh, '点“检查更新”')
      await h.page.waitForTimeout(2000)
      await h.shot('catalog')
      const card = () => h.page.locator('[data-ux-block="plugin-market"] .panel').filter({ hasText: label }).first()
      const cardText = async () => (await card().innerText().catch(() => '')).replace(/\s+/g, ' ')
      h.note(`卡片：${(await cardText()).slice(0, 160)}`)
      // 已装（例如上一轮主题留下的）先卸载，顺便覆盖卸载流程。
      const uninstall = card().locator(`button[aria-label="卸载插件「${label}」"]`)
      if (await uninstall.count()) {
        await h.click(uninstall, '点“卸载”')
        const ok = await h.find(['[role=dialog] button:has-text("确认卸载")', 'dialog[open] button:has-text("确认卸载")'], { timeout: 3000 })
        if (ok) { await h.shot('uninstall-confirm'); await h.click(ok, '确认卸载') }
        await h.page.waitForTimeout(2000)
        await h.shot('uninstalled')
        h.note(`卸载后卡片：${(await cardText()).slice(0, 120)}`)
      }
      const submit = async (action, pick) => {
        const dialog = h.page.locator('dialog[open]').filter({ has: h.page.locator('#plugin-install-title') })
        if (!(await dialog.count())) return h.note(`${action}：没有弹出对话框`)
        if (pick) await dialog.locator('select').selectOption(pick).catch(() => h.note(`${action}：版本 ${pick} 选不了`))
        await dialog.locator('input[type=password]').fill(h.password)
        await h.shot(`${action}-dialog`)
        const t0 = Date.now()
        await dialog.locator('button[type=submit]').click()
        h.clicks += 1
        await h.page.waitForFunction(() => !document.querySelector('dialog[open] #plugin-install-title'), null, { timeout: 120000 }).catch(() => {})
        await h.settle()
        h.note(`${action}：用时 ${Math.round((Date.now() - t0) / 100) / 10} 秒；对话框${(await dialog.count()) ? `还在（${((await dialog.innerText().catch(() => '')).replace(/\s+/g, ' ')).slice(0, 120)}）` : '已关闭'}`)
        await h.shot(`${action}-done`)
        h.note(`${action}后卡片：${(await cardText()).slice(0, 200)}`)
      }
      const installBtn = card().locator('button:has-text("安装 v")')
      if (!(await installBtn.count())) return h.note('卡片上没有“安装”按钮')
      await h.click(installBtn, '点“安装”')
      await submit('安装旧版本', '0.1.0')
      const upgrade = card().locator('button:has-text("升级 v")')
      if (await upgrade.count()) { await h.click(upgrade, '点“升级”'); await submit('升级') } else h.note('没有“升级”按钮')
      const rollback = card().locator('button:has-text("回滚到 v")')
      if (await rollback.count()) { await h.click(rollback, '点“回滚到 v…”'); await submit('回滚') } else h.note('没有“回滚”按钮')
      const status = await h.apiJSON('/api/plugins')
      const p = (status?.items ?? []).find((x) => x.name === 'us-market')
      h.note(`接口核对：installed=${p?.installed} version=${p?.version} previousVersion=${p?.previousVersion ?? '—'} state=${p?.state ?? '—'}`)
      await h.check('插件页')
    },
  },
  {
    id: 'S24',
    dims: ['A', 'B', 'C'],
    title: '同花顺插件已装、还没填 Key：哪里提示、哪里不出现',
    phase: 'any',
    write: true,
    pass: '插件卡片写清“填写 Key 后启用”及去哪里填；首页、看盘、数据健康不出现同花顺的空块或 0；没有原始错误串',
    async run(h) {
      const label = '同花顺金融数据'
      let p = ((await h.apiJSON('/api/plugins'))?.items ?? []).find((x) => x.name === 'ths-finance')
      await h.goto('#/system/plugins')
      const card = () => h.page.locator('[data-ux-block="plugin-market"] .panel').filter({ hasText: label }).first()
      if (!p?.installed) {
        if (!h.allowWrite || !h.password) {
          h.markStatus('not-observed', '同花顺插件没有安装；安装步骤只在临时容器上用 UX_ALLOW_WRITE=1 运行')
          return
        }
        const btn = card().locator('button:has-text("安装 v")')
        if (!(await btn.count())) return h.note('同花顺卡片上没有“安装”按钮（先点“检查更新”）')
        await h.click(btn, '点“安装”')
        const dialog = h.page.locator('dialog[open]').filter({ has: h.page.locator('#plugin-install-title') })
        await dialog.locator('input[type=password]').fill(h.password)
        await dialog.locator('button[type=submit]').click()
        h.clicks += 1
        await h.page.waitForFunction(() => !document.querySelector('dialog[open] #plugin-install-title'), null, { timeout: 120000 }).catch(() => {})
        await h.settle()
        const left = await dialog.count()
        h.note(`安装（不填 Key）：${left ? `没有成功：${((await dialog.innerText().catch(() => '')).replace(/\s+/g, ' ')).slice(0, 160)}` : '对话框已关闭'}`)
        if (left) { await h.shot('install-failed'); await h.page.keyboard.press('Escape') }
        p = ((await h.apiJSON('/api/plugins'))?.items ?? []).find((x) => x.name === 'ths-finance')
      }
      await card().scrollIntoViewIfNeeded().catch(() => {})
      await h.shot('card', { locator: card() })
      h.note(`卡片：${((await card().innerText().catch(() => '')).replace(/\s+/g, ' ')).slice(0, 220)}`)
      h.note(`接口：installed=${p?.installed} enabled=${p?.enabled} state=${p?.state ?? '—'} process=${JSON.stringify(p?.process ? { notConfigured: p.process.notConfigured, health: p.process.health?.status } : null)}`)
      const cfg = card().locator('button:has-text("配置")')
      if (await cfg.count()) {
        await h.click(cfg, '点“配置”')
        await h.shot('config')
        const dlg = (await h.page.locator('[role=dialog], dialog[open]').last().innerText().catch(() => '')).replace(/\s+/g, ' ')
        h.note(`配置对话框：${dlg.slice(0, 200)}`)
        await h.page.keyboard.press('Escape')
      }
      await h.check('插件页（同花顺未配置）')
      await h.goto('#/today')
      await h.scrollThrough()
      h.note(`首页：“今天哪些股票有情况”（涨停连板）${(await situationsSeen(h)) ? '出现' : '没有'}；“盘中异动”${(await h.find(UNUSUAL, { timeout: 1500 })) ? '出现' : '没有'}`)
      await h.shot('today', { fullPage: true })
      await h.check('首页（同花顺未配置）')
      await h.goto(`#/watch?code=${h.code}`)
      const watchText = (await h.page.locator('main').innerText().catch(() => ''))
      h.note(`看盘页：${/同花顺/.test(watchText) ? '有“同花顺”字样' : '没有“同花顺”'}`)
      await h.shot('watch')
      await h.goto('#/system/data')
      await h.scrollThrough()
      const dataText = (await h.page.locator('main').innerText().catch(() => ''))
      h.note(`数据健康页：${/同花顺/.test(dataText) ? '有“同花顺”字样' : '没有“同花顺”'}；接口里同花顺一行${await pluginHealthRow(h, 'ths-finance')}`)
      await h.shot('data-health', { fullPage: true })
      await h.check('数据健康页（同花顺未配置）')
    },
  },
  {
    id: 'S25',
    dims: ['A', 'B', 'C', 'E'],
    title: '同花顺首页卡：今天哪些股票有情况（装了同花顺插件并有数据时）',
    phase: 'any',
    pass: '首页不滚动或滚一屏内看到卡片；每只股票有名称和代码、涨停/炸板/跌停/异动标签与原因；底部写明“数据由同花顺金融数据 API 提供 · 数据时间”；点股票 1 次到看盘页',
    async run(h) {
      const sit = await h.apiJSON('/api/home/situations')
      await h.goto('#/today')
      // v5：卡片改成今日右栏的“涨停连板”标签，先点开（1 次点击）。
      if (await openSituationsTab(h)) h.note(`今日右栏有“涨停连板”标签（${h.clicks} 次点击打开）`)
      const card = await h.find(SITUATIONS, { timeout: 8000, scroll: true })
      if (!card) {
        h.markStatus('not-observed', `首页没有“今天哪些股票有情况”卡片（接口 available=${sit?.available ?? '—'}）：同花顺插件没装、没填 Key 或还没同步成功`)
        return
      }
      // 相对页面顶部的位置（find 时整页滚动过，boundingBox 是相对视口的）。
      const top = await card.evaluate((el) => Math.round(el.getBoundingClientRect().top + window.scrollY)).catch(() => -1)
      h.note(`卡片顶部在页面 y=${top}（视口高 ${h.viewport.height}）${top >= 0 && top + 24 <= h.viewport.height ? '，不滚动可见' : top >= 0 && top <= h.viewport.height * 2 ? '，往下滚一屏内' : ''}`)
      await card.scrollIntoViewIfNeeded()
      await h.shot('situations', { locator: card })
      await h.shot('page', { keepScroll: true })
      const text = (await card.innerText().catch(() => '')).replace(/\s+/g, ' ')
      h.note(`卡片文字：${text.slice(0, 240)}`)
      // v5：数据时间和封板率收在结论行与署名的悬停（title）里，不常驻。
      const titles = await card.evaluate((el) => Array.from(el.querySelectorAll('[title]')).map((x) => x.getAttribute('title')).join(' ')).catch(() => '')
      h.note(`署名：${/数据由同花顺金融数据 API 提供/.test(text) ? '有' : '没有'}；数据时间：${/数据时间/.test(text) ? '常驻' : /数据时间/.test(titles) ? '在悬停里' : '没有'}`)
      await h.check('同花顺首页卡', card)
      const link = card.locator(SEC_LINK).first()
      if (await link.count()) {
        await h.click(link, '点卡片里的第一只股票')
        await h.shot('target')
        const watchText = (await h.page.locator('main').innerText().catch(() => ''))
        h.note(`落地页：${/同花顺/.test(watchText) ? '有同花顺异动原因或板块' : '没有同花顺字样'}`)
      }
    },
  },
]

// 数据健康接口里某个插件那一行（页面上正常的行折叠在“其余 N 项正常”里，看不到文字，所以按接口核对）。
async function pluginHealthRow(h, name) {
  const health = await h.apiJSON('/api/data/health')
  const row = (health?.domains ?? []).find((d) => String(d.domain ?? '').endsWith(`/${name}`))
  return row ? `有（${row.label}：${row.status}）` : '没有'
}

function escapeRe(text) {
  return String(text).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

// 资讯条目的标题片段：去掉开头的时间，取前 12 个字符用于在落地页上查找。
function newsTitle(text) {
  return String(text ?? '').replace(/^\s*\d{1,2}:\d{2}(?::\d{2})?\s*/, '').replace(/^[【\[]/, '').trim().slice(0, 12)
}

// ---------------------------------------------------------------------------
// v5 W0：用户场景 U1–U13（方案 7.1 节）与全站普查 CENSUS（7.2 节的每页小字与 F 角标）。
// 每一步用 h.record(状态, 看什么, 观测) 记下：通过 / 未通过 / 未上线 / 未观察 / 观测。
// v5 的页面和组件还没合入时，对应步骤记“未上线”并接着跑现状的兜底路径，场景不失败。
// 默认只读：★ 关注、修复全部、新建告警、模拟下单这些写入步骤只在 UX_ALLOW_WRITE=1 时做（目前都只记录不点）。
// 定位优先用 v5 标记（README 第 6 节末尾“v5 标记约定”），找不到再用现状标记或文字。
// ---------------------------------------------------------------------------

const V5 = {
  dataBanner: ['[data-ux-block="data-banner"]', 'main [role=alert]:has-text("待修复")'],
  statusCapsule: ['[data-ux-block="status-capsule"]'],
  messageCenter: ['[data-ux-block="message-center"]', 'header button[aria-label*="消息中心"]'],
  marketList: ['[data-ux-block="market-list"]'],
  terminal: ['[data-ux-block="terminal"]'],
  terminalBottom: ['[data-ux-block="terminal-bottom"]', '[data-ux-block="detail-tabs"]'],
  bottomResize: ['[data-ux-block="terminal-bottom"] [role=separator]', '[data-ux-block="bottom-resize"]', 'main [role=separator][aria-orientation="horizontal"]'],
  usPage: ['[data-ux-block="us-page"]'],
  aiFullscreen: ['[data-ux-block="ai-drawer"] [data-ux-block="ai-fullscreen"]', '[data-ux-block="ai-drawer"] :is(a,button)[aria-label*="全屏"]', '[data-ux-block="ai-drawer"] :is(a,button):has-text("全屏")'],
}
const MARKET_LIST_ROWS = '[data-ux-block="market-list"] :is([role=option],li,[data-sec])'
// 报告期：季末日期、Q1–Q4 或年报 / 中报 / 季报（披露日这类非季末日期不算）。
const PERIOD = /20\d{2}(?:-(?:03-31|06-30|09-30|12-31)|\s*Q[1-4]|\s*(?:年报|中报|一季报|三季报|半年报))/g

/** 一个元素滚到顶部时是否在首屏（顶部露出至少 24px）。 */
async function inFirstScreen(h, locator) {
  await h.page.evaluate(() => window.scrollTo(0, 0))
  const box = await locator.boundingBox().catch(() => null)
  return { ok: !!box && box.y < h.viewport.height - 24 && box.y + box.height > 0, top: box ? Math.round(box.y) : null }
}

/** 打开 ⌘K 并输入，返回 { dialog, options }；打不开返回 null。 */
async function paletteSearch(h, query) {
  await h.page.keyboard.press('Control+k')
  let input = await h.find(PALETTE_INPUT, { timeout: 4000 })
  if (!input) { await h.page.keyboard.press('Control+k'); input = await h.find(PALETTE_INPUT, { timeout: 4000 }) }
  if (!input) return null
  const dialog = h.page.locator('dialog[open], [role=dialog]').filter({ has: h.page.locator('[role=combobox]') }).first()
  await input.fill(query)
  await dialog.evaluate((root) => new Promise((done) => {
    const t0 = Date.now()
    const tick = () => {
      const text = root.innerText
      if ((!/正在搜索/.test(text) && (root.querySelector('[role=option]') || /暂无匹配结果/.test(text))) || Date.now() - t0 > 8000) done()
      else setTimeout(tick, 150)
    }
    tick()
  })).catch(() => {})
  await h.page.waitForTimeout(300)
  const options = (await dialog.locator('[role=option]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' ').trim())
  return { dialog, options }
}

/** 消息中心的“告警”标签（W2）：返回 'ok' | 'no-tab' | 'not-live'。 */
async function messageCenterAlerts(h) {
  const mc = await h.find(V5.messageCenter, { timeout: 2000 })
  if (!mc) return 'not-live'
  await h.click(mc, '打开消息中心')
  const tab = await h.find(['[role=tab]:has-text("告警")', '[data-ux-block="message-center"] button:has-text("告警")'], { timeout: 2000 })
  if (!tab) { await h.page.keyboard.press('Escape'); return 'no-tab' }
  await h.click(tab, '切到“告警”标签')
  await h.shot('message-center-alerts')
  await h.page.keyboard.press('Escape')
  return 'ok'
}

/** 数据健康接口里有问题的项数（状态不是正常、停用的都算）。接口读不到时返回 null。 */
async function anomalyCount(h) {
  const health = await h.apiJSON('/api/data/health')
  if (!health) return null
  const list = health.domains ?? health.items ?? []
  return list.filter((d) => d && d.status && !['ok', 'fresh', 'disabled', 'off', 'idle', 'not-configured'].includes(String(d.status))).length
}

/** 自动检查的 v5 结果写成步骤：首屏小字和 F 角标。 */
function recordV5Gates(h, result, what) {
  const v5 = result?.v5
  if (!v5) return h.record('info', `${what}：v5 检查`, '提取失败，见 results.json')
  const st = v5.smallText
  h.record(st.pass ? 'pass' : 'fail', `${what}：首屏解释性小字 ≤${st.limit}`,
    `首屏 ${st.firstScreen} 条（整页 ${st.page}；README 口径整页 ${st.raw.page}、首屏 ${st.raw.firstScreen}）${st.items.length ? `；例：${st.items.slice(0, 3).map((i) => `「${i.text}」`).join('')}` : ''}`)
  const fb = v5.fBadges
  h.record(fb.pass ? 'pass' : 'fail', `${what}：可见 F 角标为 0`, fb.count ? `${fb.count} 个（${formatFIds(fb.ids)}）@ ${fb.where.join('、')}` : '0 个')
}

/** /api/home/my-day 里 event 类原因（本周我的事件）的条数；接口读不到返回 null。 */
export function myDayEventCount(myDay) {
  if (!myDay) return null
  const rows = Array.isArray(myDay.rows) ? myDay.rows : []
  return rows.reduce((n, row) => n + (row?.reasons ?? []).filter((r) => r?.kind === 'event').length, 0)
}

async function usInstalled(h) {
  const status = await h.apiJSON('/api/us/status')
  return status?.installed === true
}

const V5_SCENARIOS = [
  {
    id: 'U1', suite: 'v5',
    dims: ['A', 'B', 'C', 'F', 'H', 'I'],
    title: '开盘前看隔夜和今天要关注什么',
    phase: 'pre',
    pass: '今日页首屏不滚动看到：隔夜美股一行、数据异常（有问题时）、有情况的自选和持仓、本周我的事件、重要资讯前 3 条；首屏解释性小字 ≤12 条；可见 F 角标 0 个',
    async run(h) {
      await h.goto('#/today')
      await h.shot('first-screen')
      // 1. 隔夜美股一行：插件没装时不适用；不在显示时段（美股收盘后到 A 股 09:30）记未观察。
      if (!(await usInstalled(h))) h.record('info', '隔夜美股一行', '美股插件没装，这一行不出现是预期行为')
      else {
        const card = await h.find(OVERNIGHT, { timeout: 4000 })
        const overnight = await h.apiJSON('/api/us/overnight')
        if (!card) h.record(overnight?.show === false ? 'not-observed' : 'fail', '隔夜美股一行', overnight?.show === false ? '不在显示时段，需北京时间早上复跑' : `接口 show=${overnight?.show}，首页没有这一行`)
        else {
          const at = await inFirstScreen(h, card)
          const box = await card.boundingBox().catch(() => null)
          h.record(at.ok ? 'pass' : 'fail', '隔夜美股一行在首屏', `顶部 y=${at.top}，高 ${box ? Math.round(box.height) : '—'}px${box && box.height > 60 ? '（是一张卡，不是一行）' : ''}`)
        }
      }
      // 2. 数据异常横幅（只在有问题时出现）
      const anomalies = await anomalyCount(h)
      const banner = await h.find(V5.dataBanner, { timeout: 1500 })
      if (banner) {
        const at = await inFirstScreen(h, banner)
        h.record(anomalies === 0 ? 'fail' : at.ok ? 'pass' : 'fail', '数据异常横幅', `${anomalies === 0 ? '没有异常却出现了横幅' : `接口异常 ${anomalies ?? '未知'} 项`}；顶部 y=${at.top}`)
      } else if (anomalies === 0) h.record('pass', '数据异常横幅', '当前没有异常，不占位')
      else {
        const card = await h.find(['[data-ux-block="data-status"]'], { timeout: 1000 })
        h.record('not-live', '数据异常横幅（W1 DataBanner，W6 挂上）', `接口异常 ${anomalies ?? '未知'} 项；现状${card ? '是常驻的“数据状态”卡' : '没有横幅也没有数据状态卡'}`)
      }
      // 3–5. 有情况的自选和持仓、本周我的事件、重要资讯前 3 条。
      // 本周事件（W6 约定）：/api/home/my-day 里有 event 类原因时 week-events 必须在首屏；没有事件时整块不渲染也算通过。
      const events = myDayEventCount(await h.apiJSON('/api/home/my-day'))
      for (const [label, sels] of [['有情况的自选和持仓（我的今天）', ['[data-ux-block="my-day"]']], ['本周我的事件', ['[data-ux-block="week-events"]']], ['重要资讯', ['[data-ux-block="important-news"]']]]) {
        // 首屏找不到时整页滚一遍再找（下方区块可能是滚到才挂载），用来报告它在哪。
        const block = (await h.find(sels, { timeout: 2500 })) ?? (await h.find(sels, { timeout: 2500, scroll: true }))
        if (label === '本周我的事件' && events === 0) {
          h.record(block ? 'info' : 'pass', '本周我的事件', `接口里本周没有事件（event 类原因 0 条）；${block ? '页面上仍有这一块' : '这一块不渲染'}`)
          continue
        }
        if (!block) { h.record('fail', `${label}在首屏`, `整页都没有这一块${label === '本周我的事件' ? `（接口里 event 类原因 ${events ?? '未知'} 条）` : ''}`); continue }
        const at = await inFirstScreen(h, block)
        if (label === '重要资讯') {
          const visible = await block.locator('[data-ux-block="news-item"], li').evaluateAll((els, vh) => els.filter((el) => { const r = el.getBoundingClientRect(); return r.height > 0 && r.bottom <= vh }).length, h.viewport.height).catch(() => 0)
          h.record(at.ok && visible >= 3 ? 'pass' : 'fail', '重要资讯前 3 条在首屏', `顶部 y=${at.top}；首屏内露出 ${visible} 条`)
          continue
        }
        h.record(at.ok ? 'pass' : 'fail', `${label}在首屏`, `顶部 y=${at.top}${label === '本周我的事件' ? `；接口里 event 类原因 ${events ?? '未知'} 条` : ''}`)
      }
      // 6–7. 首屏小字与 F 角标（check 会整页滚动一遍，所以放在首屏定位之后）
      const result = await h.check('今日页整页')
      recordV5Gates(h, result, '今日页')
      await h.shot('full', { fullPage: true })
    },
  },
  {
    id: 'U2', suite: 'v5',
    dims: ['A', 'B', 'G', 'H'],
    title: '盘中盯自选和异动',
    phase: 'intraday',
    pass: 'A 股看盘左栏有情况的行带 ●，悬停能看原因；紧急资讯不遮挡逐笔和涨跌家数；告警触发出现在消息中心的“告警”标签（盘中做不到就标“未观察”）',
    async run(h) {
      await h.goto(`#/watch/stock/${h.code}`)
      await h.shot('watch')
      const list = await h.find(V5.marketList, { timeout: 3000 })
      if (!list) {
        const old = await h.find(['[data-ux-block="watchlist"]'], { timeout: 2000 })
        h.record('not-live', '左栏有情况的行带 ●（W1 MarketList，W3 接 /api/home/my-day）', old ? '现状左栏是 watchlist，没有 ● 标记' : '左栏没找到')
      } else {
        const flagged = h.page.locator(`${MARKET_LIST_ROWS}:has([data-flag])`)
        const n = await flagged.count()
        if (!n) h.record('info', '左栏 ● 标记', '没有带 ● 的行（今天自选和持仓都没有情况时正常）')
        else {
          const dot = flagged.first().locator('[data-flag]').first()
          await dot.hover().catch(() => {})
          await h.page.waitForTimeout(400)
          const tip = (await h.page.locator('[role=tooltip]:visible').first().innerText().catch(() => '')) || (await dot.getAttribute('title').catch(() => '')) || ''
          h.record(tip ? 'pass' : 'fail', '悬停 ● 看原因', `${n} 行带 ●；悬停：${tip.replace(/\s+/g, ' ').slice(0, 80) || '没有原因'}`)
          await h.shot('flag-tip')
        }
      }
      const result = await h.check('A 股看盘')
      const occ = result.v5?.occlusion
      if (!occ?.observed) h.record('not-observed', '紧急资讯不遮挡逐笔和涨跌家数', '本次没有紧急资讯弹出')
      else if (!occ.bar) h.record('not-live', '紧急资讯单行条（W2：notification，v7 N1 起外层 data-notify-placement="float"）', '现状弹出的是右下角卡片，按卡片判遮挡')
      if (occ?.observed) h.record(occ.hits.length ? 'fail' : 'pass', '紧急资讯不遮挡逐笔和涨跌家数', occ.hits.length ? occ.hits.map((x) => `${x.notice} 盖住 ${x.covered}`).join('；') : '弹出的通知没有压住受保护区域')
      const alerts = await messageCenterAlerts(h)
      h.record(alerts === 'ok' ? 'pass' : alerts === 'no-tab' ? 'fail' : 'not-live', '消息中心有“告警”标签（W2）', alerts === 'ok' ? '能切到告警标签' : alerts === 'no-tab' ? '消息中心没有告警标签' : '顶栏没有消息中心（现状是铃铛和单独的告警图标）')
      h.record('not-observed', '告警触发出现在“告警”标签', marketPhase() === 'intraday' ? '需要有规则在盘中触发；脚本不造告警' : '不在交易时段，需盘中复跑')
    },
  },
  {
    id: 'U3', suite: 'v5',
    dims: ['A', 'B', 'D', 'F'],
    title: '看一只 A 股（盘面 + F10）',
    phase: 'any',
    pass: '⌘K 一步打开；下方面板可以拉到 440px，财务估值标签不滚动就能看到近 4 期；名称完整（“贵州茅台”加 XD 小标签）',
    async run(h) {
      await h.goto('#/today')
      const pal = await paletteSearch(h, h.code)
      if (!pal) h.record('fail', '⌘K 打开看盘', 'Ctrl+K 没有打开命令面板')
      else {
        await h.shot('palette')
        await h.press('Enter', `回车打开 ${h.code}`)
        const landed = await h.page.evaluate(() => location.hash)
        h.record(landed.includes(h.code) ? 'pass' : 'fail', '⌘K 一步打开', `1 次快捷键 + 输入 + 回车，落在 ${landed}（首条：${(pal.options[0] ?? '').slice(0, 30)}）`)
      }
      if (!(await h.page.evaluate((code) => location.hash.includes(code), h.code))) await h.goto(`#/watch/stock/${h.code}`)
      await h.shot('quote')
      const bottom = await h.find(V5.terminalBottom, { timeout: 5000 })
      if (!bottom) h.record('fail', '下方面板', '没找到下方资料面板')
      else {
        const before = Math.round((await bottom.boundingBox())?.height ?? 0)
        const handle = await h.find(V5.bottomResize, { timeout: 1500 })
        if (!handle) h.record('not-live', '下方面板拉到 440px（W1 TerminalLayout，W3 使用）', `现在 ${before}px，没有拖拽手柄`)
        else {
          await handle.focus().catch(() => {})
          for (let i = 0; i < 30; i++) await h.page.keyboard.press('ArrowUp')
          await h.page.waitForTimeout(500)
          const after = Math.round((await bottom.boundingBox())?.height ?? 0)
          h.record(after >= 430 ? 'pass' : 'fail', '下方面板拉到 440px', `${before}px → ${after}px（键盘 ↑ 30 次）`)
        }
        const tab = await h.find(['[role=tab]:has-text("财务估值")'], { timeout: 1500 })
        const fallback = tab ? null : await h.find(['[data-ux-block="detail-tabs"] [role=tab]:has-text("财务")', '[data-ux-block="detail-tabs"] button:has-text("财务")'], { timeout: 1500 })
        if (!tab) h.record('not-live', '“财务估值”合并标签（W3）', fallback ? '现状是单独的“财务”标签，按它观测近几期' : '没有财务相关标签')
        const target = tab || fallback
        if (target) {
          await h.click(target, `切到“${tab ? '财务估值' : '财务'}”`)
          await h.page.waitForTimeout(800)
          const periods = await bottom.evaluate((root, source) => {
            const box = root.getBoundingClientRect()
            const re = new RegExp(source, 'g')
            const seen = new Set()
            for (const el of Array.from(root.querySelectorAll('th,td,span,div'))) {
              if (el.children.length) continue
              const r = el.getBoundingClientRect()
              if (r.height === 0 || r.top < box.top || r.bottom > box.bottom || r.left < box.left || r.right > box.right) continue
              for (const m of (el.textContent || '').matchAll(re)) seen.add(m[0].replace(/\s+/g, ''))
            }
            return Array.from(seen)
          }, PERIOD.source).catch(() => [])
          h.record(periods.length >= 4 ? 'pass' : 'fail', '财务不滚动看到近 4 期', `面板可见区域内 ${periods.length} 期：${periods.slice(0, 6).join('、') || '无'}`)
          await h.shot('finance', { locator: bottom })
        }
      }
      const head = await h.find(['[data-ux-block="quote-head"]'], { timeout: 3000 })
      if (head) {
        const text = (await head.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
        const glued = /(?:^|\s)(XD|XR|DR)\p{Script=Han}/u.test(text)
        const tagged = await head.locator('[data-ux-block="sec-prefix"]').count().catch(() => 0)
        h.record(glued ? 'fail' : 'pass', '名称完整（XD 等前缀拆成小标签）', `报价头：「${text.slice(0, 40)}」${glued ? '，前缀和名称连在一起' : ''}${tagged ? `，前缀小标签 ${tagged} 个` : ''}`)
      }
      await h.check('A 股看盘（个股）')
    },
  },
  {
    id: 'U4', suite: 'v5',
    dims: ['A', 'B', 'D', 'F', 'H'],
    title: '看一只美股',
    phase: 'any',
    pass: '顶栏点 1 次就进美股页；⌘K 输入“美股”时第一条是页面；布局和 A 股一致；右栏没有规则说明墙；插件卡上有“打开美股看盘”',
    async run(h) {
      if (!(await usInstalled(h))) {
        h.record('info', '美股插件', '没装：U4 不适用（入口不出现是预期行为，见 S22）')
        return
      }
      await h.goto('#/today')
      const entry = await h.find(NAV_LINK('美股'), { timeout: 2500 })
      if (!entry) h.record('not-live', '顶栏市场组“美股”（W2）', '顶栏没有“美股”')
      else {
        await h.click(entry, '点顶栏“美股”')
        const landed = await h.page.evaluate(() => location.hash)
        h.record(/^#\/us(?:$|[/?])/.test(landed) ? 'pass' : 'fail', '顶栏 1 次点击进美股页', `落在 ${landed}`)
      }
      const pal = await paletteSearch(h, '美股')
      if (pal) {
        const top = pal.options[0] ?? ''
        const isPage = /页面|美股看盘|^美股(?:\s|$)/.test(top) && !/设置|\d{6}/.test(top)
        h.record(isPage ? 'pass' : 'fail', '⌘K 输入“美股”第一条是页面', `首条「${top.slice(0, 40) || '暂无匹配结果'}」；其后：${pal.options.slice(1, 3).map((o) => o.slice(0, 20)).join(' / ')}`)
        await h.shot('palette')
        await h.page.keyboard.press('Escape')
      } else h.record('fail', '⌘K 输入“美股”', 'Ctrl+K 没有打开命令面板')
      const page = await h.gotoFeature('#/us', V5.usPage, '美股页 #/us（W2 页面壳，W4 三栏）')
      if (!page) {
        h.record('not-live', '美股页 #/us', '按现状打开 #/watch?kind=us 观测')
        await h.goto('#/watch?kind=us&code=QQQ')
        await h.find(['[data-ux-block="us-watch"]'], { timeout: 8000 })
      }
      await h.shot('us')
      const terminal = await h.find(V5.terminal, { timeout: 1500 })
      h.record(terminal ? 'pass' : 'not-live', '布局和 A 股一致（TerminalLayout 三栏）', terminal ? '用了 TerminalLayout' : '没有 TerminalLayout（W4）')
      const rules = await h.find(['[data-ux-block="us-security"]'], { timeout: 1500 })
      if (rules) {
        const text = (await rules.innerText().catch(() => '')).replace(/\s+/g, ' ')
        h.record(/LULD|PDT|熔断|交易时段/.test(text) ? 'fail' : 'pass', '右栏没有规则说明墙', `右栏“今天与规则”${text.length} 字：${text.slice(0, 80)}`)
      } else h.record('pass', '右栏没有规则说明墙', '没有 us-security 规则栏')
      await h.check('美股页')
      await h.goto('#/system/plugins')
      const card = h.page.locator('[data-ux-block="plugin-market"] .panel, [data-ux-block="plugin-card"]').filter({ hasText: '美股' }).first()
      const open = card.locator(':is(a,button):has-text("打开美股看盘")').first()
      const has = (await card.count()) > 0 && (await open.count()) > 0
      h.record(has ? 'pass' : 'not-live', '插件卡上有“打开美股看盘”（W10）', has ? '有' : '插件卡上没有这个按钮')
    },
  },
  {
    id: 'U5', suite: 'v5',
    dims: ['A', 'D', 'H'],
    title: '看一个加密币，并新增一个',
    phase: 'any',
    pass: '左栏点 1 次切换；在左栏搜索 DOGE，★ 后出现在列表里并开始回填；全程不用打开抽屉',
    async run(h) {
      const root = await h.gotoFeature('#/markets/crypto', ['[data-ux-block="crypto"]', '[data-ux-block="crypto-archive"]', '[data-ux-block="crypto-setup"]', 'main section'], '加密行情页')
      if (!root) return
      await h.shot('crypto')
      const list = await h.find(V5.marketList, { timeout: 2500 })
      if (!list) {
        h.record('not-live', '左栏交易对列表（W5）', '现状交易对在顶部切换，增删要开“交易所与代理”抽屉改逗号文本')
      } else {
        const rows = h.page.locator(MARKET_LIST_ROWS)
        if ((await rows.count()) >= 2) {
          const before = await h.page.evaluate(() => location.hash)
          await h.click(rows.nth(1), '点左栏第二个交易对')
          const after = await h.page.evaluate(() => location.hash)
          h.record(after !== before ? 'pass' : 'fail', '左栏点 1 次切换', `${before} → ${after}`)
        } else h.record('info', '左栏点 1 次切换', '列表不足 2 行')
        const search = list.locator('input').first()
        if (await search.count()) {
          await search.fill('DOGE')
          await h.page.waitForTimeout(1500)
          await h.settle(6000)
          const hit = await list.getByText(/DOGE/).first().isVisible().catch(() => false)
          h.record(hit ? 'pass' : 'fail', '左栏搜索 DOGE', hit ? '有结果' : '没有 DOGE')
          await h.shot('search-doge')
          h.record('not-observed', '★ 后出现在列表里并开始回填', '★ 会写 crypto.symbols，脚本不点；在临时实例上手工验证')
          await search.fill('')
        } else h.record('fail', '左栏搜索框', '列表里没有搜索框')
      }
      const drawer = await h.find(['[data-ux-block="crypto-drawer"]'], { timeout: 800 })
      h.record(drawer ? 'fail' : 'pass', '全程不用打开抽屉', drawer ? '抽屉是打开的' : '没打开抽屉')
      await h.check('加密行情')
    },
  },
  {
    id: 'U6', suite: 'v5',
    dims: ['A', 'C', 'E', 'F'],
    title: '找机会选股',
    phase: 'post',
    pass: '点方案标签后结果表在首屏；每个方案只显示一个战绩徽章；列名缩写可以悬停',
    async run(h) {
      await h.goto('#/screener')
      const presets = h.page.locator('[data-ux-block="preset"]')
      const n = await presets.count()
      if (!n) { h.record('fail', '方案标签', '没有 data-ux-block=preset'); return }
      const chips = await presets.evaluateAll((els) => els.map((el) => el.querySelectorAll('[data-ux-block="track-record"]').length))
      const words = await presets.evaluateAll((els) => els.map((el) => (el.innerText.match(/回测|上线|年化|超额|样本/g) ?? []).length))
      // v6 W3 的徽章是“回测超额 +x% · 上线 n/30”，一个徽章本身就有 3 个战绩字样（回测、超额、上线）。
      h.record(chips.every((c) => c <= 1) && words.every((c) => c <= 3) ? 'pass' : 'fail', '每个方案只显示一个战绩徽章', `${n} 个方案；战绩组件 ${chips.join('/')} 个；战绩字样 ${words.join('/')} 处`)
      const badge = (await presets.first().locator('[data-ux-block="track-record"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
      const wording = badgeWording(badge)
      h.record(wording === 'v6' ? 'pass' : wording === 'v5' ? 'not-live' : 'info', '徽章把回测数字写成“回测超额”（v6 W3）', badge ? `「${badge}」：${BADGE_NOTE[wording]}` : '第一个方案没有徽章')
      await h.click(presets.first(), '点第一个方案')
      const table = await h.find(['[data-ux-block="screener-result"] table', 'main table'], { timeout: 8000 })
      if (!table) h.record('fail', '结果表在首屏', '没有结果表')
      else {
        const at = await inFirstScreen(h, table)
        h.record(at.ok ? 'pass' : 'fail', '结果表在首屏', `结果表顶部 y=${at.top}`)
        const heads = await table.locator('thead th').evaluateAll((ths) => ths.map((th) => ({ text: th.innerText.replace(/\s+/g, ' ').trim(), term: !!th.querySelector('[tabindex="0"][aria-label],[aria-describedby],[data-term],abbr[title]') || !!th.getAttribute('title') })))
        const abbr = heads.filter((x) => /[A-Z]{2,}|（|\(/.test(x.text))
        h.record(abbr.length && abbr.every((x) => x.term) ? 'pass' : abbr.length ? 'fail' : 'info', '列名缩写可以悬停', abbr.length ? abbr.map((x) => `${x.text}${x.term ? '✓' : '✗'}`).join(' ') : '没有缩写列名')
      }
      await h.shot('result')
      await h.check('选股结果')
    },
  },
  {
    id: 'U7', suite: 'v5',
    dims: ['A', 'B', 'E', 'F'],
    title: '复盘战绩（v6 起是“信号表现”）',
    phase: 'post',
    pass: '回测和上线分两组列，一格一个来源；上线没攒够写“积累中 n/30”，不写“样本不足”；表头吸顶；“怎么用”只在 L3 抽屉里；没有“值得信 / 待观察 / 不建议参考”',
    async run(h) {
      // v6 W0 重写：v5 的“信号战绩”一格只放一个值（有回测取回测）；v6 W3 改成“历史回测 ｜ 上线以来”两组列（6.4 节）。
      await h.goto('#/strategy/signals')
      await h.shot('signals')
      const table = await h.find(['[data-ux-block="signal-table"] table', 'main table'], { timeout: 8000 })
      if (!table) { h.record('fail', '信号表', '没有表格'); return }
      const stats = await table.evaluate((t) => {
        const cells = Array.from(t.querySelectorAll('tbody td'))
        const tagged = t.querySelectorAll('[data-evidence="backtest"],[data-evidence="live"]').length
        const mixed = cells.filter((td) => (td.querySelector('[data-evidence="backtest"]') && td.querySelector('[data-evidence="live"]')) || (/回测/.test(td.innerText) && /上线/.test(td.innerText))).length
        const sticky = Array.from(t.querySelectorAll('thead th, thead')).some((el) => getComputedStyle(el).position === 'sticky')
        const head = (t.tHead ? t.tHead.innerText : '').replace(/\s+/g, ' ')
        return { cells: cells.length, tagged, mixed, sticky, head }
      })
      const twoGroups = /历史回测/.test(stats.head) && /上线以来/.test(stats.head)
      if (!stats.tagged && !twoGroups) h.record('not-live', '回测、上线分两组列（v6 W3）', `表头「${stats.head.slice(0, 80)}」`)
      else h.record(twoGroups ? 'pass' : 'fail', '回测、上线分两组列', `表头「${stats.head.slice(0, 80)}」；带来源标签的数字 ${stats.tagged} 个`)
      h.record(stats.mixed ? 'fail' : 'pass', '一格一个来源', `${stats.cells} 格里 ${stats.mixed} 格同时有回测和上线`)
      const main = await h.page.locator('main').innerText().catch(() => '')
      const insufficient = (main.match(/样本不足/g) ?? []).length
      const progress = (main.match(/积累中\s*\d{1,3}\s*\/\s*30|\b\d{1,3}\s*\/\s*30\b/g) ?? []).length
      h.record(insufficient ? 'fail' : 'pass', '没攒够写“积累中 n/30”，不写“样本不足”', `“样本不足”${insufficient} 处；“n/30”进度 ${progress} 处`)
      h.record(stats.sticky ? 'pass' : 'fail', '表头吸顶', stats.sticky ? '表头 position: sticky' : '表头不吸顶')
      const howto = await h.textVisible(/怎么用这张表|怎么用/)
      h.record(howto ? 'fail' : 'pass', '“怎么用”只在 L3 抽屉里', howto ? '页面上常驻“怎么用”说明' : '页面上没有常驻')
      const result = await h.check('信号表现')
      recordV5Gates(h, result, '信号表现')
      recordV6Gates(h, result, '信号表现')
    },
  },
  {
    id: 'U8', suite: 'v5',
    dims: ['A', 'B', 'C', 'D', 'H'],
    title: '看数据对不对',
    phase: 'any',
    pass: '状态胶囊显示异常数；首页横幅能“修复全部”；数据健康页首屏是异常表，没有日志墙（数值本身对不对由 D 包验收）',
    async run(h) {
      const anomalies = await anomalyCount(h)
      await h.goto('#/today')
      const capsule = await h.find(V5.statusCapsule, { timeout: 2000 })
      if (!capsule) {
        const dot = await h.find(HEALTH_DOT, { timeout: 1500 })
        h.record('not-live', '状态胶囊显示异常数（W2）', `接口异常 ${anomalies ?? '未知'} 项；现状${dot ? `是数据状态点（${(await dot.getAttribute('data-status')) || '—'}）` : '顶栏没有数据状态'}`)
      } else {
        const text = (await capsule.innerText().catch(() => '')).replace(/\s+/g, ' ')
        const shows = /\d+\s*异常/.test(text)
        h.record(anomalies ? (shows ? 'pass' : 'fail') : (shows ? 'fail' : 'pass'), '状态胶囊显示异常数', `胶囊「${text.slice(0, 30)}」；接口异常 ${anomalies ?? '未知'} 项`)
      }
      const fixAll = await h.find(['[data-ux-block="data-banner"] button:has-text("修复全部")', 'main button:has-text("修复全部")'], { timeout: 1500 })
      if (fixAll) h.record('pass', '首页横幅能“修复全部”', '找到（脚本不点：会按顺序调修复接口）')
      else if (anomalies === 0) h.record('info', '首页横幅能“修复全部”', '当前没有异常，横幅不出现')
      else h.record('not-live', '首页横幅能“修复全部”（W1 DataBanner，W6 挂上）', `接口异常 ${anomalies ?? '未知'} 项，首页没有“修复全部”`)
      await h.goto('#/system/data')
      await h.page.waitForFunction(() => !/正在检查各项数据/.test(document.body.innerText), null, { timeout: 30000 }).catch(() => {})
      await h.settle()
      await h.shot('data-page')
      const table = await h.find(['[data-ux-block="anomaly-table"]', 'main table'], { timeout: 3000 })
      const at = table ? await inFirstScreen(h, table) : { ok: false, top: null }
      h.record(at.ok ? 'pass' : 'fail', '数据健康页首屏是异常表', table ? `第一张表顶部 y=${at.top}` : '首屏没有表格')
      const logWall = await h.page.evaluate((vh) => Array.from(document.querySelectorAll('main pre, main [data-ux-block="job-log"]')).filter((el) => { const r = el.getBoundingClientRect(); return r.height > 80 && r.top < vh && r.bottom > 0 }).length, h.viewport.height)
      h.record(logWall ? 'fail' : 'pass', '首屏没有日志墙', logWall ? `首屏有 ${logWall} 块日志` : '没有')
      const result = await h.check('数据健康页')
      recordV5Gates(h, result, '数据健康页')
    },
  },
  {
    id: 'U9', suite: 'v5',
    dims: ['A', 'D', 'H'],
    title: '装插件后找到它的功能',
    phase: 'any',
    pass: '装好后卡片上有“打开 …”主按钮，点 1 次直达',
    async run(h) {
      await h.goto('#/system/plugins')
      await h.shot('plugins')
      const plugins = await h.apiJSON('/api/plugins')
      const installed = (plugins?.items ?? []).filter((p) => p.installed)
      h.record('info', '已装插件', installed.map((p) => `${p.name}${p.enabled === false ? '（停用）' : ''}`).join('、') || '没有')
      const open = h.page.locator('main :is(a,button)').filter({ hasText: /^\s*打开\s*\S+/ })
      const n = await open.count()
      if (!n) { h.record('not-live', '插件卡“打开 …”主按钮（W10）', `已装 ${installed.length} 个插件，卡片上都没有“打开 …”按钮`); return }
      const label = (await open.first().innerText().catch(() => '')).trim()
      await h.click(open.first(), `点“${label}”`)
      const landed = await h.page.evaluate(() => location.hash)
      h.record(/^#\/system\/plugins/.test(landed) ? 'fail' : 'pass', '点 1 次直达', `“${label}”→ ${landed}`)
      await h.shot('target')
    },
  },
  {
    id: 'U10', suite: 'v5',
    dims: ['A', 'C', 'D'],
    title: '改一个设置',
    phase: 'any',
    pass: '保持 4 分以上；说明一行；设置项搜索可用',
    async run(h) {
      await h.goto('#/system/settings')
      await h.shot('settings')
      const descs = await h.page.locator('.setting-row-desc, [data-setting-desc]').evaluateAll((els) => els.filter((el) => el.getClientRects().length).map((el) => {
        const lh = parseFloat(getComputedStyle(el).lineHeight) || 18
        return { len: el.innerText.replace(/\s+/g, '').length, lines: Math.round(el.getBoundingClientRect().height / lh) }
      }))
      const over = descs.filter((d) => d.len > 20 || d.lines > 1)
      h.record(descs.length && !over.length ? 'pass' : descs.length ? 'fail' : 'info', '说明一行（≤20 字）', `当前分组 ${descs.length} 条说明，${over.length} 条超过 20 字或不止一行`)
      const search = await h.find(['[data-ux-block="settings-search"] input', 'main input[type=search]', 'main input[placeholder*="搜索设置"]'], { timeout: 1500 })
      if (!search) h.record('not-live', '设置项搜索', '设置页没有搜索框（⌘K 可以搜设置项，见 S19）')
      else {
        // 现状（v4 P7）是带下拉结果的搜索框（combobox → listbox）；也认直接筛掉设置行的做法。
        const before = await h.page.locator('[data-setting-key]').count()
        await search.fill('通知')
        await h.page.waitForTimeout(800)
        const after = await h.page.locator('[data-setting-key]:visible').count()
        const options = await h.page.locator('[role=listbox] [role=option]:visible').count()
        h.record(options > 0 || (after > 0 && after < before) ? 'pass' : 'fail', '设置项搜索可用', `搜“通知”：下拉结果 ${options} 条；设置行 ${before} → ${after}`)
        await h.shot('settings-search')
        await search.fill('')
      }
      const result = await h.check('系统设置')
      recordV5Gates(h, result, '系统设置')
    },
  },
  {
    id: 'U11', suite: 'v5',
    dims: ['A', 'B', 'D', 'F'],
    title: '模拟下单 / 按建议调仓',
    phase: 'post',
    pass: '保持 4 分以上；按钮文字带“模拟”；风控拦截原因就地显示',
    async run(h) {
      await h.goto(`#/watch/stock/${h.code}`)
      const quick = await h.find(['[data-ux-block="quick-order"]', 'section[aria-label="快捷模拟下单"]'], { timeout: 6000 })
      if (!quick) h.record('fail', '看盘快捷模拟下单', '右栏没有快捷下单')
      else {
        // 收起时先展开（只是界面开合，不下单）；方向切换（买入 / 卖出分段）不算下单按钮。
        // 悬浮通知可能压在这块上面（看盘页右下角的“还有 N 条通知”），直接触发按钮的 click，不靠鼠标坐标。
        const expand = quick.locator('button[aria-expanded="false"]').filter({ hasText: '展开' }).first()
        if (await expand.isVisible().catch(() => false)) {
          await expand.evaluate((el) => el.click()).catch(() => {})
          await h.page.waitForTimeout(1000)
          h.note('展开快捷下单（只展开，不下单）')
        }
        const texts = await quick.locator('button').evaluateAll((els) => els
          .filter((el) => el.getClientRects().length && !el.closest('.seg,[role=radiogroup]') && !el.classList.contains('qo-sum') && !el.hasAttribute('aria-pressed') && !el.hasAttribute('aria-expanded'))
          .map((el) => el.innerText.replace(/\s+/g, ' ').trim()).filter((t) => /买|卖|下单|提交/.test(t)))
        h.record(texts.length && texts.every((t) => /模拟/.test(t)) ? 'pass' : texts.length ? 'fail' : 'info', '下单按钮文字带“模拟”', texts.join('、') || `没有下单按钮（${(await quick.innerText().catch(() => '')).replace(/\s+/g, ' ').slice(0, 60)}）`)
        await h.shot('quick-order', { locator: quick })
      }
      await h.goto('#/portfolio')
      await h.shot('portfolio')
      const rebalance = await h.find(['[data-ux-block="rebalance"]', 'main button:has-text("调仓")', 'main a:has-text("调仓")'], { timeout: 4000 })
      if (rebalance) {
        const text = (await rebalance.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
        h.record(/模拟/.test(text) ? 'pass' : 'fail', '调仓入口文字带“模拟”', `「${text.slice(0, 30)}」`)
      } else h.record('info', '调仓入口', '持仓页没找到调仓入口')
      h.record('not-observed', '风控拦截原因就地显示', '脚本不下单；在临时实例上手工构造一笔会被拦截的模拟单验证')
      const result = await h.check('持仓页')
      recordV5Gates(h, result, '持仓页')
      const canvas = result.v5?.nameCode?.canvas ?? []
      h.record(canvas.length ? 'fail' : 'pass', '图表坐标轴名称 + 代码（持仓收益归因纵轴）', canvas.length ? canvas.map((c) => `「${c.where}」只有代码 ${c.codes.join('、')}`).join('；') : `${result.v5?.nameCode?.charts ?? 0} 张图没有只写代码的坐标轴`)
    },
  },
  {
    id: 'U12', suite: 'v5',
    dims: ['A', 'D', 'G', 'H'],
    title: '设价格告警，事后查看',
    phase: 'intraday',
    pass: '看盘页可以就地设；触发记录在消息中心“告警”标签；顶栏不再有单独的闹钟图标',
    async run(h) {
      await h.goto(`#/watch/stock/${h.code}`)
      const inPlace = await h.find(['[data-ux-block="price-alert"]', 'main button:has-text("告警")', 'main button:has-text("提醒")', 'main [aria-label*="告警"]', 'main [aria-label*="价格提醒"]'], { timeout: 3000 })
      h.record(inPlace ? 'pass' : 'fail', '看盘页可以就地设告警', inPlace ? `入口「${((await inPlace.innerText().catch(() => '')) || (await inPlace.getAttribute('aria-label')) || '').replace(/\s+/g, ' ').slice(0, 20)}」` : '看盘页没有告警入口')
      // 消息中心本身（W2：资讯与告警合在一起）不算单独的闹钟图标。
      const alarm = await h.page.locator('header :is(button,a)').evaluateAll((els) => els.filter((el) => {
        const label = `${el.getAttribute('aria-label') ?? ''}${el.getAttribute('title') ?? ''}`
        return el.getClientRects().length && /告警|闹钟|盯盘/.test(label) && !/^消息中心/.test(label) && !el.closest('[data-ux-block="message-center"]')
      }).map((el) => el.getAttribute('aria-label') || el.getAttribute('title')))
      h.record(alarm.length ? 'fail' : 'pass', '顶栏没有单独的闹钟图标', alarm.length ? `顶栏有：${alarm.join('、')}` : '没有')
      const alerts = await messageCenterAlerts(h)
      h.record(alerts === 'ok' ? 'pass' : alerts === 'no-tab' ? 'fail' : 'not-live', '触发记录在消息中心“告警”标签（W2）', alerts === 'ok' ? '有告警标签' : alerts === 'no-tab' ? '消息中心没有告警标签' : '顶栏没有消息中心')
      h.record('not-observed', '盘中触发后在“告警”标签看到记录', '脚本不新建告警（会写入）；需盘中在临时实例上验证')
    },
  },
  {
    id: 'U13', suite: 'v5',
    dims: ['A', 'B', 'C', 'H', 'I'],
    title: '看估值与温度，并问 AI 一个问题',
    phase: 'any',
    pass: '估值页首屏只有一处缺数据警告，不出现“—°”；“历史”标签可以看到股债利差历史；问 AI 抽屉可以全屏并看到历史会话；没配模型时只有一行引导',
    async run(h) {
      await h.goto('#/research/valuation')
      await h.shot('valuation')
      const warns = await h.page.evaluate((vh) => {
        const re = /缺数据|暂时算不出|数据缺失|没有更新|未更新|数据不全|过期/
        const els = Array.from(document.querySelectorAll('main [role=alert], main [data-state="stale"], main [data-state="insufficient"], main .notice, main p, main div'))
        const hits = els.filter((el) => {
          const r = el.getBoundingClientRect()
          if (r.height === 0 || r.top >= vh || r.bottom <= 0) return false
          const own = Array.from(el.childNodes).filter((n) => n.nodeType === 3).map((n) => n.nodeValue).join('')
          return re.test(own) || (el.matches('[role=alert],[data-state],.notice') && re.test(el.innerText))
        })
        return hits.filter((el) => !hits.some((other) => other !== el && other.contains(el))).map((el) => el.innerText.replace(/\s+/g, ' ').slice(0, 40))
      }, h.viewport.height)
      h.record(warns.length <= 1 ? 'pass' : 'fail', '首屏只有一处缺数据警告', `${warns.length} 处${warns.length ? `：${warns.slice(0, 3).map((w) => `「${w}」`).join('')}` : ''}`)
      const dashDeg = await h.textVisible(/—\s*°/)
      h.record(dashDeg ? 'fail' : 'pass', '不出现“—°”', dashDeg ? '页面上有“—°”' : '没有')
      const result = await h.check('估值与温度计')
      recordV5Gates(h, result, '估值与温度计')
      await h.page.evaluate(() => window.scrollTo(0, 0))
      const tab = await h.find(['main [role=tab]:has-text("历史")'], { timeout: 1500 })
      if (!tab) h.record('not-live', '“历史”标签（W9）', '估值页没有“历史”标签；现状在 #/research/history')
      else {
        await h.click(tab, '切到“历史”')
        const erp = await h.textVisible(/股债利差|ERP/)
        h.record(erp ? 'pass' : 'fail', '“历史”标签看到股债利差历史', erp ? '有' : '没有股债利差')
        await h.shot('history')
      }
      const ai = await h.apiJSON('/api/ai/config')
      const configured = ai?.effectiveConfigured === true
      if (!configured) h.markStatus('no-model', '未配置模型：抽屉按“一行引导”验收')
      const btn = await h.find(['header button[aria-label^="问 AI"]', 'header button:has-text("问 AI")'], { timeout: 2000 })
      if (!btn) { h.record('fail', '问 AI 抽屉', '顶栏没有“问 AI”'); return }
      await h.click(btn, '点顶栏“问 AI”')
      const drawer = await h.find(['[data-ux-block="ai-drawer"]'], { timeout: 3000 })
      if (!drawer) { h.record('fail', '问 AI 抽屉', '点了没有打开'); return }
      await h.shot('ai-drawer')
      const full = await h.find(V5.aiFullscreen, { timeout: 1000 })
      const fullHref = full ? await full.getAttribute('href').catch(() => null) : null
      // 现状的“全屏”是跳到 AI 工作台页（#/research/ai）的链接，不是抽屉自己的全屏模式。
      h.record(full && !fullHref ? 'pass' : full ? 'not-live' : 'not-live', '抽屉可以全屏（W9）', full ? (fullHref ? `“全屏”是跳到 ${fullHref} 的链接，抽屉本身不能全屏` : '有全屏按钮') : '没有全屏按钮')
      const text = (await drawer.innerText().catch(() => '')).replace(/\s+/g, ' ')
      const history = /历史会话|最近对话|历史对话/.test(text)
      h.record(history ? 'pass' : 'not-live', '抽屉里看到历史会话（W9）', history ? '有' : '抽屉里没有历史会话')
      if (!configured) {
        const cards = await drawer.locator('article, .panel').count()
        h.record(cards <= 1 ? 'pass' : 'fail', '没配模型时只有一行引导', `抽屉里 ${cards} 张卡片：${text.slice(0, 80)}`)
      } else h.record('not-observed', '没配模型时只有一行引导', '实例已配置模型')
      await h.page.keyboard.press('Escape')
    },
  },
  {
    id: 'CENSUS', suite: 'v5',
    dims: ['B', 'C', 'F'],
    title: '全站普查：每页解释性小字、F 角标与 7.2 节其余检查',
    phase: 'any',
    pass: '每页首屏解释性小字 ≤12（数据健康页 ≤10）；可见 F 角标 0；名称 + 代码、满屏 0 和 —、空状态、二级导航、顶栏全部通过',
    async run(h) {
      await h.goto('#/today')
      const modules = await h.apiJSON('/api/modules')
      const usOn = await usInstalled(h)
      const bars = await h.topBar([[1280, 800]], { us: usOn, crypto: moduleOn(modules, 'crypto') })
      for (const bar of bars) {
        if (bar.notLive?.length) h.record('not-live', `顶栏 v5 结构（W2 标记 ${bar.notLive.join('、')}）`, `${bar.width} 宽：按现状结构量，文字项 ${bar.nav?.length ?? 0}、右侧控件 ${bar.controls?.length ?? 0}`)
        else h.record(bar.pass ? 'pass' : 'fail', `顶栏（${bar.width} 宽）`, bar.findings?.join('；') || '符合 5.1、5.2 节')
      }
      for (const page of CENSUS_PAGES) {
        if (page.module && !moduleOn(modules, page.module)) { h.record('info', page.label, `模块 ${page.module} 未开启，跳过`); continue }
        const landed = await h.goto(page.hash)
        const base = page.hash.split('?')[0]
        if (!(landed === base || landed.startsWith(`${base}/`) || landed.startsWith(`${base}?`))) {
          h.record(page.v5 || page.v6 ? 'not-live' : page.legacy ? 'info' : 'fail', page.label, `打开 ${page.hash}，实际落在 ${landed || '（空）'}${page.legacy ? '（旧地址已跳转）' : ''}`)
          continue
        }
        if (page.root && !(await h.find([page.root], { timeout: 3000 }))) {
          h.record('not-live', page.label, `打开 ${page.hash}，没有 ${page.root}`)
          continue
        }
        if (page.wait) {
          await h.page.waitForFunction((src) => !new RegExp(src).test(document.body.innerText), page.wait, { timeout: 60000 }).catch(() => {})
          await h.settle()
        }
        await h.shot(page.key)
        const result = await h.check(page.label)
        const v5 = result.v5
        if (!v5) { h.record('info', page.label, 'v5 提取失败'); continue }
        h.record(v5.smallText.pass && v5.fBadges.pass ? 'pass' : 'fail', page.label,
          `首屏解释性小字 ${v5.smallText.firstScreen}/${v5.smallText.limit}，F 角标 ${v5.fBadges.count}${v5.fBadges.ids.length ? `（${formatFIds(v5.fBadges.ids)}）` : ''}`)
      }
    },
  },
]

/**
 * 全站普查的页面。v5 新路由标 v5: true、v6 新页面标 v6: true：没上线时记“未上线”（v6 页面另用 root 判断，
 * 因为 #/portfolio?tab=… 在分段上线前也会停在原地址）；legacy: true 的旧地址被跳走时只记“观测”。module：对应模块关闭时跳过。
 */
export const CENSUS_PAGES = [
  { key: 'today', label: '今日', hash: '#/today' },
  { key: 'watch', label: 'A 股看盘', hash: '#/watch/stock/600519' },
  { key: 'us', label: '美股', hash: '#/us', v5: true },
  { key: 'crypto', label: '加密行情', hash: '#/markets/crypto', module: 'crypto' },
  { key: 'predict', label: 'Polymarket', hash: '#/markets/predict', module: 'predict' },
  { key: 'cloud', label: '云图', hash: '#/cloud' },
  { key: 'screener', label: '选股', hash: '#/screener' },
  { key: 'news', label: '资讯', hash: '#/news' },
  { key: 'calendar', label: '事件日历', hash: '#/news?tab=calendar' }, // v5 W11：旧地址 #/portfolio/calendar 跳到这里
  { key: 'signals', label: '信号表现', hash: '#/strategy/signals' }, // v6 W3 改名（v5 叫“信号战绩”）
  { key: 'library', label: '策略库', hash: '#/strategy/library', v6: true, root: '[data-ux-block="strategy-library"]' },
  { key: 'backtest', label: '策略回测（v5 旧页）', hash: '#/strategy/backtest', legacy: true }, // v6 W7 起跳到策略库
  { key: 'portfolio', label: '持仓', hash: '#/portfolio' },
  { key: 'follow', label: '持仓 · 策略跟踪', hash: '#/portfolio?tab=follow', v6: true, root: '[data-ux-block="strategy-bindings"]' },
  { key: 'review', label: '持仓 · 复盘', hash: '#/portfolio?tab=review', v6: true, root: '[data-ux-block="review-curve"]' },
  { key: 'plans', label: '目标组合与定投', hash: '#/portfolio/plans' },
  { key: 'valuation', label: '估值与温度计', hash: '#/research/valuation' },
  { key: 'history', label: '估值与历史', hash: '#/research/valuation?tab=history' }, // v5 W11：旧地址 #/research/history 跳到这里
  { key: 'factors', label: '因子研究', hash: '#/research/factors', wait: '因子研究计算中' },
  { key: 'notes', label: '研究笔记', hash: '#/research/notes' },
  { key: 'data', label: '数据健康', hash: '#/system/data', wait: '正在检查各项数据' },
  { key: 'plugins', label: '插件', hash: '#/system/plugins' },
  { key: 'settings', label: '系统设置', hash: '#/system/settings' },
]

/** /api/modules 里某个模块是否开启（读不到时按开启算，让页面自己说明）。 */
export function moduleOn(modules, key) {
  if (!modules) return true
  const list = Array.isArray(modules) ? modules : modules.modules ?? modules.items ?? null
  if (Array.isArray(list)) {
    const m = list.find((x) => x?.key === key || x?.name === key || x?.id === key)
    return m ? m.enabled !== false : true
  }
  if (typeof modules[key] === 'boolean') return modules[key]
  if (modules[key] && typeof modules[key] === 'object') return modules[key].enabled !== false
  return true
}

export const SCENARIOS = [...V4_SCENARIOS, ...V5_SCENARIOS, ...V6_SCENARIOS]

const SUITES = { v4: V4_SCENARIOS, v5: V5_SCENARIOS, v6: V6_SCENARIOS }

/**
 * UX_SCENARIOS 的解析：逗号分隔。整套用小写 v4 / v5 / v6（或 suite:v6），all 表示全部：
 * v4 = S1–S25，v5 = U1–U13 + CENSUS，v6 = V1–V14。场景号不分大小写，但大写的 V4、V5、V6 是单个场景（v6 W0 起），
 * 所以 “V4,V5” 跑的是场景 V4 和 V5，不是两整套。
 */
export function resolveScenarioIds(spec) {
  const out = []
  for (const raw of String(spec ?? '').split(',').map((s) => s.trim()).filter(Boolean)) {
    const suite = /^suite:/i.test(raw) ? raw.slice(6).toLowerCase() : SUITES[raw] ? raw : ''
    const ids = suite && SUITES[suite] ? SUITES[suite].map((s) => s.id) : raw.toLowerCase() === 'all' ? SCENARIOS.map((s) => s.id) : [raw.toUpperCase()]
    for (const id of ids) if (!out.includes(id)) out.push(id)
  }
  return out
}

// v7-W3：X12 的“设告警与规则表”部分、X16 里 W3 负责的 6 处断头路（方案 5.4、7.1、8.3）。UX_SCENARIOS=X12,X16。
// 触发后的站内提示、系统通知（X12 后半）和 X16 的“AI 摘要未开”徽章、加密多周期共振分别属于 N2、W2，不在这里测。
// 默认只读：设告警只填不存；UX_ALLOW_WRITE=1（临时评审容器）时才保存，并核对“从点设告警到保存不超过 3 次点击”。

/** 打开消息中心的“告警”标签并切到某一段（规则 / 触发记录）；返回告警标签的 locator，没有时返回 null。 */
async function w3AlertsSection(h, section) {
  const tabRoot = '[data-ux-block="alerts-tab"]'
  if (!(await h.page.locator(tabRoot).first().isVisible().catch(() => false))) {
    const mc = await h.find(V5.messageCenter, { timeout: 3000 })
    if (!mc) return null
    await h.click(mc, '打开消息中心')
    const tab = await h.find(['[data-ux-block="message-center"] button:has-text("告警")', '[role=tab]:has-text("告警")'], { timeout: 3000 })
    if (!tab) return null
    await h.click(tab, '切到“告警”标签')
  }
  const seg = await h.find([`${tabRoot} .seg button:has-text("${section}")`], { timeout: 3000 })
  if (seg) await h.click(seg, `切到“${section}”`)
  await h.page.waitForTimeout(2500) // 规则表的现价 30 秒批量取一次，第一次在打开时
  return h.page.locator(tabRoot).first()
}

SCENARIOS.push({
  id: 'X12', suite: 'v7',
  dims: ['A', 'B', 'C'],
  title: '盘中给一只股票设止损告警（设告警弹窗与规则表）',
  phase: 'any',
  pass: '看盘页点“设告警”：弹窗顶部有现价；一排 +3% +5% −3% −5% −8%，点 −5% 后阈值（现价 × 0.95，按价格精度）和方向“下穿”自动填好；从点“设告警”到保存不超过 3 次点击、不用打字。规则表写“名称 代码”和“现价 · 距触发 x%”；触发记录每行是链接',
  async run(h) {
    const watch = await h.apiJSON('/api/stocks/watch')
    const first = (Array.isArray(watch) ? watch : []).find((w) => w.kind === 'stock' && /^\d{6}$/.test(w.code))
    const code = first?.code ?? '600519'
    await h.goto(`#/watch/stock/${code}`)
    const btn = await h.find(['main button:has-text("设告警")'], { timeout: 8000 })
    if (!btn) { h.record('fail', '看盘页有“设告警”', '没找到按钮'); return }
    const start = h.clicks
    await h.click(btn, '点“设告警”')
    const quote = await h.find(['dialog[open] [data-alert-part="quote"]'], { timeout: 10000 })
    h.record(quote ? 'pass' : 'fail', '弹窗顶部有现价', quote ? await quote.innerText() : '没有（取不到现价时这一行不显示）')
    const presets = h.page.locator('dialog[open] [data-alert-part="presets"] button')
    const labels = (await presets.allInnerTexts().catch(() => [])).map((t) => t.trim())
    h.record(labels.join(' ') === '+3% +5% −3% −5% −8%' ? 'pass' : 'fail', '一排 5 个预设', labels.join(' ') || '没有')
    const minus5 = presets.filter({ hasText: '−5%' }).first()
    if (await minus5.isVisible().catch(() => false)) {
      await h.click(minus5, '点 −5%')
      const v = await h.page.evaluate(() => {
        const d = document.querySelector('dialog[open]')
        return { threshold: d?.querySelector('input[name=threshold]')?.value ?? '', op: d?.querySelector('select[name=op]')?.value ?? '', price: Number(d?.querySelector('[data-live-price]')?.getAttribute('data-live-price')) }
      })
      const expect = v.price > 0 ? +(v.price * 0.95).toFixed(2) : NaN
      h.record(v.op === 'lte' && Math.abs(Number(v.threshold) - expect) < 0.006 ? 'pass' : 'fail', '−5% 填好阈值和方向', `阈值 ${v.threshold}（现价 ${v.price} × 0.95 = ${expect}），方向 ${v.op === 'lte' ? '下穿' : v.op}`)
    }
    await h.shot('alert-dialog')
    if (h.allowWrite) {
      const save = await h.find(['dialog[open] button[type=submit]'])
      if (save) await h.click(save, '保存告警')
      const used = h.clicks - start
      h.record(used <= 3 ? 'pass' : 'fail', '从点“设告警”到保存不超过 3 次点击', `${used} 次`)
    } else {
      h.note('只读模式：未保存（UX_ALLOW_WRITE=1 时在临时实例上保存并核对点击次数）')
      await h.page.keyboard.press('Escape')
    }
    const rules = await w3AlertsSection(h, '规则')
    if (!rules) { h.record('not-live', '消息中心的告警标签'); return }
    const rows = await rules.evaluate((root) => [...root.querySelectorAll('li')].map((li) => ({
      name: (li.querySelector('a[data-sec], [data-sec], a')?.innerText ?? '').replace(/\s+/g, ' ').trim(),
      distance: li.querySelector('[data-alert-part="distance"]')?.innerText.replace(/\s+/g, ' ').trim() ?? '',
    })))
    if (rows.length === 0) h.record('not-observed', '规则表', '还没有告警规则')
    else {
      const codeFirst = rows.filter((r) => /^\d{6}\b/.test(r.name))
      h.record(codeFirst.length === 0 ? 'pass' : 'fail', '规则表名称在前（7.2 第 4 项）', codeFirst.length ? `代码在前：${codeFirst.map((r) => r.name).join('、')}` : rows.map((r) => r.name).join('、'))
      const withDistance = rows.filter((r) => /^(现价|收盘|午休) [\d,.]+ · (距触发|已越过阈值)/.test(r.distance))
      h.record(withDistance.length ? 'pass' : 'info', '价格规则有“现价 · 距触发”', withDistance.map((r) => `${r.name}：${r.distance}`).join('；') || '没有价格类规则或取不到现价')
    }
    await h.shot('alert-rules')
    const logs = await w3AlertsSection(h, '触发记录')
    const logStats = logs ? await logs.evaluate((root) => ({ rows: root.querySelectorAll('li').length, links: root.querySelectorAll('li > a[href^="#/"]').length })) : { rows: 0, links: 0 }
    h.record(logStats.rows === 0 ? 'not-observed' : logStats.links === logStats.rows ? 'pass' : 'fail', '触发记录每行是链接', `${logStats.links}/${logStats.rows} 行`)
    await h.page.keyboard.press('Escape')
  },
})

SCENARIOS.push({
  id: 'X16', suite: 'v7',
  dims: ['A', 'B'],
  title: '抽查断头路（W3 的 6 处）',
  phase: 'any',
  pass: '日历表里的证券 → 看盘；估值雷达的指数 → 该指数看盘（气泡同样可点）；看盘页行业标签 → 云图并定位这只股票；信号表现里一条策略 → 编辑页；一个选股方案 → 选股页且选中；告警触发记录 → 看盘。每处都是 a[href]（7.2 第 5 项）',
  async run(h) {
    const hop = async (label, link, expect) => {
      if (!link) { h.record('not-observed', label, '页面上没有可点的条目（数据为空）'); return null }
      const tag = await link.evaluate((el) => (el.tagName.toLowerCase() === 'a' && el.getAttribute('href') ? 'a[href]' : el.tagName.toLowerCase()))
      await h.click(link, label)
      const landed = await h.page.evaluate(() => location.hash)
      const ok = tag === 'a[href]' && expect(landed)
      h.record(ok ? 'pass' : 'fail', label, `${tag} → ${landed}`)
      return landed
    }
    // 1. 日历：先看“自选 + 持仓”（今天以后，空时是近 14 天已发生），没有再看全市场。
    await h.goto('#/news?tab=calendar')
    let cal = await h.find(['[data-ux-block="calendar-events"] a[data-sec]'], { timeout: 8000 })
    if (!cal) {
      const market = await h.find(['[data-calendar-range] button:has-text("全市场")'], { timeout: 3000 })
      if (market) { await h.click(market, '日历切到全市场'); cal = await h.find(['[data-ux-block="calendar-events"] a[data-sec]'], { timeout: 8000 }) }
    }
    await h.shot('calendar')
    await hop('日历表里的证券 → 看盘', cal, (x) => x.startsWith('#/watch'))
    // 2. 估值雷达：表里的指数名称；气泡点击另外截图人工确认（canvas 上的点不好定位）。
    await h.goto('#/research/valuation')
    const radar = await h.find(['[data-ux-block="valuation-radar"] tbody a[data-sec]'], { timeout: 15000, scroll: true })
    const etf = await h.page.locator('[data-ux-block="valuation-radar"] [data-jump="radar-etf"] a[href]').count().catch(() => 0)
    h.record(etf > 0 ? 'pass' : 'info', '有对应 ETF 的指数多一个链接', `${etf} 个`)
    if (radar) await h.shot('valuation-radar', { locator: h.page.locator('[data-ux-block="valuation-radar"]').first() })
    await hop('估值雷达的指数 → 该指数看盘', radar, (x) => x.startsWith('#/watch') && x.includes('index'))
    // 3. 看盘页行业标签
    const watch = await h.apiJSON('/api/stocks/watch')
    const stock = (Array.isArray(watch) ? watch : []).find((w) => w.kind === 'stock')?.code ?? '600519'
    await h.goto(`#/watch/stock/${stock}`)
    await hop('看盘页行业标签 → 云图并定位该股', await h.find(['a[data-jump="board-tag"]'], { timeout: 10000 }), (x) => x.startsWith('#/cloud') && x.includes(`code=${stock}`))
    await h.page.waitForTimeout(2500)
    await h.shot('cloud-located')
    // 4、5. 信号表现：一条我的策略、一个选股方案
    await h.goto('#/strategy/signals')
    await h.shot('signals', { fullPage: true })
    await hop('信号表现里一条策略 → 编辑页', await h.find(['tr[data-row^="strategy"] a[data-jump="signal-row"]', '[data-ux-block="signal-table"] tr:has(a[href*="strategy/edit"]) a[data-jump="signal-row"]'], { timeout: 10000 }), (x) => x.startsWith('#/strategy/edit'))
    await h.goto('#/strategy/signals')
    const preset = await h.find(['[data-ux-block="signal-table"] a[data-jump="signal-row"][href="#/screener"]'], { timeout: 10000 })
    const landed = await hop('一个选股方案 → 选股页', preset, (x) => x.startsWith('#/screener'))
    if (landed) {
      const on = await h.find(['[data-ux-block="preset"][data-on]'], { timeout: 8000 })
      h.record(on ? 'pass' : 'fail', '选股页选中了该方案', on ? await on.getAttribute('data-preset') : '没有选中的方案')
      await h.shot('screener-preset')
    }
    // 6. 告警触发记录
    await h.goto('#/today')
    const logs = await w3AlertsSection(h, '触发记录')
    await hop('告警触发记录 → 看盘', logs ? await h.find(['[data-ux-block="alerts-tab"] a[data-jump="alert-log"]'], { timeout: 3000 }) : null, (x) => x.startsWith('#/watch') || x.startsWith('#/markets/crypto'))
  },
})

// v7-W1：今日、云图、数据健康的盘中口径（v7 方案 7.1 节 X7、X8）。UX_SCENARIOS=X7,X8。只读，不写库；盘中才有的行为在非交易时段记“观测”，
// 交给注入时钟的 Go 测试（insight_today_session_test.go、home_myday_open_test.go）和前端单测。
const W1_STRIP = '[data-ux-block="market-strip"]'
const W1_SCENARIOS = [
  {
    id: 'X7', suite: 'v7',
    dims: ['A', 'G'],
    title: '交易日 09:00 打开今日页',
    phase: 'any',
    pass: '速览里没有“休市”二字（真正的休市日仍写休市）；“仓位 / 建议”一格没有“低 n 个百分点”、没有橙色字；09:30–09:35 成交额那一格写“开盘统计中”，没有百分比',
    async run(h) {
      await h.goto('#/today')
      const status = await h.apiJSON('/api/market/status')
      const holiday = status?.phase === 'holiday'
      const brief = await h.find(['.today-brief'], { timeout: 8000 })
      const briefText = brief ? (await brief.innerText().catch(() => '')).replace(/\s+/g, ' ') : ''
      if (!brief) h.record('fail', '今日速览', '没有今日速览这一行')
      else if (holiday) h.record('info', '休市日的速览', `今天休市（${status?.label ?? ''}），速览「${briefText.slice(0, 60)}」`)
      else h.record(/休市/.test(briefText.replace(/午间休市/g, '')) ? 'fail' : 'pass', '交易日速览不写“休市”', `市场状态 ${status?.phase ?? '未知'}，速览「${briefText.slice(0, 80)}」`)
      const cell = await h.page.evaluate(() => {
        const kpis = [...document.querySelectorAll('[data-ux-block="my-day"] .myday-kpis > div')]
        const pos = kpis.find((d) => /仓位/.test(d.querySelector('.k')?.textContent ?? ''))
        if (!pos) return null
        const warn = [...pos.querySelectorAll('*')].some((el) => /warn/.test(String(el.className)))
        return { text: pos.innerText.replace(/\s+/g, ' '), warn }
      })
      if (!cell) h.record('fail', '“仓位 / 建议”一格', '没有找到')
      else h.record(/个百分点|偏离/.test(cell.text) || cell.warn ? 'fail' : 'pass', '“仓位 / 建议”并排写，不相减、不标橙色', `「${cell.text}」`)
      const amount = await h.page.evaluate((sel) => [...document.querySelectorAll(`${sel} > div`)].map((d) => d.innerText.replace(/\s+/g, ' ')).find((t) => /成交额/.test(t)) ?? '', W1_STRIP)
      const market = await h.apiJSON('/api/home/market')
      const hm = /T(\d{2}):(\d{2})/.exec(market?.asOf ?? '')
      const minute = hm ? Number(hm[1]) * 60 + Number(hm[2]) : -1
      if (minute >= 9 * 60 + 30 && minute < 9 * 60 + 35 && market?.amount?.comparable) {
        h.record(/开盘统计中/.test(amount) && !/[放缩]量\s*[+−-]?\d/.test(amount) ? 'pass' : 'fail', '开盘 5 分钟成交额写“开盘统计中”', `「${amount}」`)
      } else {
        h.record('not-observed', '开盘 5 分钟成交额写“开盘统计中”', `扫描时刻 ${hm ? `${hm[1]}:${hm[2]}` : '无'} 不在 09:30–09:35；前端单测与 Go 测试覆盖。现在「${amount}」`)
      }
      await h.shot('today')
      const result = await h.check('今日页')
      recordV6Gates(h, result, '今日页')
    },
  },
  {
    id: 'X8', suite: 'v7',
    dims: ['A', 'H'],
    title: '从今日页和云图往下钻',
    phase: 'any',
    pass: '6 张指数卡点进该指数看盘页；点“涨停 n”切到“涨停连板”（或“盘中异动”）页签；云图左栏“自选与持仓”在任何范围下都显示涨跌；“成交最大”可点；“云图一句话”在 1440×900 首屏内；数据健康页头写“日线应至 … · 检查于 hh:mm”',
    async run(h) {
      await h.goto('#/today')
      await h.find([`${W1_STRIP} .idx-link`], { timeout: 8000 })
      const links = await h.page.locator(`${W1_STRIP} a.idx-link`).evaluateAll((els) => els.map((a) => a.getAttribute('href') ?? ''))
      const okLinks = links.filter((href) => /^#\/watch\?(?=.*kind=index)(?=.*code=\d{6})/.test(href))
      h.record(links.length >= 6 && okLinks.length === links.length ? 'pass' : 'fail', '指数卡是进看盘的链接', `${links.length} 张卡，合格 ${okLinks.length}：${links.slice(0, 6).join(' ')}`)
      if (links.length) {
        await h.click(h.page.locator(`${W1_STRIP} a.idx-link`).nth(3), '点第 4 张指数卡')
        const hash = await h.page.evaluate(() => location.hash)
        h.record(hash === links[3] ? 'pass' : 'fail', '点指数卡进到该指数的看盘页', `到了 ${hash}`)
        await h.goto('#/today')
      }
      const limit = await h.find([`${W1_STRIP} button.idx-limit`], { timeout: 8000 })
      if (!limit) h.record('info', '“涨停 n”可点', '没有按钮（全市场扫描还没好，或右栏没有涨停连板 / 盘中异动页签）')
      else {
        await h.click(limit, '点“涨停 n · 跌停 n”')
        const tab = await h.page.evaluate(() => { const t = document.getElementById('today-tab-limit'); return t ? { on: t.getAttribute('aria-selected'), label: t.textContent } : null })
        h.record(tab?.on === 'true' ? 'pass' : 'fail', '点“涨停 n”切到涨停连板页签', tab ? `「${tab.label}」aria-selected=${tab.on}` : '没有这个页签')
        await h.shot('today-limit-tab')
      }
      const cloud = await h.apiJSON('/api/market/cloud?scope=all&size=mv')
      const mine = (cloud?.scopes ?? []).find((s) => s.key === 'mine')
      if (!mine) h.record('info', '云图左栏“自选与持仓”', `接口没有范围列表（${cloud?.reason ?? '云图不可用'}）`)
      else h.record(mine.available && mine.count > 0 ? 'pass' : 'info', '全图下“自选与持仓”可用、有只数', `available=${mine.available} count=${mine.count} pct=${mine.pct}${mine.reason ? ` ${mine.reason}` : ''}`)
      await h.goto('#/cloud')
      await h.find(['.cloud-scopes'], { timeout: 8000 })
      await h.page.waitForTimeout(1500)
      const side = await h.page.evaluate(() => {
        const rows = [...document.querySelectorAll('.cloud-scope')].map((b) => b.innerText.replace(/\s+/g, ' '))
        const labels = [...document.querySelectorAll('.cloud-side-label')].map((el) => ({ text: el.innerText.replace(/\s+/g, ' '), lines: Math.round(el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight || '16')) }))
        const ai = document.querySelector('.cloud-side-ai')
        const aiBox = ai?.getBoundingClientRect()
        const body = ai ? [...ai.querySelectorAll('p, li')].find((el) => el.textContent.trim().length >= 6) : null
        const bodyTop = body ? body.getBoundingClientRect().top : null
        return { rows, labels, aiTop: aiBox ? Math.round(aiBox.top) : null, bodyTop: bodyTop == null ? null : Math.round(bodyTop), vh: innerHeight, busiest: document.querySelectorAll('.cloud-leaders p:last-child button.cloud-link').length }
      })
      const mineRow = side.rows.find((t) => /自选与持仓/.test(t)) ?? ''
      h.record(/没有自选/.test(mineRow) && mine?.available ? 'fail' : 'pass', '左栏“自选与持仓”一行不误报', `「${mineRow}」`)
      h.record(side.labels.every((l) => l.lines <= 1) ? 'pass' : 'fail', '左栏小标题不折行', side.labels.map((l) => `「${l.text}」${l.lines} 行`).join('、'))
      h.record(side.busiest > 0 ? 'pass' : 'fail', '“成交最大”可点', `${side.busiest} 个按钮`)
      h.record(side.bodyTop != null && side.bodyTop < side.vh - 16 ? 'pass' : side.aiTop != null && side.aiTop < side.vh ? 'info' : 'fail', '“云图一句话”正文在首屏内', `卡片顶 y=${side.aiTop ?? '无'}，正文第一段 y=${side.bodyTop ?? '无'}，视口高 ${side.vh}`)
      if (side.busiest > 0) {
        await h.click(h.page.locator('.cloud-leaders p:last-child button.cloud-link').first(), '点“成交最大”的第一个')
        const title = await h.page.locator('.cloud-title').first().innerText().catch(() => '')
        h.record(title ? 'pass' : 'fail', '点“成交最大”放大到所在一级行业', `标题「${title.replace(/\s+/g, ' ')}」`)
      }
      await h.shot('cloud')
      await h.goto('#/system/data')
      await h.find(['details summary'], { timeout: 15000 })
      const head = await h.page.locator('details summary').first().innerText().catch(() => '')
      h.record(/日线应至 \d{2}-\d{2} · 检查于 (?:\d{2}-\d{2} )?\d{2}:\d{2}/.test(head) ? 'pass' : 'fail', '数据健康页头“日线应至 … · 检查于 hh:mm”', `「${head.replace(/\s+/g, ' ')}」`)
      await h.shot('data')
    },
  },
]
SCENARIOS.push(...W1_SCENARIOS)

// v7-W2（方案 7.1 X13、X14 美股与加密部分、X16 最后一处、X19；7.2 第 1、4 条）：⌘K 带价、美股与加密键盘、加密页时间与入口、Polymarket 未开始场次。
// 只读：⌘K 里不点“加入自选”；“模拟下单”只看去向，不提交。X14 这里先写美股与加密部分，A 股部分由 W7 补进同一个场景（场景号不重复）。
// 只在文件末尾追加（方案 8.2）：检查函数用顶层 await 取，不改文件头的 import。
const { evaluateNameFirst } = await import('./checks.mjs')
const W2_PALETTE = 'dialog[aria-label="投研命令面板"]'

/** 打开 ⌘K 输入 query，等证券结果和现价（最多 6 秒）；返回对话框定位器，打不开返回 null。调用方负责按 Escape。 */
async function w2Palette(h, query) {
  await h.page.keyboard.press('Control+k')
  let input = await h.find(PALETTE_INPUT, { timeout: 4000 })
  if (!input) { await h.page.keyboard.press('Control+k'); input = await h.find(PALETTE_INPUT, { timeout: 4000 }) }
  if (!input) return null
  await input.fill(query)
  const dialog = h.page.locator(W2_PALETTE).first()
  await dialog.evaluate((root) => new Promise((done) => {
    const t0 = Date.now()
    const tick = () => (root.querySelector('[role=option][data-sec] [data-live-price]') || Date.now() - t0 > 6000 ? done() : setTimeout(tick, 150))
    tick()
  })).catch(() => {})
  return dialog
}

/** ⌘K 里的证券行：{ sec, code, text, price }。 */
async function w2PaletteRows(dialog) {
  return dialog.evaluate((root) => Array.from(root.querySelectorAll('[role=option][data-sec]')).map((el) => {
    const sec = el.getAttribute('data-sec') || ''
    const priceEl = el.querySelector('[data-live-price]')
    // 名称取标题那一段：除息日等状态前缀（XD…）是标题前的小标签，不算名称
    const title = (el.querySelector('.font-medium')?.textContent || '').replace(/\s+/g, ' ').trim()
    const tag = (el.querySelector('.sec-prefix')?.textContent || '').trim()
    return { sec, live: priceEl?.getAttribute('data-live-sec') || '', code: sec.split(':').slice(1).join(':'), tag, text: title || (el.textContent || '').replace(/\s+/g, ' ').trim(), price: priceEl ? Number(priceEl.getAttribute('data-live-price')) : null }
  })).catch(() => [])
}

/**
 * v7（12-21 主人反馈：美股、加密页的副驾不知道当前证券）：打开“问 AI”发一句，抓 POST /api/ai/chat 的请求体，
 * 用 check(context) 判断页面上下文对不对。只在实例指向回放桩（UX_AI_STUB=1 且有效模型是 replay）时发，不调真实模型。
 */
async function w2AskAIContext(h, what, check) {
  if (!h.aiStub) { h.record('not-observed', what, '没有设 UX_AI_STUB=1；按 README 8c 在临时实例上起 ai-stub.py 后再跑'); return }
  const { modelKind } = await import('./scenarios-v6.mjs')
  const kind = modelKind(await h.apiJSON('/api/ai/config'))
  if (kind !== 'stub') { h.record('not-observed', what, `实例的有效模型不是回放桩（${kind === 'none' ? '没配模型' : '是别的模型'}），不发请求`); return }
  const btn = await h.find(['header button[aria-label^="问 AI"]', 'header button:has-text("问 AI")'], { timeout: 3000 })
  if (!btn) { h.record('fail', what, '顶栏没有“问 AI”'); return }
  await h.click(btn, '点顶栏“问 AI”')
  const box = h.page.locator('[data-ux-block="ai-drawer"] textarea:not(:disabled)').first()
  if (!(await box.waitFor({ timeout: 8000 }).then(() => true, () => false))) { h.record('fail', what, '抽屉里没有可输入的提问框'); return }
  const label = ((await h.page.locator('[data-ux-block="ai-drawer"]').first().innerText().catch(() => '')).split('\n').find((line) => /·/.test(line)) ?? '').trim()
  const sent = h.page.waitForRequest((r) => r.method() === 'POST' && r.url().includes('/api/ai/chat'), { timeout: 15000 }).catch(() => null)
  await box.fill('这个最近能入手么')
  await box.press('Enter')
  const req = await sent
  let context = null
  try { context = JSON.parse(req?.postData() || '{}').context ?? null } catch { context = null }
  const [ok, detail] = check(context ?? {})
  h.record(ok ? 'pass' : 'fail', what, `请求里的 context：${JSON.stringify(context)}${label ? `；抽屉顶部「${label.slice(0, 60)}」` : ''}；${detail}`)
  await h.page.waitForTimeout(2500)
  await h.shot('ai-context')
  await h.page.keyboard.press('Escape')
}

/** 焦点移出输入框（键盘场景要在“没有输入框焦点”时按键）。 */
const w2Blur = (h) => h.page.evaluate(() => { if (document.activeElement instanceof HTMLElement) document.activeElement.blur() })

/**
 * v7（12-21 反馈）：先到今日页，再像用户那样点顶栏导航进来（不点页面空白处、不 blur），等 ready 出现。
 * 返回切页后焦点所在元素的简述；顶栏没有这个链接或页面没出来时返回 null。
 */
async function navClickIn(h, navKey, ready) {
  await h.goto('#/today')
  const link = h.page.locator(`nav[aria-label="一级导航"] a[data-nav-key="${navKey}"]`).first()
  if (!(await link.isVisible().catch(() => false))) return null
  await h.click(link, `顶栏导航点进 ${navKey}`)
  if (!(await h.find(ready, { timeout: 15000 }))) return null
  return h.page.evaluate(() => {
    const a = document.activeElement
    if (!a || a === document.body) return 'body'
    return a.closest('header') ? `顶栏 ${a.tagName.toLowerCase()}${a.getAttribute('data-nav-key') ? `[${a.getAttribute('data-nav-key')}]` : ''}` : a.tagName.toLowerCase() === 'main' ? '主内容区' : a.tagName.toLowerCase()
  })
}

export const V7_W2_SCENARIOS = [
  {
    id: 'X13', suite: 'v7',
    dims: ['A', 'B', 'D', 'G'],
    title: '在任意页面用 ⌘K 看一眼价',
    phase: 'any',
    pass: '输入 gzmt 第一条是“贵州茅台 600519”，名称在前，右侧现价和涨跌与看盘接口一致（差 ≤0.5%）；ETF 代码同样带价，和看盘报价头一致；动作里有“模拟下单：贵州茅台 600519”，去向是持仓页且预填，名称不带 XD 等前缀；推流断开时价格变灰并写停在几点，恢复后变回；休市时显示收盘价，不是空白也不是 0',
    async run(h) {
      await h.goto('#/today')
      const dialog = await w2Palette(h, 'gzmt')
      if (!dialog) { h.record('fail', '⌘K 能打开', '没有找到命令面板输入框'); return }
      await h.shot('palette-gzmt')
      const rows = await w2PaletteRows(dialog)
      const first = rows[0]
      h.record(first && /^贵州茅台\s*600519/.test(first.text) ? 'pass' : 'fail', '第一条是“贵州茅台 600519”，名称在前', first ? `「${first.text}」${first.tag ? `（前面小标签 ${first.tag}）` : ''}` : '没有证券行')
      const nameFirst = evaluateNameFirst(rows.map((r) => ({ code: r.code, text: r.text, where: '⌘K' })))
      h.record(nameFirst.length ? 'fail' : 'pass', '⌘K 证券行一律名称在前（7.2 第 4 条）', nameFirst.length ? nameFirst.map((x) => `「${x.text}」`).join('、') : `${rows.length} 行`)
      const quote = await h.apiJSON('/api/securities/stock/600519/quote')
      if (!first?.price) h.record('fail', '贵州茅台带现价', '证券行没有 data-live-price（取不到价时不显示，休市时也应显示收盘价）')
      else {
        const diff = quote?.price > 0 ? Math.abs(first.price / quote.price - 1) : null
        h.record(diff == null ? 'not-observed' : diff <= 0.005 ? 'pass' : 'fail', '现价和看盘一致（差 ≤0.5%）', `⌘K ${first.price}（data-live-sec=${first.live || '无'}）${quote?.price ? ` · 接口 ${quote.price}` : ' · 接口没取到'}`)
      }
      // 休市、午休或收盘后：⌘K 显示的是收盘价（引擎首帧），不是空白也不是 0
      const phase = marketPhase(new Date())
      if (phase === 'intraday') h.record('not-observed', '休市时显示收盘价', '现在是交易时段，休市时再跑一次')
      else h.record(first?.price > 0 ? 'pass' : 'fail', `休市时显示收盘价（当前 ${phase}）`, first?.price ? `⌘K ${first.price}` : '没有价格')
      const options = (await dialog.locator('[role=option]').allInnerTexts().catch(() => [])).map((t) => t.replace(/\s+/g, ' ').trim())
      const order = options.find((t) => /^模拟下单：贵州茅台 600519/.test(t))
      // 除息日等：动作标题里不带 XD 前缀（名称在前）
      h.record(order ? 'pass' : 'fail', '动作里有“模拟下单：贵州茅台 600519”', order ? `「${order}」` : `动作：${options.filter((t) => /：/.test(t)).slice(0, 6).join(' / ') || '无'}`)
      if (order) {
        await h.click(dialog.locator('[role=option]', { hasText: '模拟下单：贵州茅台 600519' }).first(), '点“模拟下单：贵州茅台 600519”')
        const hash = await h.page.evaluate(() => location.hash)
        h.record(/^#\/portfolio\?/.test(hash) && /code=600519/.test(hash) ? 'pass' : 'fail', '进持仓页且预填代码（不在面板里下单）', hash)
        // 除息日等：预填到快捷下单的名称也不带 XD 前缀
        const quick = h.page.locator('[data-ux-block="quick-order"]').first()
        await quick.waitFor({ timeout: 8000 }).catch(() => {})
        const quickText = (await quick.innerText().catch(() => '')).replace(/\s+/g, ' ')
        h.record(/600519/.test(quickText) && !/(XD|XR|DR)贵州茅台/.test(quickText) ? 'pass' : 'fail', `快捷下单预填的名称不带状态前缀${first?.tag ? `（今天是 ${first.tag}）` : ''}`, `「${quickText.slice(0, 80)}」`)
        await h.shot('sim-order-prefill')
      } else await h.page.keyboard.press('Escape')
      const etf = await w2Palette(h, '510300')
      if (etf) {
        const row = (await w2PaletteRows(etf)).find((r) => r.code === '510300')
        h.record(row?.price ? 'pass' : 'fail', 'ETF 代码同样带价', row ? `「${row.text}」` : '没有 510300 这一行')
        await h.shot('palette-etf')
        await h.page.keyboard.press('Escape')
        // ETF 的价和看盘报价头一致（H1 合入前 ⌘K 与报价头同是 10 倍，所以还要和接口、日线量级对一下）
        if (row?.price) {
          await h.goto('#/watch?kind=fund&code=510300')
          const head = h.page.locator('[data-ux-block="last-price"]').first()
          await h.page.waitForFunction(() => Number(document.querySelector('[data-ux-block="last-price"]')?.textContent) > 0, null, { timeout: 10000 }).catch(() => {})
          const headPrice = Number((await head.innerText().catch(() => '')).trim())
          const fundQuote = await h.apiJSON('/api/securities/fund/510300/quote')
          const ok = headPrice > 0 && Math.abs(row.price / headPrice - 1) <= 0.005
          h.record(ok ? 'pass' : 'fail', 'ETF 的价和看盘报价头一致（差 ≤0.5%）', `⌘K ${row.price} · 报价头 ${headPrice || '没取到'} · 接口 ${fundQuote?.price ?? '没取到'}`)
          h.record(row.price > 0 && row.price < 20 ? 'pass' : 'fail', '510300 的价在正常量级（不是 10 倍）', `⌘K ${row.price}`)
          await h.shot('watch-etf-head')
        }
      }
      // 推流中断：浏览器断网后 ⌘K 的价变灰并写“推送中断，价格停在 时:分:秒”，恢复后变回
      await h.goto('#/today')
      const live = await w2Palette(h, 'gzmt')
      if (live && (await live.locator('[data-live-price]').count().catch(() => 0))) {
        await h.page.context().setOffline(true)
        const staleText = await h.page.waitForSelector('[data-live-price][data-stale]', { timeout: 30000 }).then((el) => el.textContent(), () => null)
        h.record(staleText && /推送中断，价格停在 \d{2}:\d{2}:\d{2}/.test(staleText) ? 'pass' : staleText === null ? 'not-observed' : 'fail', '推流断开时价格变灰并写停在几点', staleText ? `「${staleText.replace(/\s+/g, ' ').trim()}」` : '断网 30 秒内推流状态没有变成中断')
        if (staleText) await h.shot('palette-stream-down')
        await h.page.context().setOffline(false)
        if (staleText) {
          const back = await h.page.waitForFunction(() => !document.querySelector('[data-live-price][data-stale]'), null, { timeout: 60000 }).then(() => true, () => false)
          h.record(back ? 'pass' : 'fail', '恢复联网后标记消失、价格变回', back ? '已恢复' : '60 秒内没恢复')
          if (back) await h.shot('palette-stream-back')
        }
        await h.page.keyboard.press('Escape')
      } else h.record('not-observed', '推流断开时价格变灰并写停在几点', '⌘K 没有取到价格')
    },
  },
  {
    id: 'X14', suite: 'v7',
    dims: ['D', 'H'],
    title: '不用鼠标切股票和周期（A 股、美股、加密）',
    phase: 'any',
    pass: 'A 股看盘：PageUp / PageDown 等同 ↑↓ 切左栏、[ ] 在工具栏的周期间前后切；美股页：↑↓ 与 PageUp / PageDown 切左栏、F5 在分钟图与日 K 之间切、[ ] 在周期间前后切；加密页 [ ] 切周期；从今日页点顶栏导航进来后不点页面直接按键也生效；输入框有焦点时不触发；? 帮助里列出这些键；美股页问 AI 时请求里带上当前美股（v7 12-21 反馈，回放桩下验）',
    async run(h) {
      // v7（12-21 反馈）：从今日页点顶栏导航进来，不点页面、不 blur，直接按键就要生效（焦点停在导航链接上也不行）。
      {
        const periodSel = '[role=tablist][aria-label="图表周期"] [aria-selected="true"], [data-ux-block="crypto-toolbar"] [aria-label="周期"] button.on'
        const period = async () => (await h.page.locator(periodSel).first().innerText().catch(() => '')).trim()
        const hash = () => h.page.evaluate(() => location.hash)
        for (const [navKey, label, keys] of [['watch', 'A 股看盘', ['PageDown', ']']], ['us', '美股', ['ArrowDown', 'F5']], ['markets', '加密', [']']]]) {
          const focus = await navClickIn(h, navKey, [periodSel])
          if (!focus) { h.record('not-observed', `从导航进${label}后直接按键`, '顶栏没有这个入口或页面没出来'); continue }
          const got = []
          for (const key of keys) {
            const before = `${await hash()} ${await period()}`
            await h.press(key, `${label} ${key}（导航点进来后直接按）`)
            await h.find([periodSel], { timeout: 10000 })
            const after = `${await hash()} ${await period()}`
            got.push({ key, ok: after !== before, text: `${key}: ${before} → ${after}` })
          }
          h.record(got.every((g) => g.ok) ? 'pass' : 'fail', `从导航进${label}后直接按 ${keys.join('、')} 生效`, `切页后焦点在 ${focus}；${got.map((g) => g.text).join('；')}`)
        }
      }
      // v7-W7：A 股看盘部分（左栏切到“指数”分类：固定 7 只，自选只有一两只时上一只 / 下一只会回绕到自己）。
      {
        const cnTab = '[data-ux-block="chart-tools"] [role=tablist][aria-label="图表周期"] [aria-selected="true"]'
        await h.goto('#/watch?kind=index&code=000300')
        await h.find([cnTab], { timeout: 10000 })
        const indexTab = h.page.locator('[data-ux-block="watchlist"] .mlist-tabs [role=tab]', { hasText: '指数' }).first()
        if (await indexTab.count().catch(() => 0)) await h.click(indexTab, 'A 股左栏切到“指数”')
        await h.page.waitForTimeout(600)
        const tab = async () => (await h.page.locator(cnTab).first().innerText().catch(() => '')).trim()
        const hash = () => h.page.evaluate(() => location.hash)
        await w2Blur(h)
        const h0 = await hash()
        await h.press('PageDown', 'A 股 PageDown')
        await h.find([cnTab], { timeout: 10000 })
        const h1 = await hash()
        await h.press('PageUp', 'A 股 PageUp')
        await h.find([cnTab], { timeout: 10000 })
        const h2 = await hash()
        await h.press('ArrowDown', 'A 股 ↓')
        const h3 = await hash()
        h.record(h1 !== h0 && h2 === h0 && h3 === h1 ? 'pass' : 'fail', 'A 股 PageDown / PageUp 等同 ↓ / ↑', `${h0} →PgDn ${h1} →PgUp ${h2} →↓ ${h3}`)
        await w2Blur(h)
        const p0 = await tab()
        await h.press(']', 'A 股 ]')
        const p1 = await tab()
        await h.press('[', 'A 股 [')
        const p2 = await tab()
        h.record(p1 !== p0 && p2 === p0 ? 'pass' : 'fail', 'A 股 [ ] 在工具栏周期间前后切', `${p0} →] ${p1} →[ ${p2}`)
        const search = await h.find(['input[aria-label="搜索并打开证券"]'], { timeout: 2000 })
        if (search) {
          await search.focus()
          const before = await hash(), pBefore = await tab()
          await h.page.keyboard.press('PageDown')
          await h.page.keyboard.press(']')
          await h.page.waitForTimeout(400)
          h.record((await hash()) === before && (await tab()) === pBefore ? 'pass' : 'fail', 'A 股搜索框有焦点时 PageDown、] 不触发', `${before} ${pBefore} → ${await hash()} ${await tab()}`)
          await search.fill('')
          await h.page.keyboard.press('Escape')
          await w2Blur(h)
        }
        await h.page.keyboard.press('?')
        // 帮助抽屉的快捷键表是懒加载的：等到“这一页的快捷键”出来再读（最多 6 秒）。
        await h.page.waitForFunction(() => /这一页的快捷键/.test(document.querySelector('dialog[open]')?.textContent ?? ''), null, { timeout: 6000 }).catch(() => {})
        const text = await h.page.locator('dialog[open]').first().innerText().catch(() => '')
        h.record(/PageUp/.test(text) && /\[/.test(text) && /\]/.test(text) ? 'pass' : 'fail', '? 帮助里列出 PageUp / PageDown 与 [ ]', text ? text.replace(/\s+/g, ' ').slice(0, 160) : '帮助面板没打开')
        await h.shot('cn-keys')
        await h.page.keyboard.press('Escape')
      }
      const us = await h.apiJSON('/api/us/status')
      const usTab = '[data-ux-block="us-watch"] [role=tablist][aria-label="图表周期"] [aria-selected="true"]'
      if (!us?.installed) h.record('not-observed', '美股页键盘', '美股插件没装')
      else {
        await h.goto('#/us?code=AAPL')
        await h.find([usTab], { timeout: 8000 })
        const tab = async () => (await h.page.locator(usTab).first().innerText().catch(() => '')).trim()
        const hash = () => h.page.evaluate(() => location.hash)
        await w2Blur(h)
        const p0 = await tab()
        await h.press('F5', '美股 F5')
        const p1 = await tab()
        await h.press('F5', '美股 F5 再按一次')
        const p2 = await tab()
        h.record(p1 !== p0 && (p0 === '日 K' || p1 === '日 K') && p2 === p0 ? 'pass' : 'fail', 'F5 在分钟图与日 K 之间切换', `${p0} → ${p1} → ${p2}`)
        await h.press(']', '美股 ]')
        const p3 = await tab()
        await h.press('[', '美股 [')
        const p4 = await tab()
        h.record(p3 !== p2 || p4 !== p3 ? 'pass' : 'fail', '[ ] 在周期间前后切', `${p2} →] ${p3} →[ ${p4}`)
        // 左栏切到“指数”分类（固定 5 只）：自选只有一两只时，上一只 / 下一只会回绕到自己，看不出切换
        const indexTab = h.page.locator('.mlist-tabs [role=tab]', { hasText: '指数' }).first()
        if (await indexTab.count().catch(() => 0)) await h.click(indexTab, '左栏切到“指数”')
        await w2Blur(h)
        const h0 = await hash()
        await h.press('ArrowDown', '美股 ↓')
        await h.find(['[data-ux-block="us-watch"]'], { timeout: 15000 })
        const h1 = await hash()
        await h.press('PageDown', '美股 PageDown')
        await h.find(['[data-ux-block="us-watch"]'], { timeout: 15000 })
        const h2 = await hash()
        await h.press('PageUp', '美股 PageUp')
        const h3 = await hash()
        h.record(h1 !== h0 && h2 !== h1 && h3 === h1 ? 'pass' : 'fail', '↓、PageDown 切到下一只，PageUp 回上一只', `${h0} → ${h1} → ${h2} → ${h3}`)
        const search = await h.find(['input[aria-label^="搜索美股"]', 'input[placeholder*="美股代码"]'], { timeout: 2000 })
        if (search) {
          await search.focus()
          const before = await hash()
          await h.page.keyboard.press('ArrowDown')
          await h.page.keyboard.press(']')
          await h.page.waitForTimeout(400)
          h.record((await hash()) === before ? 'pass' : 'fail', '搜索框有焦点时 ↓、] 不触发', `${before} → ${await hash()}`)
          await search.fill('')
          await w2Blur(h)
        }
        await h.shot('us-keys')
        // v7：美股看盘页的副驾知道当前是哪只美股（12-21 主人反馈：选中阿里巴巴问“这个股票”，副驾说不知道是哪只）
        await h.goto('#/us?code=BABA')
        await h.find(['[data-ux-block="us-watch"]'], { timeout: 15000 })
        await w2AskAIContext(h, '美股页问 AI 带上当前美股（BABA、周期）', (c) => [c.page === 'us' && c.kind === 'us' && c.code === 'BABA' && !!c.period, `page=${c.page} kind=${c.kind} code=${c.code} period=${c.period}`])
      }
      const crypto = await h.apiJSON('/api/crypto')
      if (!crypto?.configured) { h.record('not-observed', '加密页 [ ]', '加密行情没开启'); return }
      await h.goto('#/markets/crypto')
      const ivSel = '[data-ux-block="crypto-toolbar"] [aria-label="周期"] button.on'
      await h.find([ivSel], { timeout: 8000 })
      const iv = async () => (await h.page.locator(ivSel).first().innerText().catch(() => '')).trim()
      await w2Blur(h)
      const c0 = await iv()
      await h.press('[', '加密 [')
      const c1 = await iv()
      await h.press(']', '加密 ]')
      const c2 = await iv()
      h.record(c1 !== c0 || c2 !== c1 ? 'pass' : 'fail', '加密页 [ ] 切周期', `${c0} →[ ${c1} →] ${c2}`)
      const tools = await h.page.locator('[data-ux-block="crypto-toolbar"] [aria-label="周期"] button').allInnerTexts().catch(() => [])
      h.record(tools.some((t) => /4\s*小时/.test(t)) ? 'pass' : 'fail', '工具栏有“4 小时”', tools.join(' / '))
      const four = h.page.locator('[data-ux-block="crypto-toolbar"] [aria-label="周期"] button', { hasText: /4\s*小时/ }).first()
      if (await four.count().catch(() => 0)) {
        await h.click(four, '切到 4 小时')
        // 4 小时不在同步周期里时由 K 线接口现取：等图表出来（空状态带 data-chart-state），最多 12 秒。
        const drawn = await h.page.waitForFunction(() => !document.querySelector('.crypto-chart [data-chart-state]') && document.querySelector('.crypto-chart canvas, .crypto-chart svg'), null, { timeout: 12000 }).then(() => true, () => false)
        const state = await h.page.locator('.crypto-chart [data-chart-state]').first().getAttribute('data-chart-state').catch(() => null)
        h.record(drawn ? 'pass' : 'fail', '切到 4 小时有 K 线', drawn ? '图表已画出' : `图表区状态 ${state ?? '未知'}`)
        await h.shot('crypto-4h')
      }
    },
  },
  {
    id: 'X19', suite: 'v7',
    dims: ['B', 'D', 'E', 'G'],
    title: '加密页的时间和入口',
    phase: 'any',
    pass: '推流开着时头部时间和现在相差不超过 1 分钟；“开启永续”全页只出现一处；“设告警”在报价头上、不在“…”菜单里；Polymarket“即将开始”里 $0 的行不超过 1 行可见；多周期共振点一行主图切到该周期（X16 最后一处）；加密页问 AI 时请求里带上当前交易对（v7 12-21 反馈，回放桩下验）',
    async run(h) {
      const crypto = await h.apiJSON('/api/crypto')
      if (!crypto?.configured) h.record('not-observed', '加密页', '加密行情没开启')
      else {
        await h.goto('#/markets/crypto')
        await h.find(['[data-ux-block="crypto-quote"] .crypto-meta'], { timeout: 10000 })
        await h.page.waitForTimeout(3000)
        const meta = (await h.page.locator('[data-ux-block="crypto-quote"] .crypto-meta').first().innerText().catch(() => '')).trim()
        const m = meta.match(/最新 (\d{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2})/)
        if (!m) h.record(/K 线至/.test(meta) ? 'not-observed' : 'fail', '头部时间取实时价的时间', `「${meta}」${/K 线至/.test(meta) ? '（还没收到实时价）' : ''}`)
        else {
          const bj = new Date(Date.now() + 8 * 3600_000)
          const shown = Date.UTC(bj.getUTCFullYear(), Number(m[1]) - 1, Number(m[2]), Number(m[3]), Number(m[4]), Number(m[5]))
          const lag = Math.abs(bj.getTime() - shown) / 1000
          h.record(lag <= 60 ? 'pass' : 'fail', '推流开着时头部时间和现在相差 ≤1 分钟', `「${meta}」，差 ${Math.round(lag)} 秒`)
        }
        const perp = await h.page.locator('main button, [data-ux-block="crypto"] button').filter({ hasText: /开启永续|加到永续/ }).count().catch(() => 0)
        h.record(perp <= 1 ? 'pass' : 'fail', '“开启永续”全页只出现一处', `${perp} 处`)
        const headAlert = await h.page.locator('[data-ux-block="crypto-quote"] button', { hasText: '设告警' }).count().catch(() => 0)
        const moreAlert = await h.page.locator('[data-ux-block="crypto-more"] button', { hasText: '设告警' }).count().catch(() => 0)
        h.record(headAlert === 1 && moreAlert === 0 ? 'pass' : 'fail', '“设告警”在报价头上，不在“…”里', `报价头 ${headAlert} 个，“…”里 ${moreAlert} 个`)
        await h.shotThemes('crypto-head')
        // 归档表：不在同步周期里的 4 小时标“按需拉取”（Fable 评审 #145 第 3 条；X14 切过 4 小时后才有这一行）
        const fourRow = h.page.locator('[data-ux-block="crypto-archive"] tbody tr', { hasText: '4 小时' }).first()
        if (await fourRow.count().catch(() => 0)) {
          const rowText = (await fourRow.innerText().catch(() => '')).replace(/\s+/g, ' ')
          const synced = (crypto.intervals ?? []).includes('4h')
          h.record(synced || /按需拉取/.test(rowText) ? 'pass' : 'fail', '归档表里的 4 小时标“按需拉取”', `「${rowText}」${synced ? '（4 小时在同步周期里，不标）' : ''}`)
          await fourRow.scrollIntoViewIfNeeded().catch(() => {})
          await h.shot('crypto-archive-4h', { locator: h.page.locator('[data-ux-block="crypto-archive"]').first() })
        } else h.record('not-observed', '归档表里的 4 小时标“按需拉取”', '归档表里还没有 4 小时（先跑 X14 切一次 4 小时）')
        const row = h.page.locator('[data-ux-block="crypto-resonance"] button.crypto-reso-row[aria-pressed="false"]').first()
        if (await row.count().catch(() => 0)) {
          const want = (await row.locator('.crypto-reso-iv').innerText().catch(() => '')).trim()
          await h.click(row, `点多周期共振的“${want}”`)
          const now = (await h.page.locator('[data-ux-block="crypto-toolbar"] [aria-label="周期"] button.on').first().innerText().catch(() => '')).trim()
          h.record(now === want ? 'pass' : 'fail', '多周期共振点一行，主图切到该周期（X16）', `点「${want}」，工具栏「${now}」`)
          await h.shot('crypto-resonance-pick')
        } else h.record('not-observed', '多周期共振点一行切周期（X16）', '共振还没有可点的行（本地 K 线还在回填）')
        // v7：加密页的副驾知道当前交易对（默认进页时地址里没有 symbol，以前副驾不知道在看哪个币）
        const pair = ((await h.page.locator('[data-ux-block="crypto-quote"] [data-sec]').first().getAttribute('data-sec').catch(() => '')) ?? '').replace(/^crypto:/, '')
        const iv = (await h.page.locator('[data-ux-block="crypto-toolbar"] [aria-label="周期"] button.on').first().innerText().catch(() => '')).trim()
        await w2AskAIContext(h, '加密页问 AI 带上当前交易对、周期与市场', (c) => [c.page === 'crypto' && !!c.symbol && c.symbol === pair && !!c.period && (c.market === 'spot' || c.market === 'perp'),
          `页面上是 ${pair || '（没读到）'} · ${iv}；context symbol=${c.symbol} period=${c.period} market=${c.market} venue=${c.venue ?? '（自动）'}`])
      }
      const pm = await h.apiJSON('/api/pm')
      if (pm && pm.configured === false) { h.record('not-observed', 'Polymarket 即将开始', 'Polymarket 没启用'); return }
      await h.goto('#/markets/predict')
      const events = await h.find(['[data-ux-block="predict-events"]'], { timeout: 10000 })
      if (!events) { h.record('not-observed', 'Polymarket 即将开始', '没有“进行中 / 即将开始”面板'); return }
      await h.page.waitForTimeout(1500)
      const zero = await h.page.evaluate(() => Array.from(document.querySelectorAll('[data-ux-block="predict-events"] tr[data-ux-block="predict-event"]'))
        .filter((tr) => tr.getBoundingClientRect().height > 0 && /^\$0(\.0+)?\b/.test((tr.lastElementChild?.textContent || '').trim())).length)
      h.record(zero <= 1 ? 'pass' : 'fail', 'Polymarket“即将开始”里 $0 的行不超过 1 行可见', `${zero} 行`)
      await h.shotThemes('predict-upcoming', { locator: events })
    },
  },
]
SCENARIOS.push(...V7_W2_SCENARIOS)

// v7-W4：X15 盘中用选股页找今天在动的票（方案 5.5、7.1）。UX_SCENARIOS=X15。
// 默认不点“回测这组条件”（主实例上点了会占 3–4 分钟算力）；临时评审容器里设 UX_X15_CLICK=1 才点并确认这时才发起回测。
SCENARIOS.push({
  id: 'X15', suite: 'v7',
  dims: ['A', 'B', 'C', 'F'],
  title: '盘中用选股页找今天在动的票',
  phase: 'any',
  pass: '进页 10 秒内没有回测请求；默认列不横滚、操作列可见；交易时段有“现价、今日涨跌”且在跳，收盘后到零点是“收盘价（今天）、今日涨跌”，其余是“收盘价（日期）”一列；点“回测这组条件”才开始回测，回测过的条件再进来直接显示结果',
  async run(h) {
    const posts = []
    const onRequest = (req) => {
      try { if (req.method() === 'POST' && new URL(req.url()).pathname === '/api/screener/backtest') posts.push(Date.now()) } catch { /* ignore */ }
    }
    h.page.on('request', onRequest)
    try {
      await h.goto('#/screener')
      await h.page.waitForTimeout(10_000)
      h.record(posts.length === 0 ? 'pass' : 'fail', '进页不自动回测', `进页 10 秒内 POST /api/screener/backtest ${posts.length} 次`)
      const table = await h.find(['[data-ux-block="screener-result"] table'], { timeout: 8000 })
      if (!table) { h.record('fail', '结果表', '没有结果表'); return }
      const layout = await h.page.evaluate(() => {
        const root = document.querySelector('[data-ux-block="screener-result"]')
        const scroll = root?.querySelector('.table-scroll')
        const act = root?.querySelector('thead th.screener-actions')?.getBoundingClientRect()
        return {
          sw: scroll?.scrollWidth ?? 0, cw: scroll?.clientWidth ?? 0,
          actOk: !!act && act.left >= 0 && act.right <= window.innerWidth + 1,
          heads: [...(root?.querySelectorAll('thead th') ?? [])].map((th) => th.innerText.replace(/\s+/g, ' ').trim()),
        }
      })
      h.record(layout.sw <= layout.cw + 1 ? 'pass' : 'fail', '默认列不横滚', `表格内容宽 ${layout.sw}px / 可见 ${layout.cw}px（视口 ${h.viewport.width}）`)
      h.record(layout.actOk ? 'pass' : 'fail', '操作列始终可见', layout.heads.join(' | '))
      const status = await h.apiJSON('/api/market/status')
      const live = !!status?.tradingDay && ['auction', 'preopen', 'open', 'lunch', 'closing'].includes(status?.phase)
      if (live) {
        const has = layout.heads.includes('现价') && layout.heads.includes('今日涨跌')
        h.record(has ? 'pass' : 'fail', '交易时段有“现价、今日涨跌”', `${status.label} ${status.now ?? ''}`)
        const basis = await h.page.locator('[data-live-basis]').first().innerText().catch(() => '')
        h.record(basis ? 'pass' : 'fail', '表头写明“筛选条件按收盘，现价为实时”', basis || '没有')
        const read = () => h.page.evaluate(() => [...document.querySelectorAll('[data-ux-block="screener-result"] [data-live-price]')].map((el) => `${el.getAttribute('data-live-sec')}=${el.getAttribute('data-live-price')}`))
        await h.page.waitForTimeout(3000)
        const a = await read()
        await h.page.waitForTimeout(15_000)
        const b = await read()
        const moved = b.filter((x, i) => a[i] !== undefined && a[i] !== x).length
        h.record(a.length ? (moved > 0 ? 'pass' : 'info') : 'fail', '现价在跳', `有现价 ${a.length} 只；15 秒内变动 ${moved} 只${phaseNote(status)}`)
        const { evaluateLivePrices, extractLivePrices } = await import('./checks.mjs')
        const lp = evaluateLivePrices(await h.page.evaluate(extractLivePrices))
        h.record(lp.mismatches.length || lp.unlabeled ? 'fail' : 'pass', '价格一致（7.2 第 1 项）', `${lp.checked} 个现价元素、${lp.groups} 只证券；不一致 ${lp.mismatches.map((m) => `${m.sec} ${m.min}–${m.max}`).join('、') || '0'}；缺 data-live-sec ${lp.unlabeled}`)
      } else {
        const close = layout.heads.find((t) => /^收盘价（\d{2}-\d{2}）$/.test(t))
        h.record(close && !layout.heads.includes('现价') ? 'pass' : 'fail', '非交易时段是“收盘价（日期）”一列', close || layout.heads.join(' | '))
        if (status?.tradingDay && status?.phase === 'closed') h.record(close === `收盘价（${String(status.date).slice(5)}）` && layout.heads.includes('今日涨跌') ? 'pass' : 'fail', '收盘后是今天的收盘价，并保留“今日涨跌”', layout.heads.join(' | '))
        h.record('not-observed', '交易时段的现价跳动', `${status?.label ?? '市场状态未知'}，换交易时段再跑`)
      }
      const row = h.page.locator('[data-ux-block="condition-backtest"]').first()
      if (!(await row.count())) {
        h.record('info', '条件回测行', '选中了内置方案（战绩在方案标签上），这一行不显示')
      } else {
        const text = (await row.innerText().catch(() => '')).replace(/\s+/g, ' ').trim()
        const btn = row.locator('button', { hasText: '回测这组条件' })
        if (await btn.count()) {
          h.record('pass', '回测改成按钮', text.slice(0, 120))
          if (process.env.UX_X15_CLICK === '1') {
            await h.click(btn.first(), '点“回测这组条件”')
            await h.page.waitForTimeout(3000)
            h.record(posts.length === 1 ? 'pass' : 'fail', '点了才开始回测', `点击后 POST ${posts.length} 次；${(await row.innerText().catch(() => '')).replace(/\s+/g, ' ').slice(0, 80)}`)
          }
        } else {
          h.record(/回测于 \d{2}-\d{2}/.test(text) ? 'pass' : 'info', '回测过的条件直接显示结果', text.slice(0, 120))
        }
      }
      await h.shot('x15')
      await h.check('选股结果')
    } finally {
      h.page.off('request', onRequest)
    }
  },
})

function phaseNote(status) {
  return status?.phase === 'lunch' ? '（午间休市，价格不动属正常）' : ''
}
// v7-W5：X17 研究和策略的遗留（方案 7.1）。UX_SCENARIOS=X17。
// 写入步骤（保存一条 AI 草稿再删掉）只在 UX_ALLOW_WRITE=1 的临时评审容器里做；挑刺“按这条改”要配了模型（回放桩）。
const X17_DRAFT_TEXT = '中证500 跌多了、情绪很差的时候抄底，反弹到位就走'
SCENARIOS.push({
  id: 'X17', suite: 'v7',
  dims: ['A', 'B', 'C', 'I'],
  title: '研究和策略的遗留',
  phase: 'any',
  pass: '因子研究第二次进入 2 秒内看到上次的结果和“基于 mm-dd 的数据”；策略库 4 条核心内置策略的卡片 60 秒内都有回测摘要；多因子策略编辑页的体检卡 3 项各有结论；草稿页点一条挑刺建议的“按这条改”直接得到下一版；AI 生成的规则把来源改成“我的”提交，服务端仍记为 AI',
  async run(h) {
    // 1. 因子研究：先进一次（可能是第一次，要等算完），再从别的页回来计时。
    await h.goto('#/research/factors')
    await h.find(['[data-factor-asof]'], { timeout: 180_000 })
    await h.goto('#/strategy/library')
    const t0 = Date.now()
    await h.page.evaluate(() => { location.hash = '#/research/factors' })
    const asof = await h.find(['[data-factor-asof]'], { timeout: 10_000 })
    const ms = Date.now() - t0
    const asofText = asof ? (await asof.innerText().catch(() => '')).trim() : ''
    h.record(asof && ms <= 2000 && /基于 \d{2}-\d{2} 的数据/.test(asofText) ? 'pass' : 'fail', '因子研究第二次进入先显示结果', `${ms} ms；${asofText || '没有“基于 mm-dd 的数据”'}`)
    await h.shot('x17-factors')

    // 2. 策略库：4 条核心内置策略的卡片 60 秒内都有回测摘要。
    await h.goto('#/strategy/library')
    const core = ['builtin:thermo-valuation', 'builtin:thermo-layered', 'builtin:thermo-signal', 'builtin:ma200']
    const deadline = Date.now() + 60_000
    let state = []
    while (Date.now() < deadline) {
      state = await h.page.evaluate((keys) => keys.map((k) => {
        const card = document.querySelector(`[data-strategy-card="${k}"]`)
        return { key: k, found: !!card, nums: !!card?.querySelector('[data-evidence="backtest"]'), pending: /正在后台计算/.test(card?.textContent ?? ''), stale: card?.querySelector('[data-stat-stale]')?.textContent ?? '' }
      }), core)
      if (state.every((s) => s.nums && !s.pending)) break
      await h.page.waitForTimeout(2000)
    }
    h.record(state.every((s) => s.nums && !s.pending) ? 'pass' : 'fail', '核心内置策略 60 秒内都有回测摘要',
      state.map((s) => `${s.key.replace('builtin:', '')}${s.nums ? '' : '（无摘要）'}${s.pending ? '（正在后台计算）' : ''}${s.stale ? `（${s.stale}）` : ''}`).join('、'))
    await h.shot('x17-library')
    await h.check('策略库')

    // 3. 多因子体检卡（W5b）：找一条多因子策略打开编辑页。
    // 多因子体检随卡片摘要在后台算（一条要几分钟）：先挑已经算出体检的那条，都没算完就最多等 10 分钟。
    let mf = null
    for (const until = Date.now() + 600_000; ;) {
      const list = await h.apiJSON('/api/strategies')
      const all = (list?.items ?? []).filter((it) => it.kind === 'multifactor')
      mf = all.find((it) => it.check?.status && it.check.status !== 'none') ?? null
      if (mf || !all.length || Date.now() > until) { mf = mf ?? all[0] ?? null; break }
      await h.page.waitForTimeout(15_000)
    }
    if (!mf) {
      h.record('not-observed', '多因子体检卡', '库里没有多因子策略')
    } else {
      await h.goto(`#/strategy/edit?key=${encodeURIComponent(mf.key)}`)
      const card = await h.find(['[data-ux-block="strategy-check"]'], { timeout: 15_000, scroll: true })
      const items = card ? await card.locator('[data-check-item]').evaluateAll((els) => els.map((el) => `${el.getAttribute('data-check-item')}:${el.getAttribute('data-status')}`)) : []
      const status = card ? await card.getAttribute('data-check') : ''
      h.record(items.length === 3 ? 'pass' : status === 'unsupported' ? 'not-live' : 'fail', '多因子体检卡 3 项各有结论', `${mf.name}：${status || '没有体检卡'}${items.length ? `；${items.join('、')}` : ''}`)
      if (card) await h.shot('x17-mf-check', { locator: card })
    }

    // 4. 草稿页挑刺“按这条改”（要配模型；临时容器用回放桩）。
    const ai = await h.apiJSON('/api/ai/config')
    if (!ai?.effectiveConfigured) {
      h.record('not-observed', '挑刺“按这条改”', '没配模型')
    } else {
      // 原话用回放桩样本 gen-zz500-rebound（规则解析认不全，要问模型）；挑刺回复是样本 review-draft-suggestions。
      await h.goto(`#/strategy/new?text=${encodeURIComponent(X17_DRAFT_TEXT)}`)
      const reviewBtn = h.page.locator('[data-ux-block="draft-versions"] button', { hasText: 'AI 挑刺' }).first()
      await reviewBtn.waitFor({ timeout: 60_000 }).catch(() => {})
      if (!(await reviewBtn.count())) {
        h.record('fail', '挑刺“按这条改”', '草稿没有回测完，看不到“AI 挑刺”')
      } else {
        const before = await h.page.locator('[data-ux-block="draft-versions"] tbody tr').count()
        await h.click(reviewBtn, '点“AI 挑刺”')
        const apply = h.page.locator('[data-action="apply-suggestion"]').first()
        await apply.waitFor({ timeout: 90_000 }).catch(() => {})
        if (!(await apply.count())) {
          h.record('fail', '挑刺“按这条改”', '评审写完后没有“按这条改”')
        } else {
          await h.shot('x17-review')
          await h.click(apply, '点第一条“按这条改”')
          let after = before
          for (let i = 0; i < 40 && after <= before; i++) {
            await h.page.waitForTimeout(1500)
            after = await h.page.locator('[data-ux-block="draft-versions"] tbody tr').count()
          }
          const change = (await h.page.locator('[data-ux-block="draft-versions"] tbody tr').first().locator('.draft-change').innerText().catch(() => '')).trim()
          h.record(after > before && /止损/.test(change) ? 'pass' : 'fail', '挑刺“按这条改”直接得到下一版', `版本 ${before} → ${after}；新一版改了：${change || '—'}`)
          await h.shot('x17-next-version')
        }
      }
    }

    // 5. AI 来源加固：草稿接口用模型产出规则后，按“我的”（不带 origin）提交，服务端仍记为 AI；验完删掉。
    if (!ai?.effectiveConfigured) {
      h.record('not-observed', 'AI 来源加固', '没配模型')
    } else {
      const draft = await h.apiSend('POST', '/api/ai/strategy-draft', { text: X17_DRAFT_TEXT, mode: 'auto' })
      const spec = draft.data?.spec
      if (draft.status !== 200 || !['model', 'cache'].includes(draft.data?.via) || !draft.data?.complete) {
        h.record('not-observed', 'AI 来源加固', `草稿没走模型（${draft.status} ${draft.data?.via ?? ''}）`)
      } else {
        const saved = await h.apiSend('POST', '/api/strategies', { kind: draft.data.kind, name: 'X17 来源加固（验完删除）', spec })
        if (saved.status === 0) {
          h.record('not-observed', 'AI 来源加固', '没开 UX_ALLOW_WRITE，不写入')
        } else {
          const src = saved.data?.strategy?.source
          h.record(saved.status === 201 && src === 'ai' ? 'pass' : 'fail', 'AI 生成的规则按“我的”提交仍记为 AI', `${saved.status} source=${src ?? '—'}`)
          if (saved.data?.key) await h.apiSend('DELETE', `/api/strategies/${encodeURIComponent(saved.data.key)}`)
        }
      }
    }
  },
})

// v7-W7：X11 看盘时想知道离成本和预警位多远（方案 5.2、7.1）。UX_SCENARIOS=X11。只读：不建持仓、不建告警，
// 用账户里已有的持仓和告警；临时容器里要先手动建好一只“有持仓且有价格告警”的证券（见 PR 说明）。
// 线画在画布里，DOM 只能核对开关与快捷下单的成本行；线本身、超出价格轴时的边缘箭头、与 K1 悬停标签不重叠靠截图看。
SCENARIOS.push({
  id: 'X11', suite: 'v7',
  dims: ['A', 'D', 'H'],
  title: '看盘时想知道离成本和预警位多远',
  phase: 'any',
  pass: '有持仓且设了价格告警的证券：日 K 和分时上各有一条成本线（标签含成本和相对现价的百分比）和一条告警线；成本远在价格轴之外时 K 线不被压扁、轴边缘有箭头标签；工具栏“成本线”“告警线”能分别关掉；没有持仓、没有告警的证券工具栏里没有这两个开关；快捷下单写“成本 · 浮盈”',
  async run(h) {
    const accounts = (await h.apiJSON('/api/sim/accounts'))?.accounts ?? []
    const alerts = (await h.apiJSON('/api/alerts')) ?? []
    let pick = null
    for (const acc of accounts.slice(0, 3)) {
      const view = await h.apiJSON(`/api/sim/accounts/${acc.id}`)
      for (const p of view?.state?.positions ?? []) {
        if (!(p.qty > 0)) continue
        const kind = p.kind || 'stock'
        const hasAlert = (Array.isArray(alerts) ? alerts : []).some((a) => a.enabled && a.metric === 'price' && a.kind === kind && a.code === p.code)
        if (!pick || (hasAlert && !pick.hasAlert)) pick = { kind, code: p.code, hasAlert, account: acc.id }
      }
    }
    if (!pick) { h.record('not-observed', '成本线与告警线', '模拟盘里没有持仓'); return }
    const toggle = (k) => `[data-ux-block="chart-tools"] [data-line-toggle="${k}"]`
    const period = '[data-ux-block="chart-tools"] [role=tablist][aria-label="图表周期"]'
    await h.goto(`#/watch?kind=${pick.kind}&code=${pick.code}`)
    await h.find([period], { timeout: 10000 })
    await h.click(h.page.locator(`${period} [role=tab]`, { hasText: '日K' }).first(), '切到日 K')
    const cost = await h.find([toggle('cost')], { timeout: 8000 })
    h.record(cost ? 'pass' : 'fail', '有持仓时工具栏有“成本线”开关', `${pick.kind}:${pick.code}`)
    if (pick.hasAlert) h.record((await h.find([toggle('alert')], { timeout: 3000 })) ? 'pass' : 'fail', '有价格告警时工具栏有“告警线”开关', `${pick.kind}:${pick.code}`)
    else h.record('not-observed', '告警线', '持仓里没有设了价格告警的证券（临时容器里先建一条）')
    await h.page.waitForTimeout(1200)
    await h.shot('x11-daily-lines')
    if (cost) {
      const pressed = async () => h.page.locator(toggle('cost')).first().getAttribute('aria-pressed')
      const before = await pressed()
      await h.click(h.page.locator(toggle('cost')).first(), '关掉成本线')
      const after = await pressed()
      await h.shot('x11-cost-off')
      await h.click(h.page.locator(toggle('cost')).first(), '再打开成本线')
      const back = await pressed()
      h.record(before === 'true' && after === 'false' && back === 'true' ? 'pass' : 'fail', '成本线能关掉、再打开（记在本地）', `${before} → ${after} → ${back}`)
    }
    const ts = h.page.locator(`${period} [role=tab]`, { hasText: '分时' }).first()
    if (await ts.count().catch(() => 0)) {
      await h.click(ts, '切到分时')
      await h.page.waitForTimeout(1500)
      h.record((await h.find([toggle('cost')], { timeout: 3000 })) ? 'pass' : 'fail', '分时上也有成本线开关', '')
      await h.shot('x11-timeshare-lines')
    }
    // 快捷下单的成本行（展开后才有）。
    const open = h.page.locator('[data-ux-block="quick-order"] .qo-toggle', { hasText: '展开' }).first()
    if (await open.count().catch(() => 0)) await h.click(open, '展开快捷下单')
    const line = (await h.page.locator('[data-quick-order="cost"]').first().innerText().catch(() => '')).trim()
    h.record(/成本 [\d.]+ · 浮[盈亏] [+−]?\d/.test(line) ? 'pass' : 'fail', '快捷下单写“成本 · 浮盈”', line || '没有成本行')
    // 没有持仓也没有告警的：工具栏里没有这两个开关。
    await h.goto('#/watch?kind=index&code=000300')
    await h.find([period], { timeout: 10000 })
    await h.page.waitForTimeout(800)
    const extra = await h.page.locator(`${toggle('cost')}, ${toggle('alert')}`).count().catch(() => 0)
    h.record(extra === 0 ? 'pass' : 'fail', '没有持仓、没有告警的证券没有多余的开关', `开关 ${extra} 个`)
  },
})
// v7-N2：X18 资讯详情；X12 的触发部分、X16 第 7 处（“AI 摘要未开”）。UX_SCENARIOS=X18,X12,X16。
// X12、X16 由 W3 定义（设告警与规则表、6 处断头路）：这里只在文件末尾把本包的步骤接到它们后面，不改 W3 的行；
// W3 还没合入时推入同号场景，保证场景号不重复。
// 都是只读：X12 的触发不建告警，在页面真实的推流连接上构造一条 alert_triggered 事件（只在本页里派发，不经服务端），
// 系统通知用记录器（包装 window.Notification）断言，页面“在后台”用改写 visibilityState 模拟；系统通知开关是本机浏览器的设置。
const N2_RECORDER = () => {
  const RealES = window.EventSource
  window.__uxES = []
  window.EventSource = class extends RealES { constructor(...a) { super(...a); window.__uxES.push(this) } }
  window.__uxNotes = []
  window.__uxNoteObjs = []
  if (window.Notification && window.Notification.permission === 'granted') {
    const RealN = window.Notification
    window.Notification = class extends RealN {
      constructor(title, opts) { super(title, opts); window.__uxNotes.push({ title, body: opts?.body, tag: opts?.tag }); window.__uxNoteObjs.push(this) }
    }
  } else {
    // Playwright 默认的 headless shell 不支持网页通知权限（授权后仍是 denied）：换成只记录调用的替身，
    // 断言的是“页面在该弹系统通知时用什么标题调用了 Notification、点击后去哪里”，与浏览器能不能真弹无关。
    window.Notification = class {
      static permission = 'granted'
      static requestPermission() { return Promise.resolve('granted') }
      constructor(title, opts) { this.onclick = null; window.__uxNotes.push({ title, body: opts?.body, tag: opts?.tag, recorder: true }); window.__uxNoteObjs.push(this) }
      close() {}
    }
  }
  window.__uxHidden = false
  const desc = Object.getOwnPropertyDescriptor(Document.prototype, 'visibilityState')
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (window.__uxHidden ? 'hidden' : desc.get.call(document)) })
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => window.__uxHidden })
  window.__uxSetHidden = (v) => { window.__uxHidden = v; document.dispatchEvent(new Event('visibilitychange')) }
  window.__uxEmit = (type, topic, data) => {
    let n = 0
    for (const es of window.__uxES) { if (es.readyState === 2) continue; es.dispatchEvent(new MessageEvent(type, { data: JSON.stringify({ topic, data }) })); n++ }
    return n
  }
}

/** 资讯详情：选一条带关联证券的资讯，返回详情里的几项读数；没有这样的资讯返回 null。 */
async function n2OpenDetail(h) {
  await h.goto('#/news?category=mine')
  let row = await h.find(['.news-list-body .news-row:has(.news-row-meta a) .news-row-main'], { timeout: 8000 })
  if (!row) { await h.goto('#/news?category=all'); row = await h.find(['.news-list-body .news-row:has(.news-row-meta a) .news-row-main'], { timeout: 8000 }) }
  if (!row) return null
  await h.click(row, '选一条带关联证券的资讯')
  await h.page.waitForTimeout(1500)
  return h.page.evaluate(() => {
    const root = document.querySelector('[data-ux-block="news-detail"]')
    const watch = root?.querySelector('[data-jump="news-watch"]')?.getBoundingClientRect()
    const tag = root?.querySelector('[data-jump="ai-settings"]')
    return {
      box: !!root?.querySelector('[data-ux-block="ai-insight"]'), ruleText: /规则摘要/.test(root?.innerText ?? ''),
      watchBottom: watch ? Math.round(watch.bottom) : null, vh: innerHeight, tag: tag ? { text: tag.textContent, href: tag.getAttribute('href'), link: tag.tagName === 'A' } : null,
      live: [...(root?.querySelectorAll('[data-live-price]') ?? [])].map((el) => `${el.getAttribute('data-live-sec')}=${el.getAttribute('data-live-price')}`),
    }
  })
}

SCENARIOS.push({
  id: 'X18', suite: 'v7',
  dims: ['A', 'B', 'D'],
  title: '通知不说废话、资讯详情去看盘在首屏',
  phase: 'any',
  pass: '没开 AI 摘要时详情里没有“规则摘要”框；1440×900 下“去看盘页”在首屏内；“AI 摘要未开”是链接；只有 1 条被合并时显示那一条（N1 已做，单测覆盖）；角标来源统计表在 N2 的 PR 里',
  async run(h) {
    const ai = await h.apiJSON('/api/news/ai')
    const aiOn = !!ai?.enabled
    const d = await n2OpenDetail(h)
    if (!d) { h.record('not-observed', '带关联证券的资讯', '列表里没有带关联证券的资讯'); return }
    if (aiOn) h.record('info', '没开 AI 摘要时没有“规则摘要”框', '这台实例开着资讯 AI 摘要，详情里是 AI 摘要；无摘要框的情形由单测覆盖')
    else h.record(!d.box && !d.ruleText ? 'pass' : 'fail', '没开 AI 摘要时没有“规则摘要”框', d.box ? '还有摘要框' : '没有')
    h.record(d.watchBottom != null && d.watchBottom <= d.vh ? 'pass' : 'fail', '“去看盘页”在首屏内', d.watchBottom == null ? '没有“去看盘页”' : `按钮下沿 ${d.watchBottom}px / 视口 ${d.vh}px（${h.viewport.width}×${h.viewport.height}）`)
    if (!aiOn) h.record(d.tag?.link && d.tag.href ? 'pass' : 'fail', '“AI 摘要未开”是链接', d.tag ? `${d.tag.text} → ${d.tag.href}` : '没有标签')
    h.record(d.live.length ? 'pass' : 'info', '当前这条的关联证券是实时价', d.live.join('、') || '没有实时价（非交易时段或推流未连上时显示 30 秒报价）')
    await h.shot('x18-detail')
    await n3StatusDotAndStack(h)
  },
})

// v7 N3（主人 12-21）：铃铛上的推送连接状态点；资讯弹出同时显示多条、位置可配置（4 个位置都不挡“不能挡”的区域）。
// 只读：构造的资讯只在本页里派发（不经服务端）；位置与条数是本机浏览器的设置。
const N3_POSITIONS = ['bottom-center', 'right-bottom', 'right-top', 'left-bottom']
// v7 N3 修复：关键区域（顶栏、现价、五档、逐笔、快捷下单）不能盖；次要区域让不开时可以盖（只记说明）。三个角任何页面都不退回底部居中。
const N3_CRITICAL = ['header.topbar', '.qhead-px', '[data-ux-block="quote-stats"]', '.crypto-price', '.us-qhead-px', '[data-ux-block="orderbook"]', '[data-ux-block="ticks"]', '[data-ux-block="quick-order"]']
const N3_SOFT = ['.mt-page-header-actions', '.wtabs', '.wtabs-search', '.term-bottom-head', '[data-ux-block="breadth"]']
/** 弹出的这一摞：条数、实际位置、与关键 / 次要区域相交、整摞矩形。 */
const n3Measure = (h) => h.page.evaluate(({ critical, soft }) => {
  const row = document.querySelector('.notify-bar-row')
  const bars = [...document.querySelectorAll('[data-ux-block="notification"]')].map((b) => b.getBoundingClientRect())
  const hitsOf = (sels) => {
    const hits = []
    for (const sel of sels) for (const el of document.querySelectorAll(sel)) {
      const g = el.getBoundingClientRect()
      if (!(g.width > 0 && g.height > 0)) continue
      for (const b of bars) if (b.left < g.right && g.left < b.right && b.top < g.bottom && g.top < b.bottom) hits.push(sel)
    }
    return [...new Set(hits)]
  }
  const box = bars.length ? { left: Math.min(...bars.map((b) => b.left)), right: Math.max(...bars.map((b) => b.right)), top: Math.min(...bars.map((b) => b.top)), bottom: Math.max(...bars.map((b) => b.bottom)) } : null
  return { n: bars.length, position: row?.getAttribute('data-position'), wanted: row?.getAttribute('data-wanted-position'), covers: row?.getAttribute('data-covers'), critical: hitsOf(critical), soft: hitsOf(soft), box, vw: innerWidth, vh: innerHeight }
}, { critical: N3_CRITICAL, soft: N3_SOFT })
/** 这一摞是不是在所选的角：右侧的整摞中心在中线右边，左下在左边；底部的在下半屏，右上在上半屏；底部居中跨过中线。 */
const n3InCorner = (r, position) => {
  if (!r.box) return false
  const cx = (r.box.left + r.box.right) / 2
  const cy = (r.box.top + r.box.bottom) / 2
  if (position === 'bottom-center') return r.box.left < r.vw / 2 && r.box.right > r.vw / 2 && cy > r.vh / 2
  const side = position === 'left-bottom' ? cx < r.vw / 2 : cx > r.vw / 2
  const vert = position === 'right-top' ? cy < r.vh / 2 : cy > r.vh / 2
  return side && vert
}
async function n3StatusDotAndStack(h) {
  const dot = await h.page.evaluate(() => {
    const bell = document.querySelector('[data-ux-block="news-bell"]')
    const d = bell?.querySelector('.stream-dot')
    return d ? { status: d.getAttribute('data-stream-status'), cls: d.className, label: bell.getAttribute('aria-label') ?? '' } : null
  })
  h.record(dot ? (dot.status === 'connected' && /stream-dot-ok/.test(dot.cls) ? 'pass' : 'info') : 'fail', '铃铛上有推送连接状态点（N3）', dot ? `${dot.status}；${dot.label}` : '没有')
  await h.page.addInitScript(N2_RECORDER)
  let seq = 0
  const item = (code) => { seq += 1; const now = Date.now() + seq; return { id: `ux-n3:${now}`, source: 'cls_telegraph', ts: now, firstSeen: now, title: `【评审构造的资讯 ${seq}（N3 多条堆叠）】`, content: '评审构造，仅用于界面检查。', url: '', codes: code ? [code] : [], tags: [], importance: 3, clusterId: `ux-n3:${now}`, market: 'cn', sources: ['cls_telegraph'], category: 'macro', read: false, mine: false } }
  for (const position of N3_POSITIONS) {
    await h.page.evaluate((p) => localStorage.setItem('mt-news-prefs', JSON.stringify({ ...JSON.parse(localStorage.getItem('mt-news-prefs') || '{}'), toastMax: 3, toastPosition: p })), position)
    await h.goto(`#/watch/stock/${h.code}`)
    await h.page.reload({ waitUntil: 'domcontentloaded' })
    await h.settle()
    for (let i = 0; i < 3; i++) { await h.page.evaluate((it) => window.__uxEmit('news', 'news', it), item('')); await h.page.waitForTimeout(150) }
    await h.page.locator('[data-ux-block="notification"]').first().hover().catch(() => {})
    await h.page.waitForTimeout(400)
    const r = await n3Measure(h)
    h.record(r.n === 3 ? 'pass' : 'fail', `同时显示 3 条（${position}）`, `${r.n} 条`)
    h.record(r.position === position && n3InCorner(r, position) ? 'pass' : 'fail', `按所选的角出现（${position}）`, `实际 ${r.position}，整摞 x ${Math.round(r.box?.left ?? 0)}–${Math.round(r.box?.right ?? 0)}、y ${Math.round(r.box?.top ?? 0)}–${Math.round(r.box?.bottom ?? 0)}`)
    h.record(r.critical.length === 0 ? 'pass' : 'fail', `不挡现价、五档、逐笔、快捷下单（${position}）`, `相交 ${r.critical.join('、') || '无'}；盖住的次要区域 ${r.soft.join('、') || '无'}（covers=${r.covers}）`)
    await h.shot(`n3-${position}`)
    await h.page.mouse.move(5, 5)
  }
  // v7 N3 修复（主人 12-21 晚）：加密看盘页选右下，弹出在右下角区域，不在底部居中
  await h.page.evaluate(() => localStorage.setItem('mt-news-prefs', JSON.stringify({ ...JSON.parse(localStorage.getItem('mt-news-prefs') || '{}'), toastMax: 3, toastPosition: 'right-bottom' })))
  await h.goto('#/markets/crypto?symbol=BTCUSDT')
  await h.page.reload({ waitUntil: 'domcontentloaded' })
  await h.settle()
  for (let i = 0; i < 3; i++) { await h.page.evaluate((it) => window.__uxEmit('news', 'news', it), item('')); await h.page.waitForTimeout(150) }
  await h.page.locator('[data-ux-block="notification"]').first().hover().catch(() => {})
  await h.page.waitForTimeout(400)
  const crypto = await n3Measure(h)
  h.record(crypto.position === 'right-bottom' && n3InCorner(crypto, 'right-bottom') ? 'pass' : 'fail', '加密看盘页选右下：弹出在右下角区域（不在底部居中）', `实际 ${crypto.position}，整摞 x ${Math.round(crypto.box?.left ?? 0)}–${Math.round(crypto.box?.right ?? 0)}、y ${Math.round(crypto.box?.top ?? 0)}–${Math.round(crypto.box?.bottom ?? 0)}（视口 ${crypto.vw}×${crypto.vh}）；盖住的次要区域 ${crypto.soft.join('、') || '无'}`)
  h.record(crypto.critical.length === 0 ? 'pass' : 'fail', '加密看盘页右下不挡现价', crypto.critical.join('、') || '无')
  await h.shot('n3-crypto-right-bottom')
  await h.page.mouse.move(5, 5)
  // Fable 评审 #158 必须改 1：右下连续来 3 条，第 1 条的横向坐标不变（纵向往里挤是预期的，横向不能动、不能换边）
  await h.page.evaluate(() => localStorage.setItem('mt-news-prefs', JSON.stringify({ ...JSON.parse(localStorage.getItem('mt-news-prefs') || '{}'), toastMax: 3, toastPosition: 'right-bottom' })))
  await h.goto(`#/watch/stock/${h.code}`)
  await h.page.reload({ waitUntil: 'domcontentloaded' })
  await h.settle()
  const first = item('')
  await h.page.evaluate((it) => window.__uxEmit('news', 'news', it), first)
  await h.page.waitForTimeout(400)
  const firstHead = first.title.replace(/^【|】$/g, '')
  const rectOf = () => h.page.evaluate((head) => {
    const bar = [...document.querySelectorAll('[data-ux-block="notification"]')].find((b) => b.querySelector('.notify-bar-title')?.textContent === head)
    const r = bar?.getBoundingClientRect()
    return r ? { left: Math.round(r.left), right: Math.round(r.right), position: document.querySelector('.notify-bar-row')?.getAttribute('data-position') } : null
  }, firstHead)
  const before = await rectOf()
  for (let i = 0; i < 2; i++) { await h.page.evaluate((it) => window.__uxEmit('news', 'news', it), item('')); await h.page.waitForTimeout(200) }
  await h.page.waitForTimeout(300)
  const after = await rectOf()
  const steady = !!before && !!after && before.left === after.left && before.right === after.right && before.position === after.position
  h.record(steady ? 'pass' : 'fail', '连续来 3 条，第 1 条横向不动（N3，右下）', `第 1 条：${before ? `x ${before.left}–${before.right}（${before.position}）` : '没出现'} → ${after ? `x ${after.left}–${after.right}（${after.position}）` : '已不在'}`)
  await h.page.mouse.move(5, 5)
  // 超出条数时最旧的先收起：条数设成 2，再来 1 条
  await h.page.evaluate(() => localStorage.setItem('mt-news-prefs', JSON.stringify({ ...JSON.parse(localStorage.getItem('mt-news-prefs') || '{}'), toastMax: 2, toastPosition: 'bottom-center' })))
  await h.page.reload({ waitUntil: 'domcontentloaded' })
  await h.settle()
  const titles = []
  for (let i = 0; i < 3; i++) { const it = item(''); titles.push(it.title); await h.page.evaluate((x) => window.__uxEmit('news', 'news', x), it); await h.page.waitForTimeout(150) }
  await h.page.waitForTimeout(300)
  const left = await h.page.evaluate(() => [...document.querySelectorAll('[data-ux-block="notification"] .notify-bar-title')].map((a) => a.textContent))
  const ok = left.length === 2 && !left.some((t) => titles[0].includes(t.replace(/^【|】$/g, '')))
  h.record(ok ? 'pass' : 'fail', '超出条数时最旧的先收起（N3）', left.join(' / ') || '没有')
  await h.page.evaluate(() => localStorage.removeItem('mt-news-prefs'))
}

/** X16 第 7 处：资讯详情的“AI 摘要未开”点了到设置里“资讯 AI 摘要与打标”那一行。 */
async function n2AISettingsJump(h) {
  const ai = await h.apiJSON('/api/news/ai')
  if (ai?.enabled) { h.record('info', '“AI 摘要未开”→ 设置（X16 第 7 处）', '这台实例开着资讯 AI 摘要，没有这个标签'); return }
  const d = await n2OpenDetail(h)
  if (!d?.tag) { h.record(d ? 'fail' : 'not-observed', '“AI 摘要未开”→ 设置（X16 第 7 处）', d ? '详情里没有标签' : '列表里没有带关联证券的资讯'); return }
  const tag = await h.find(['[data-ux-block="news-detail"] [data-jump="ai-settings"]'])
  await h.click(tag, `点“${d.tag.text}”`)
  await h.settle()
  const landed = await h.page.evaluate(() => {
    const r = document.querySelector('.setting-row[data-setting-key="news.llmTags"]')?.getBoundingClientRect()
    return { hash: location.hash, inView: !!r && r.top >= 0 && r.bottom <= innerHeight }
  })
  h.record(/settings/.test(landed.hash) && landed.inView ? 'pass' : 'fail', '“AI 摘要未开”→ 设置那一项（X16 第 7 处）', `${d.tag.text} → ${landed.hash}；那一行${landed.inView ? '在' : '不在'}视口内`)
  await h.shot('x16-7-ai-settings')
}

/** X12 的触发部分：构造一次告警触发，提示带“去看盘”、点了进看盘；后台时弹系统通知“告警 ·”、点了进看盘。 */
async function n2AlertTrigger(h) {
  const origin = new URL(h.page.url()).origin
  await h.page.context().grantPermissions(['notifications'], { origin })
  await h.page.addInitScript(N2_RECORDER)
  await h.page.addInitScript(() => { try { localStorage.setItem('mt-news-prefs', JSON.stringify({ autoRefresh: true, systemNotify: true, systemForeground: false })) } catch { /* 无存储 */ } })
  await h.goto('#/today')
  await h.page.reload({ waitUntil: 'domcontentloaded' })
  await h.settle()
  const code = h.code
  const entry = (id) => ({ id, alertId: id, kind: 'stock', code, name: '', metric: 'price', value: 1, message: `${code} ，价格（评审构造的一次触发）`, triggeredAt: Date.now() })
  const sent = await h.page.evaluate((e) => window.__uxEmit('alert_triggered', 'alerts', e), entry(9_000_001))
  if (!sent) { h.record('not-observed', '告警触发（构造）', '页面没有连上推流'); return }
  const btn = await h.find(['.mt-toast-stack button:has-text("去看盘")'], { timeout: 5000 })
  h.record(btn ? 'pass' : 'fail', '触发提示带“去看盘”', btn ? (await h.page.locator('.mt-toast-stack').first().innerText()).replace(/\s+/g, ' ') : '提示里没有按钮')
  await h.shot('x12-trigger-toast')
  if (btn) {
    await h.click(btn, '点“去看盘”')
    await h.settle()
    const hash = await h.page.evaluate(() => location.hash)
    h.record(hash.includes(code) && /watch/.test(hash) ? 'pass' : 'fail', '触发提示点了进看盘页', hash)
  }
  await h.goto('#/today')
  await h.page.evaluate(() => window.__uxSetHidden(true))
  await h.page.waitForTimeout(800)
  await h.page.evaluate((e) => window.__uxEmit('alert_triggered', 'alerts', e), entry(9_000_002))
  await h.page.waitForTimeout(2500)
  const note = await h.page.evaluate(() => window.__uxNotes.find((n) => n.title.startsWith('告警')) ?? null)
  h.record(note ? 'pass' : 'fail', '页面在后台时弹系统通知，标题以“告警 ·”开头', note ? `${note.title} / ${note.tag}${note.recorder ? '（浏览器不支持通知权限，用记录器替身断言）' : ''}` : '没有调用 Notification')
  if (note) {
    await h.page.evaluate(() => { const i = window.__uxNotes.findIndex((n) => n.title.startsWith('告警')); window.__uxNoteObjs[i]?.onclick?.() })
    await h.page.evaluate(() => window.__uxSetHidden(false))
    await h.settle()
    const hash = await h.page.evaluate(() => location.hash)
    h.record(hash.includes(code) && /watch/.test(hash) ? 'pass' : 'fail', '点系统通知进看盘页', hash)
    await h.shot('x12-trigger-system-notice')
  } else await h.page.evaluate(() => window.__uxSetHidden(false))
}

/** 把本包的步骤接到已有场景后面（W3 定义的 X12、X16）；没有时推入同号场景。 */
function n2Extend(id, extra, { title, pass, dims }) {
  const s = SCENARIOS.find((x) => x.id === id)
  if (!s) { SCENARIOS.push({ id, suite: 'v7', dims, title, phase: 'any', pass, run: extra }); return }
  const base = s.run
  s.run = async (h) => { await base(h); await extra(h) }
  s.pass = `${s.pass}；${pass}`
  for (const d of dims) if (!s.dims.includes(d)) s.dims.push(d)
}
n2Extend('X12', n2AlertTrigger, { title: '告警触发可点进看盘（X12 的触发部分）', dims: ['A', 'D', 'G'], pass: '触发部分（N2）：触发提示带“去看盘”，点了进看盘页；系统通知开着、页面在后台时弹“告警 ·”系统通知，点了进看盘页' })
n2Extend('X16', n2AISettingsJump, { title: '抽查断头路（N2 的第 7 处）', dims: ['A', 'D'], pass: '第 7 处（N2）：资讯详情“AI 摘要未开”→ 设置里那一项' })

// v7-W6：X9 盘中打开持仓页看自己赚了还是亏了、X10 盘中把一只持仓卖掉一半（方案 5.1、7.1、7.2 第 1、2 项）。UX_SCENARIOS=X9,X10。
// X9 只读（主实例可跑）；X10 默认只预填、不提交，UX_ALLOW_WRITE=1（临时评审容器）才点“模拟卖出”。
const W6_HOLD = '[data-ux-block="holdings"]'
const W6_QUICK = '[data-ux-block="quick-order"]'
const W6_LIVE_PHASES = ['preopen', 'open', 'lunch', 'closing']

/** 持仓页当前选中的模拟账户（页面默认选第一个）与它的盘中估值；没有账户时返回 null。 */
async function w6Account(h) {
  const list = await h.apiJSON('/api/sim/accounts')
  const id = list?.accounts?.[0]?.id
  if (!id) return null
  return { id, accounts: list.accounts.length, live: await h.apiJSON(`/api/sim/accounts/${id}/live`) }
}

/** 持仓表在当前宽度是否横滚，与表头文字。 */
const w6Layout = (h) => h.page.evaluate((sel) => {
  const root = document.querySelector(sel)
  const scroll = root?.querySelector('.table-scroll')
  return {
    sw: scroll?.scrollWidth ?? 0, cw: scroll?.clientWidth ?? 0, vw: innerWidth,
    heads: [...(root?.querySelectorAll('thead th') ?? [])].map((th) => th.innerText.replace(/\s+/g, ' ').trim()).filter(Boolean),
    prices: [...(root?.querySelectorAll('[data-live-price]') ?? [])].map((el) => ({ sec: el.getAttribute('data-live-sec'), price: Number(el.getAttribute('data-live-price')), from: el.getAttribute('data-live-from') })),
  }
}, W6_HOLD)

SCENARIOS.push({
  id: 'X9', suite: 'v7',
  dims: ['A', 'B', 'G'],
  title: '盘中打开持仓页看自己赚了还是亏了',
  phase: 'any',
  pass: '交易时段：现价与今日页同一时刻的价一致（差一个刷新周期以内）；资产条“今日”与今日页“持仓今日盈亏”相差不超过一个刷新周期的波动；总资产角标“盘中估算 hh:mm”；价格 10 秒内至少更新一次。收盘后到零点：列头写“收盘价（今天）”并保留“今日涨跌、今日盈亏”，总资产角标“收盘 15:00”或（日线入库后）“收盘 mm-dd”，没有“盘中估算”，今日盈亏与今日页一致；盘前、休市日按上一个收盘日。1440、1280 宽持仓表不横滚',
  async run(h) {
    await h.goto('#/portfolio')
    const table = await h.find([`${W6_HOLD} table`], { timeout: 15000 })
    const acc = await w6Account(h)
    if (!acc || !table) { h.record('info', '持仓表', acc ? '账户空仓' : '没有模拟账户'); await h.shot('x9-empty'); return }
    const status = await h.apiJSON('/api/market/status')
    const live = !!status?.tradingDay && W6_LIVE_PHASES.includes(status?.phase)
    await h.page.waitForTimeout(3000)
    const a = await w6Layout(h)
    const strip = await h.blockText('asset-bar') ?? ''
    const holdText = await h.blockText('holdings') ?? ''
    if (live && acc.live?.estimated) {
      h.record(a.heads.includes('成本 / 现价') && a.heads.includes('今日涨跌') && a.heads.includes('今日盈亏') ? 'pass' : 'fail', '交易时段列头“成本 / 现价”与“今日涨跌、今日盈亏”', a.heads.join(' | '))
      h.record(/盘中估算 \d{2}:\d{2}/.test(strip) ? 'pass' : 'fail', '总资产角标“盘中估算 hh:mm”', strip.slice(0, 80))
      await h.page.waitForTimeout(10_000)
      const b = await w6Layout(h)
      const moved = b.prices.filter((x) => a.prices.find((y) => y.sec === x.sec && y.price !== x.price)).length
      h.record(b.prices.length ? (moved > 0 ? 'pass' : 'info') : 'fail', '价格 10 秒内更新', `现价 ${b.prices.length} 只（推送 ${b.prices.filter((x) => x.from === 'push').length}、轮询 ${b.prices.filter((x) => x.from === 'poll').length}）；10 秒内变动 ${moved} 只${status?.phase === 'lunch' ? '（午间休市，价格不动属正常）' : ''}`)
      // 和今日页同一时刻比：今日页“我的今天”的行价与持仓合计（今日页是全部账户加总，只有一个账户时才可比）
      const myday = await h.apiJSON('/api/home/my-day')
      const dayRows = new Map((myday?.rows ?? []).filter((r) => r.price != null).map((r) => [`${r.kind}:${r.code}`, r.price]))
      const diffs = b.prices.filter((x) => dayRows.has(x.sec)).map((x) => ({ sec: x.sec, spread: Math.abs(x.price / dayRows.get(x.sec) - 1) }))
      const worst = diffs.reduce((m, d) => Math.max(m, d.spread), 0)
      h.record(diffs.length ? (worst <= 0.005 ? 'pass' : 'fail') : 'info', '现价与今日页一致（≤0.5%）', diffs.length ? `${diffs.length} 只，最大差 ${(worst * 100).toFixed(2)}%` : '今日页没有可比的行')
      const liveNow = await h.apiJSON(`/api/sim/accounts/${acc.id}/live`)
      if (acc.accounts === 1 && myday?.holdings?.available && liveNow?.dayPnL != null) {
        const gap = Math.abs(liveNow.dayPnL - myday.holdings.dayPnL)
        const tol = Math.max(50, Math.abs(liveNow.value ?? 0) * 0.002)
        h.record(gap <= tol ? 'pass' : 'fail', '“今日”与今日页持仓今日盈亏一致', `持仓页 ${liveNow.dayPnL.toFixed(2)}，今日页 ${myday.holdings.dayPnL.toFixed(2)}，差 ${gap.toFixed(2)}（容差 ${tol.toFixed(0)}）`)
      } else {
        h.record('info', '“今日”与今日页持仓今日盈亏一致', acc.accounts > 1 ? `有 ${acc.accounts} 个账户，今日页是加总，不可比` : '今日页持仓合计暂不可用')
      }
      const { evaluateLivePrices, extractLivePrices, evaluateEstimated, extractEstimated } = await import('./checks.mjs')
      const lp = evaluateLivePrices(await h.page.evaluate(extractLivePrices))
      h.record(lp.mismatches.length || lp.unlabeled ? 'fail' : 'pass', '价格一致（7.2 第 1 项）', `${lp.checked} 个现价元素、${lp.groups} 只证券；不一致 ${lp.mismatches.map((m) => `${m.sec} ${m.min}–${m.max}`).join('、') || '0'}`)
      const est = evaluateEstimated(await h.page.evaluate(extractEstimated))
      h.record(est.checked && !est.missing.length ? 'pass' : 'fail', '盘中标注（7.2 第 2 项）', `${est.checked} 个盘中金额；没标注的 ${est.missing.map((m) => `${m.where}:${m.text}`).join('、') || '0'}`)
    } else if (acc.live?.basis === 'close' || acc.live?.basis === 'daily') {
      // v9 L13-A：收盘后用收盘报价，当天日线入库后换成入库的收盘价，当天的盈亏一直在
      const day = String(acc.live.day ?? '').slice(5)
      const badge = acc.live.basis === 'close' ? '收盘 15:00' : `收盘 ${day}`
      h.record(a.heads.includes(`成本 / 收盘价（${day}）`) && a.heads.includes('今日涨跌') && a.heads.includes('今日盈亏') ? 'pass' : 'fail', '收盘后列头“收盘价（今天）”与“今日涨跌、今日盈亏”', a.heads.join(' | '))
      h.record(strip.includes(badge) && !/盘中估算/.test(strip + holdText) ? 'pass' : 'fail', `总资产角标“${badge}”，没有“盘中估算”`, strip.slice(0, 80))
      h.record(/截至 \d{2}-\d{2} 收盘/.test(strip) ? 'pass' : 'fail', '总收益写明截至哪天', strip.slice(0, 140))
      const shown = Number(acc.live.equity).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
      h.record(strip.includes(shown) ? 'pass' : 'fail', '总资产与接口一致', `接口 ${shown}（${acc.live.basis}）`)
      const myday = await h.apiJSON('/api/home/my-day')
      if (acc.accounts === 1 && myday?.holdings?.available && !acc.live.atClose) {
        const gap = Math.abs(acc.live.dayPnL - myday.holdings.dayPnL)
        h.record(gap < 0.01 ? 'pass' : 'fail', '收盘后今日盈亏与今日页一致', `持仓页 ${acc.live.dayPnL.toFixed(2)}，今日页 ${myday.holdings.dayPnL.toFixed(2)}`)
      } else h.record('info', '收盘后今日盈亏与今日页一致', acc.live.atClose ? `有 ${acc.live.atClose} 只按上一个收盘价计，不可比` : '多个账户或今日页持仓合计暂不可用')
    } else {
      const head = a.heads.find((t) => /^成本 \/ 收盘价（\d{2}-\d{2}）$/.test(t))
      h.record(head && !a.heads.includes('今日盈亏') ? 'pass' : 'fail', '非交易时段列头“收盘价（日期）”', a.heads.join(' | '))
      h.record(!/盘中估算/.test(strip + holdText) ? 'pass' : 'fail', '非交易时段没有“盘中估算”', /收盘 \d{2}-\d{2}/.test(strip) ? '总资产写“收盘 mm-dd”' : strip.slice(0, 60))
      const view = await h.apiJSON(`/api/sim/accounts/${acc.id}`)
      const equity = view?.state?.equity
      const shown = equity != null ? equity.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 }) : ''
      h.record(shown && strip.includes(shown) ? 'pass' : 'fail', '总资产与收盘口径一致', `接口 ${shown}，资产条「${strip.slice(0, 60)}」`)
      h.record('not-observed', '交易时段的现价、今日盈亏与“盘中估算”', `${status?.label ?? '市场状态未知'}，换交易时段再跑（Go 测试注入时钟覆盖）`)
    }
    h.record(a.sw <= a.cw + 1 ? 'pass' : 'fail', `持仓表 ${a.vw} 宽不横滚`, `内容宽 ${a.sw}px / 可见 ${a.cw}px`)
    await h.shot('x9')
    await h.page.setViewportSize({ width: 1280, height: 800 })
    await h.page.waitForTimeout(800)
    const narrow = await w6Layout(h)
    h.record(narrow.sw <= narrow.cw + 1 ? 'pass' : 'fail', '持仓表 1280 宽不横滚', `内容宽 ${narrow.sw}px / 可见 ${narrow.cw}px；列 ${narrow.heads.join(' | ')}`)
    await h.shot('x9-1280')
    await h.page.setViewportSize(h.viewport)
    await h.page.waitForTimeout(500)
    await h.check('持仓页')
  },
})

SCENARIOS.push({
  id: 'X10', suite: 'v7',
  dims: ['A', 'B', 'D'],
  title: '盘中想把一只持仓卖掉一半',
  phase: 'any',
  pass: '点那一行的“卖”：快捷下单里代码、名称已填，数量是可卖数量；点 1/2 数量变成一半并按 100 取整；右上角写具体成交日（下一个交易日的日期和星期）；点“模拟卖出”后委托进入待成交、经过风控。从点“卖”到提交不超过 3 次点击，没有跳过预览或风控的入口',
  async run(h) {
    await h.goto('#/portfolio')
    await h.find([`${W6_HOLD} table`], { timeout: 15000 })
    const acc = await w6Account(h)
    const rows = acc?.live?.rows ?? []
    const want = process.env.UX_X10_CODE || '000651'
    const target = rows.find((r) => r.code === want && r.sellable >= 200) ?? rows.find((r) => r.sellable >= 200)
    if (!target) { h.record('info', '可卖的持仓', rows.length ? '没有可卖数量 ≥200 的持仓' : '没有模拟盘持仓'); return }
    const label = `${target.name || target.code} ${target.code}`
    const sell = h.page.locator(`${W6_HOLD} button[aria-label^="模拟卖出 ${label}"]`).first()
    if (!(await sell.count())) { h.record('fail', '行尾“卖”', `没有找到 ${label} 的“卖”按钮`); return }
    const startClicks = h.clicks
    await h.click(sell, `点 ${label} 的“卖”`)
    const quick = h.page.locator(W6_QUICK).first()
    const form = await quick.evaluate((root) => ({
      tag: root.querySelector('.panel-head .tag')?.textContent?.trim() ?? '',
      qty: Number(root.querySelector('input[aria-label="委托股数"]')?.value ?? 0),
      focused: document.activeElement?.getAttribute('aria-label') ?? '',
      match: root.querySelector('[data-match-date]')?.textContent?.trim() ?? '',
      matchDate: root.querySelector('[data-match-date]')?.getAttribute('data-match-date') ?? '',
      primary: root.querySelector('.ph-quick-row .btn-primary')?.textContent?.trim() ?? '',
      fracs: [...root.querySelectorAll('[data-sell-fractions] button')].map((b) => b.textContent.trim()),
    }))
    h.record(form.tag.includes(target.code) && form.qty === target.sellable ? 'pass' : 'fail', '代码、名称已填，数量是可卖数量', `「${form.tag}」数量 ${form.qty}，可卖 ${target.sellable}；焦点在「${form.focused}」；主按钮「${form.primary}」`)
    const nextDate = acc.live?.nextMatchDate ?? ''
    h.record(/^\d{2}-\d{2}（周.）收盘价成交$/.test(form.match) && nextDate && form.matchDate === nextDate ? 'pass' : 'fail', '右上角写具体成交日', `「${form.match}」，接口 nextMatchDate=${nextDate}`)
    h.record(form.fracs.join(' ') === '1/4 1/2 全部' ? 'pass' : 'fail', '1/4、1/2、全部', form.fracs.join(' '))
    await h.click(quick.locator('[data-sell-fractions] button', { hasText: '1/2' }).first(), '点 1/2')
    const half = Number(await quick.locator('input[aria-label="委托股数"]').inputValue())
    const expect = Math.floor(target.sellable / 2 / 100) * 100
    h.record(half === expect ? 'pass' : 'fail', '1/2 按 100 股取整', `可卖 ${target.sellable} → ${half}（应为 ${expect}）`)
    await h.shot('x10-prefilled', { locator: quick })
    if (!h.allowWrite) {
      h.record('not-observed', '点“模拟卖出”后进入待成交并经过风控', '只读模式不提交（UX_ALLOW_WRITE=1 时在临时容器里提交）')
      h.record(h.clicks - startClicks + 1 <= 3 ? 'pass' : 'fail', '从点“卖”到提交不超过 3 次点击', `卖 → 1/2 → 模拟卖出 = ${h.clicks - startClicks + 1} 次`)
      return
    }
    const before = (await h.apiJSON(`/api/sim/accounts/${acc.id}`))?.orders?.length ?? 0
    await h.click(quick.locator('button', { hasText: '模拟卖出' }).first(), '点“模拟卖出”')
    h.record(h.clicks - startClicks <= 3 ? 'pass' : 'fail', '从点“卖”到提交不超过 3 次点击', `${h.clicks - startClicks} 次`)
    await h.page.waitForTimeout(1500)
    const fb = (await quick.locator('[data-ux-block="order-feedback"]').first().innerText().catch(() => '')).replace(/\s+/g, ' ')
    const view = await h.apiJSON(`/api/sim/accounts/${acc.id}`)
    const placed = (view?.orders ?? []).slice(before).find((o) => o.code === target.code && o.side === 'sell')
    if (placed) h.record(placed.status === 'pending' && placed.qty === half ? 'pass' : 'fail', '委托进入待成交（经核心风控）', `#${placed.id} ${placed.side} ${placed.qty} ${placed.status}；面板「${fb.slice(0, 80)}」`)
    else h.record(/风控/.test(fb) ? 'pass' : 'fail', '提交经过风控', `没有新委托；面板「${fb.slice(0, 120)}」`)
    const after = await h.apiJSON(`/api/sim/accounts/${acc.id}/live`)
    const row = (after?.rows ?? []).find((r) => r.code === target.code)
    if (placed && row) h.record(row.sellable === target.sellable - half ? 'pass' : 'fail', '可卖数量扣掉待成交卖单', `${target.sellable} → ${row.sellable}`)
    await h.shot('x10-placed', { locator: quick })
  },
})

// v7 历史分时：日 K 上双击某一天，弹出当天分时卡片（A 股走通达信历史分时，加密走交易所 1 分钟线）。UX_SCENARIOS=X21。只读。
// 双击的那一根靠“移鼠标读图例日期”二分找到（K 线画在 canvas 上）：图例第一格是十字线所在那根的日期，随横坐标单调。
// 核对口径：卡片标题日期 = 双击那天；接口给出的分时末点 = 当天收盘价 = 日线接口里那天的不复权收盘价（加密为当天 UTC 日 K 收盘）。

/** 在容器里的 K 线图上找到 date 那一根的横坐标（视口坐标）；日期不在可见范围时向右拖动图表看更早的，最多拖 3 次。 */
async function histBarPoint(h, container, date) {
  for (let drag = 0; drag <= 3; drag++) {
    const box = await h.page.locator(`${container} canvas`).first().boundingBox().catch(() => null)
    if (!box) return null
    const y = box.y + box.height * 0.45
    const at = async (x) => {
      await h.page.mouse.move(x, y)
      await h.page.waitForTimeout(60)
      return h.page.evaluate((sel) => {
        const legend = document.querySelector(`${sel} div.mono > span.font-medium`)
        return legend?.textContent?.trim().slice(0, 10) ?? ''
      }, container)
    }
    // 价格轴是另一块画布，第一块画布整宽都是 K 线区；右边只留几像素，最近几天的 K 线才找得到。
    let lo = box.x + 8, hi = box.x + box.width - 4
    const left = await at(lo)
    if (left && left > date) {
      await h.page.mouse.move(box.x + box.width * 0.25, y)
      await h.page.mouse.down()
      await h.page.mouse.move(box.x + box.width * 0.85, y, { steps: 8 })
      await h.page.mouse.up()
      await h.page.waitForTimeout(1200)
      continue
    }
    for (let i = 0; i < 14 && hi - lo > 1; i++) {
      const mid = (lo + hi) / 2
      const d = await at(mid)
      if (!d) { hi = mid; continue }
      if (d === date) return { x: mid, y }
      if (d < date) lo = mid
      else hi = mid
    }
    const last = await at(hi)
    return last === date ? { x: hi, y } : null
  }
  return null
}

/** dates（升序）里不晚于 target 的最后一天。 */
function histPickDate(dates, target) {
  let pick = null
  for (const d of dates) if (d <= target) pick = d
  return pick
}

const histDaysAgo = (n) => new Date(Date.now() + 8 * 3600_000 - n * 86400_000).toISOString().slice(0, 10)

/** 双击 date 那一根，等卡片出来，核对日期、末点与收盘；返回是否通过。 */
async function histOpenCard(h, container, date, label, verify) {
  const pt = await histBarPoint(h, container, date)
  if (!pt) { h.record('fail', `${label}：在日 K 上找到 ${date} 那一根`, '图例日期二分没找到（图表没画出或日期不在本地日线里）'); return false }
  await h.page.mouse.dblclick(pt.x, pt.y)
  const card = await h.find(['[data-dmcard]'], { timeout: 8000 })
  if (!card) { h.record('fail', `${label}：双击 ${date} 弹出分时卡片`, '8 秒内没出现卡片'); return false }
  await h.page.locator('[data-dmcard] canvas, [data-dmcard] [data-dmcard-reason]').first().waitFor({ state: 'visible', timeout: 15000 }).catch(() => {})
  const shown = await card.getAttribute('data-date')
  const close = (await h.page.locator('[data-dmcard] [data-stat="收"]').first().textContent().catch(() => ''))?.trim()
  const reason = (await h.page.locator('[data-dmcard] [data-dmcard-reason]').first().textContent().catch(() => ''))?.trim()
  h.record(shown === date ? 'pass' : 'fail', `${label}：双击 ${date} 弹出那一天的分时卡片`, `卡片日期 ${shown}${reason ? `；卡片说明「${reason}」` : ''}`)
  const v = await verify(date)
  h.record(v.ok ? 'pass' : 'fail', `${label}：${date} 分时末点等于当天收盘`, `${v.text}；卡片“收” ${close || '—'}`)
  return shown === date
}

SCENARIOS.push({
  id: 'X21', suite: 'v7',
  dims: ['A', 'B', 'C'],
  title: '在日 K 上双击某一天，看那天的分时',
  phase: 'any',
  pass: 'A 股看盘日 K 上双击 30 天前、1 年前各一根：卡片出现、标题是那一天，分时末点等于当天不复权收盘价（日线接口同日收盘），昨收为真实昨收；Esc 关闭。加密现货日 K 同理（末点等于那天 UTC 日 K 收盘）。1440、1280 宽各截一张',
  async run(h) {
    const code = h.code
    const series = await h.apiJSON(`/api/securities/stock/${code}/series?local=1`)
    const dates = series?.dates ?? []
    const rawClose = new Map(dates.map((d, i) => [d, series.close[i]]))
    const period = '[data-ux-block="chart-tools"] [role=tablist][aria-label="图表周期"]'
    await h.goto(`#/watch?kind=stock&code=${code}`)
    await h.find([period], { timeout: 10000 })
    await h.click(h.page.locator(`${period} [role=tab]`, { hasText: '日K' }).first(), '切到日 K')
    await h.find(['.wchart canvas'], { timeout: 10000 })
    await h.page.waitForTimeout(1500)
    const cnVerify = async (date) => {
      const md = await h.apiJSON(`/api/securities/stock/${code}/minute-day?date=${date}`)
      const last = md?.points?.at(-1)?.price
      const raw = rawClose.get(date)
      const ok = !!md?.available && last != null && Math.abs(last - md.close) < 0.0015 && (raw == null || Math.abs(last - raw) < 0.0015)
      return { ok, text: md?.available ? `末点 ${last}，接口收盘 ${md.close}，日线不复权收盘 ${raw ?? '本地没有'}，昨收 ${md.preClose}${md.preCloseNote ? `（${md.preCloseNote}）` : ''}，来源 ${md.source}${md.cached ? '（缓存）' : ''}` : `不可用：${md?.reason ?? '接口没返回'}` }
    }
    for (const [n, label] of [[30, 'A 股 30 天前'], [365, 'A 股 1 年前']]) {
      const date = histPickDate(dates, histDaysAgo(n))
      if (!date) { h.record('not-observed', label, '本地日线不够长'); continue }
      const opened = await histOpenCard(h, '.wchart', date, label, cnVerify)
      if (!opened) continue
      await h.shot(`x21-cn-${n}d`)
      if (n === 30) {
        await h.page.setViewportSize({ width: 1280, height: 800 })
        await h.page.waitForTimeout(800)
        await h.shot('x21-cn-30d-1280')
        await h.page.setViewportSize(h.viewport)
        await h.page.waitForTimeout(500)
      }
      await h.page.keyboard.press('Escape')
      await h.page.waitForTimeout(300)
      h.record((await h.page.locator('[data-dmcard]').count()) === 0 ? 'pass' : 'fail', `${label}：Esc 关闭卡片`, '')
    }

    // 加密：BTCUSDT 现货日 K（UTC 日）
    const state = await h.apiJSON('/api/crypto')
    const sym = (state?.symbols ?? []).includes('BTCUSDT') ? 'BTCUSDT' : state?.symbols?.[0]
    if (!sym) { h.record('not-observed', '加密日 K 双击', '没有配置加密品种'); return }
    const kl = await h.apiJSON(`/api/crypto/klines?symbol=${sym}&interval=1d&to=0&limit=500&venue=auto&market=spot`)
    const bars = kl?.bars ?? kl?.klines ?? []
    const utcDate = (t) => new Date(t).toISOString().slice(0, 10)
    const dayClose = new Map(bars.map((b) => [utcDate(b.t), b.c]))
    await h.goto(`#/markets/crypto?symbol=${sym}`)
    const iv = await h.find(['[data-ux-block="crypto-toolbar"] button:has-text("日线")', 'button:has-text("日线")'], { timeout: 10000 })
    if (iv) await h.click(iv, '切到日线')
    await h.find(['.crypto-chart canvas'], { timeout: 10000 })
    await h.page.waitForTimeout(1500)
    const cryptoVerify = async (date) => {
      const md = await h.apiJSON(`/api/crypto/minute-day?symbol=${sym}&date=${date}&venue=auto`)
      const last = md?.points?.at(-1)?.price
      const k = dayClose.get(date)
      const ok = !!md?.available && last != null && last === md.close && (k == null || Math.abs(last / k - 1) < 1e-6)
      return { ok, text: md?.available ? `${md.points.length} 个分钟点，末点 ${last}，当天日 K 收盘 ${k ?? '本地没有'}，昨收 ${md.preClose}，来源 ${md.source}` : `不可用：${md?.reason ?? '接口没返回'}` }
    }
    const cdates = [...dayClose.keys()].sort()
    for (const [n, label] of [[30, '加密 30 天前'], [365, '加密 1 年前']]) {
      const date = histPickDate(cdates, histDaysAgo(n))
      if (!date) { h.record('not-observed', label, '本地日 K 不够长'); continue }
      if (await histOpenCard(h, '.crypto-chart', date, label, cryptoVerify)) {
        await h.shot(`x21-crypto-${n}d`)
        await h.page.keyboard.press('Escape')
        await h.page.waitForTimeout(300)
      }
    }

    // 美股（第二步）：正常的一天（约 1 周前）、提前收盘日（感恩节次日，210 分钟）、拆股当天。日期是美东日期。
    // UX_US_HIST="AAPL:2026-11-27,KLAC:2026-06-12" 可换成别的提前收盘日、拆股日。
    const usStatus = await h.apiJSON('/api/us/status')
    if (!usStatus?.installed) { h.record('not-observed', '美股日 K 双击', '没有安装美股插件'); return }
    const usCases = [['AAPL', null, '美股正常一天']]
    for (const item of (process.env.UX_US_HIST || 'AAPL:2026-11-27,KLAC:2026-06-12').split(',')) {
      const [code, date] = item.split(':')
      if (code && date) usCases.push([code, date, date.endsWith('-11-27') ? '美股提前收盘日' : '美股拆股日'])
    }
    for (const [code, want, label] of usCases) {
      const daily = await h.apiJSON(`/api/securities/us/${code}/daily`)
      const udates = daily?.dates ?? []
      const date = want && udates.includes(want) ? want : want ? null : histPickDate(udates, histDaysAgo(7))
      if (!date) { h.record('not-observed', label, `${code} 本地日线里没有 ${want ?? '一周前'}`); continue }
      await h.goto(US_HASH(code))
      const tab = await h.find(['[data-ux-block="us-watch"] [role=tablist][aria-label="图表周期"] [role=tab]:has-text("日 K")', '[role=tablist][aria-label="图表周期"] [role=tab]:has-text("日")'], { timeout: 10000 })
      if (tab) await h.click(tab, '切到日 K')
      await h.find(['.us-chart canvas'], { timeout: 10000 })
      await h.page.waitForTimeout(1500)
      const usVerify = async (d) => {
        const t0 = Date.now()
        const md = await h.apiJSON(`/api/securities/us/${code}/minute-day?date=${d}`)
        const last = md?.points?.at(-1)?.price
        const ok = !!md?.available && last != null && Math.abs(last - md.close) < 0.011
        return { ok, text: md?.available ? `${md.points.length}/${md.slots} 个分钟点，末点 ${last}，收盘 ${md.close}，昨收 ${md.preClose}${md.preCloseNote ? `（${md.preCloseNote}）` : ''}，来源 ${md.source}，第 ${md.attempts ?? '—'} 台主站${md.cached ? '（缓存）' : ''}，${Date.now() - t0}ms` : `不可用：${md?.reason ?? '接口没返回'}` }
      }
      if (await histOpenCard(h, '.us-chart', date, `${label} ${code}`, usVerify)) {
        await h.page.waitForTimeout(800)
        await h.shot(`x21-us-${code}-${date}`)
        await h.page.keyboard.press('Escape')
        await h.page.waitForTimeout(300)
      }
    }
  },
})

// v8-G5：Y9 判断上涨是谁推的（方案 v8 4.9、5.1）。UX_SCENARIOS=Y9，只读。
// 对每个永续交易所：接口里有主动买卖比 / 大户持仓多空比序列时，合约指标面板里对应一块出现、最新值和时间与接口一致；
// 序列为空（交易所不提供或超过 6 小时没更新）时那一块不出现；新块里没有“—”“暂无数据”占位；
// 过热或冰点亮着时理由里带这两个数。30 天回放差异为 0 由 Go 测试 TestFlowReasonsReplay30DaysNoTriggerDiff 覆盖。
SCENARIOS.push({
  id: 'Y9', suite: 'v8',
  dims: ['A', 'B', 'D'],
  title: '判断上涨是谁推的',
  phase: 'any',
  pass: '合约指标里多出主动买卖比、大户持仓多空比两块，带最新值和时间；某个交易所没有其中一项时那一块不出现；新块里没有占位符；过热或冰点亮着时理由里有这两个数',
  async run(h) {
    const crypto = await h.apiJSON('/api/crypto')
    const perpVenues = crypto?.perpVenues ?? []
    const symbol = (crypto?.perpSymbols ?? [])[0]
    if (!crypto?.perpEnabled || !symbol || !perpVenues.length) { h.record('not-observed', '合约指标', '永续没开启或没有永续品种'); return }
    await h.goto(`#/markets/crypto?symbol=${encodeURIComponent(symbol)}`)
    const tab = h.page.locator('button[role="tab"]', { hasText: '合约指标' }).first()
    if (await tab.count().catch(() => 0)) await h.click(tab, '点“合约指标”')
    const panel = await h.find(['[data-ux-block="crypto-perp-panel"]'], { timeout: 15000 })
    if (!panel) { h.record('fail', '合约指标面板', '没有出现'); return }
    const fmtTime = (ms) => {
      const p = Object.fromEntries(new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Shanghai', hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }).formatToParts(new Date(ms)).map((x) => [x.type, x.value]))
      return `${p.month}-${p.day} ${p.hour}:${p.minute}`
    }
    for (const venue of perpVenues) {
      const name = venue === 'okx' ? 'OKX' : '币安'
      const btn = h.page.locator('[data-ux-block="crypto-perp-panel"] [aria-label="合约交易所"] button', { hasText: name }).first()
      if (await btn.count().catch(() => 0)) await h.click(btn, `切到 ${name}`)
      await h.page.waitForTimeout(2500)
      const d = await h.apiJSON(`/api/crypto/perp/${encodeURIComponent(symbol)}/derivatives?venue=${venue}&days=7`)
      for (const [key, block, label] of [['taker', 'crypto-perp-taker', '主动买卖比'], ['topPosition', 'crypto-perp-top-position', '大户持仓多空比']]) {
        const series = d?.[key] ?? []
        const el = h.page.locator(`[data-ux-block="${block}"]`).first()
        const shown = (await el.count().catch(() => 0)) > 0
        if (!series.length) { h.record(shown ? 'fail' : 'pass', `${name} 没有${label}时这一块不出现`, shown ? '出现了' : '没出现'); continue }
        if (!shown) { h.record('fail', `${name} ${label}`, `接口有 ${series.length} 个点，页面没有这一块`); continue }
        const last = series[series.length - 1]
        const text = (await el.innerText().catch(() => '')).replace(/\s+/g, ' ')
        const want = `最新 ${last.ratio.toFixed(2)}`
        const ok = text.includes(want) && text.includes(`截至 ${fmtTime(last.t)}`)
        h.record(ok ? 'pass' : 'fail', `${name} ${label}的最新值和时间与接口一致`, `「${text.slice(0, 120)}」，接口 ${last.ratio} @ ${fmtTime(last.t)}`)
        if (key === 'taker') {
          const r = Math.round(last.ratio * 100)
          const side = r > 100 ? '主动买入占优' : r < 100 ? '主动卖出占优' : ''
          h.record(!side || text.includes(side) ? 'pass' : 'fail', `${name} 主动买卖比写明占优方向`, side || '比值为 1.00，不写')
        }
        h.record(/—|暂无数据/.test(text) ? 'fail' : 'pass', `${name} ${label}没有占位符`, /—|暂无数据/.test(text) ? `「${text.slice(0, 80)}」` : '无')
        h.record((await el.getAttribute('data-asof').catch(() => '')) === String(last.t) ? 'pass' : 'fail', `${name} ${label} data-asof`, String(last.t))
      }
      const fired = (d?.signals ?? []).filter((s) => s.status === 'triggered')
      if (!fired.length) h.record('not-observed', `${name} 过热或冰点理由里有这两个数`, '现在没有亮着的信号')
      else for (const s of fired) {
        const need = [d.taker?.length ? '主动买卖比 ' : '', d.topPosition?.length ? '大户持仓多空比 ' : ''].filter(Boolean)
        const ok = need.every((w) => s.reasons.some((r) => r.startsWith(w)))
        h.record(ok ? 'pass' : 'fail', `${name} ${s.kind === 'overheat' ? '杠杆过热' : '冰点'}理由里有两个比值`, s.reasons.join('；'))
      }
      await h.shotThemes(`y9-${venue}`, { locator: h.page.locator('[data-ux-block="crypto-perp-panel"]').first() })
    }
  },
})

// ---- v8-G4：Y8 夜里靠推送盯美股（方案 v8 第 5.1 节；美股常规时段在北京时间夜里，触发与推送部分留给 G7 夜间验） ----
SCENARIOS.push({
  id: 'Y8', suite: 'v8',
  dims: ['A', 'B', 'D'],
  title: '夜里靠推送盯美股',
  phase: 'any',
  pass: '美股页报价头点“设告警”，点 −5%，保存，不超过 3 次点击；弹窗只有价格、涨跌幅两种指标并常驻“仅美股常规时段监控”；规则表写着“名称 代码”和“仅常规时段”；插件停掉时规则显示“已暂停”。常规时段内触发：推送里有美东和北京两个时间，点进美股页',
  async run(h) {
    const code = (process.env.UX_Y8_CODE || 'AAPL').toUpperCase()
    const status = await h.apiJSON('/api/us/status')
    if (!status?.installed) { h.record('info', '美股插件', '没装或已停用：美股页没有“设告警”按钮（插件运行后再验）'); return }
    await h.goto(`#/us?code=${encodeURIComponent(code)}`)
    const head = await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
    if (!head) { h.record('fail', '美股报价头', '没有找到美股报价头'); return }
    const buttons = await h.page.locator('[data-ux-block="us-quote"] .us-qhead-act button').count()
    h.record(buttons <= 3 ? 'pass' : 'fail', '报价头常驻按钮最多 +1', `${buttons} 个（改动前 2 个：加自选、交易规则）`)
    const btn = h.page.locator('[data-ux-block="us-quote"] [data-ux-block="price-alert"] button').first()
    if (!(await btn.count())) { h.record('fail', '报价头有“设告警”', '没有找到（挂载行在 G2 合入后加）'); return }
    const startClicks = h.clicks
    await h.click(btn, '点“设告警”')
    const dialog = h.page.locator('dialog[open]').first()
    await dialog.locator('[data-alert-part="us-session"]').first().waitFor({ timeout: 8000 }).catch(() => {})
    const form = await dialog.evaluate((root) => ({
      quote: root.querySelector('[data-alert-part="quote"]')?.textContent?.trim() ?? '',
      session: root.querySelector('[data-alert-part="us-session"]')?.textContent?.trim() ?? '',
      metrics: [...root.querySelectorAll('select')].flatMap((s) => [...s.options].map((o) => o.textContent.trim())).filter((t) => /价格|涨跌|RSI|PE/.test(t)),
      presets: [...root.querySelectorAll('[data-alert-part="presets"] button')].map((b) => b.textContent.trim()),
    })).catch(() => null)
    if (!form) { h.record('fail', '设告警弹窗', '弹窗没有打开'); return }
    h.record(/仅美股常规时段监控（北京 22:30–05:00，夏令时 21:30–04:00）/.test(form.session) ? 'pass' : 'fail', '常驻“仅美股常规时段监控”', form.session || '没有这一句')
    h.record(form.metrics.join('、') === '价格、涨跌幅 (%)' ? 'pass' : 'fail', '美股只有价格、涨跌幅', form.metrics.join('、'))
    h.record(form.quote ? 'pass' : 'fail', '弹窗顶部有现价', form.quote || '没有现价')
    await h.shot('y8-dialog', { locator: dialog })
    const preset = dialog.locator('[data-alert-part="presets"] button', { hasText: '−5%' }).first()
    if (!(await preset.count())) { h.record('fail', '−5% 预设', `预设：${form.presets.join(' ') || '无（没取到现价）'}`); return }
    await h.click(preset, '点 −5%')
    if (!h.allowWrite) {
      h.record('not-observed', '保存后规则表写“名称 代码”和“仅常规时段”', '只读模式不保存（UX_ALLOW_WRITE=1 时在临时容器里保存）')
      h.record(h.clicks - startClicks + 1 <= 3 ? 'pass' : 'fail', '设告警 → −5% → 保存不超过 3 次点击', `${h.clicks - startClicks + 1} 次`)
      return
    }
    await h.click(dialog.locator('button[type="submit"]').first(), '点“保存告警”')
    h.record(h.clicks - startClicks <= 3 ? 'pass' : 'fail', '设告警 → −5% → 保存不超过 3 次点击', `${h.clicks - startClicks} 次`)
    await h.page.waitForTimeout(1200)
    const rules = (await h.apiJSON('/api/alerts')) ?? []
    const rule = rules.find((r) => r.kind === 'us' && r.code === code)
    h.record(rule && rule.op === 'lte' && rule.metric === 'price' ? 'pass' : 'fail', '规则已保存（下穿或达到）', rule ? `${rule.name} ${rule.code} 价格 ≤ ${rule.threshold}` : '没有找到这条规则')
    const watch = await h.apiJSON('/api/alerts/us-watch')
    const item = watch?.items?.[code]
    h.record(item ? 'pass' : 'fail', '监控状态', item ? `${item.state}：${item.message}` : '没有状态')
    h.record('not-observed', '常规时段内触发：推送里有美东和北京两个时间，点进美股页', '美股常规时段在北京时间夜里（冬令时 22:30–05:00），由 G7 夜间在主实例看；注入时钟的测试见 internal/job/alerts_us_test.go')
  },
})

// ---- v8-G2：Y1 美股估值、Y2 美股概况、Y3 加密概况与笔记（方案 5.1），以及 Y11 里本包那部分（新增块没有占位符）。UX_SCENARIOS=Y1,Y2,Y3。
// 默认只读；Y3 的“新建一条笔记”只在 UX_ALLOW_WRITE=1（临时评审容器）时做。停掉插件后估值整条消失这一步由 Go 测试覆盖，这里记“未观察”。

/** 美股报价头 .us-stats 的几格 → { 标签: 值 }。 */
async function g2USStats(h) {
  return h.page.evaluate(() => Object.fromEntries(Array.from(document.querySelectorAll('[data-ux-block="us-watch"] .us-stats > div'))
    .map((d) => [d.querySelector('dt')?.textContent?.trim() ?? '', d.querySelector('dd')?.textContent?.trim() ?? ''])))
}

/** 点下方面板里的某个页签（美股“美股资料”、加密“资料”）；没有时返回 false。 */
async function g2Tab(h, list, label) {
  const tab = h.page.locator(`[role="tablist"][aria-label="${list}"] [role="tab"]`, { hasText: label }).first()
  if (!(await tab.count().catch(() => 0))) return false
  await h.click(tab, `点“${label}”`)
  await h.page.waitForTimeout(800)
  return true
}

/** 概况块：可见文字、data-asof 与值格子（涨跌幅、区间、回撤）。 */
async function g2Overview(h) {
  const block = await h.find(['[data-ux-block="overview"]'], { timeout: 15000 })
  if (!block) return null
  return block.evaluate((root) => ({
    text: root.innerText.replace(/\s+/g, ' '),
    asof: root.getAttribute('data-asof') ?? '',
    cells: Array.from(root.querySelectorAll('[data-cell] b')).map((b) => ({ where: 'overview', text: b.textContent.trim() })),
    labels: Array.from(root.querySelectorAll('[data-cell^="chg"]')).map((c) => c.innerText.replace(/\s+/g, ' ').trim()),
  }))
}

async function g2Checks(h, cells, blocks, what) {
  const { findAsOfWithoutDate, findPlaceholderCells } = await import('./checks.mjs')
  const bad = findPlaceholderCells(cells)
  h.record(bad.length === 0 ? 'pass' : 'fail', `${what}：新增块里没有“—”、0 和空格子（Y11）`, bad.length ? bad.map((b) => `${b.where}「${b.text}」`).join('、') : `${cells.length} 格都有值`)
  const noDate = findAsOfWithoutDate(blocks)
  h.record(noDate.length === 0 ? 'pass' : 'fail', `${what}：带 data-asof 的块写着日期`, noDate.length ? noDate.map((b) => `${b.where} ${b.asof}`).join('、') : `${blocks.length} 块`)
}

/** 用日 K 接口的收盘价独立算近 N 根涨跌（只取不晚于 asOf 的），和概况接口对一遍。 */
function g2ChangeFromDaily(daily, asOf, n) {
  const closes = (daily?.dates ?? []).map((d, i) => [d, daily.close[i]]).filter(([d]) => d <= asOf).map(([, c]) => c)
  if (closes.length <= n) return null
  return (closes[closes.length - 1] / closes[closes.length - 1 - n] - 1) * 100
}

SCENARIOS.push({
  id: 'Y1', suite: 'v8',
  dims: ['A', 'D', 'G'],
  title: '看一只美股贵不贵',
  phase: 'any',
  pass: 'AAPL 报价头有市值、PE(TTM)、PB、股息率，数值和估值接口一致，股息率没有被多乘 100；QQQ 只显示拿得到的项；SPX（指数）没有这一条；全程没有“—”和 0。停掉插件后这一条消失（Go 测试覆盖）',
  async run(h) {
    const st = await h.apiJSON('/api/us/status')
    if (!st?.installed) { h.record('not-observed', '美股估值', '没装美股插件：估值整条本来就不出现'); return }
    const cells = []
    for (const code of ['AAPL', 'QQQ', 'SPX']) {
      await h.goto(`#/us?code=${code}`)
      await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
      await h.page.waitForTimeout(2500) // 估值停留 500 毫秒才问，插件可能排在报价后面
      const v = await h.apiJSON(`/api/securities/us/${code}/valuation`)
      const stats = await g2USStats(h)
      const shown = ['市值', 'PE(TTM)', 'PB', '股息率'].filter((k) => k in stats)
      for (const k of shown) cells.push({ where: `${code} ${k}`, text: stats[k] })
      if (!v?.available) {
        h.record(shown.length === 0 ? 'pass' : 'fail', `${code} 没有估值时整条不出现`, shown.length ? `页面上有 ${shown.join('、')}` : '没有')
        continue
      }
      const want = [v.marketCap > 0 && '市值', (v.peTtm > 0 || v.loss) && 'PE(TTM)', v.pb > 0 && 'PB', v.dividendYieldPct > 0 && '股息率'].filter(Boolean)
      h.record(want.join('、') === shown.join('、') ? 'pass' : 'fail', `${code} 显示的是接口拿得到的项`, `页面 ${shown.map((k) => `${k} ${stats[k]}`).join(' · ') || '（无）'}；接口 ${want.join('、') || '（无）'}`)
      if (v.dividendYieldPct > 0) h.record(stats['股息率'] === `${v.dividendYieldPct.toFixed(2)}%` ? 'pass' : 'fail', `${code} 股息率没有被多乘 100`, `页面「${stats['股息率']}」，接口 ${v.dividendYieldPct}`)
      if (v.peTtm > 0) h.record(Math.abs(Number(stats['PE(TTM)']?.replace(/,/g, '')) - v.peTtm) < 0.06 ? 'pass' : 'fail', `${code} PE(TTM) 和接口一致`, `页面「${stats['PE(TTM)']}」，接口 ${v.peTtm}`)
      if (code === 'AAPL') await h.shotThemes('y1-aapl-valuation')
    }
    await g2Checks(h, cells, [], '美股报价头')
    h.record('not-observed', '停掉插件后这一条消失、报价头其余部分不动', 'Go 测试 TestSecurityUSValuation / TestUSMarketValuationCacheAndStale 覆盖；浏览器里不停主实例的插件')
  },
})

SCENARIOS.push({
  id: 'Y2', suite: 'v8',
  dims: ['A', 'D', 'G'],
  title: '看一只美股在一年里的位置',
  phase: 'any',
  pass: '“概况”里近 5、20、60 日和近 1 年涨跌和日线接口算出来的一致；52 周高低的日期对；写着“截至美东 mm-dd 收盘”。本地日线不满一年的：近 1 年那几样不显示，底部写“本地日线从 mm-dd 起，不足 1 年”',
  async run(h) {
    const st = await h.apiJSON('/api/us/status')
    if (!st?.installed) { h.record('not-observed', '美股概况', '没装美股插件'); return }
    const code = process.env.UX_Y2_CODE || 'AAPL'
    await h.goto(`#/us?code=${code}`)
    await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
    const tabs = await h.page.locator('[role="tablist"][aria-label="美股资料"] [role="tab"]').allInnerTexts().catch(() => [])
    h.record(tabs[0]?.trim() === '概况' && tabs.length <= 5 ? 'pass' : 'fail', '下方标签：概况在第一个，最多 5 个', tabs.map((t) => t.trim()).join(' / '))
    if (!(await g2Tab(h, '美股资料', '概况'))) { h.record('fail', '概况标签', '没有“概况”标签'); return }
    const ov = await g2Overview(h)
    const api = await h.apiJSON(`/api/securities/us/${code}/overview`)
    const daily = await h.apiJSON(`/api/securities/us/${code}/daily`)
    if (!ov || !api) { h.record('fail', '概况块', '没读到概况'); return }
    for (const [n, key] of [[5, 'chg5'], [20, 'chg20'], [60, 'chg60']]) {
      const mine = g2ChangeFromDaily(daily, api.asOf, n)
      h.record(mine == null ? (api[key] == null ? 'pass' : 'fail') : Math.abs(mine - api[key]) < 0.01 ? 'pass' : 'fail',
        `近 ${n} 日和日线接口一致`, `概况 ${api[key]?.toFixed?.(2) ?? 'null'}%，日线算 ${mine?.toFixed(2) ?? '算不出'}%`)
    }
    h.record(new RegExp(`截至美东 ${api.asOf.slice(5)} 收盘`).test(ov.text) ? 'pass' : 'fail', '写着“截至美东 mm-dd 收盘”', ov.text.slice(0, 160))
    if (api.chg1y != null) {
      const inYear = (daily.dates ?? []).map((d, i) => [d, daily.high[i] || daily.close[i]]).filter(([d]) => d >= api.yearFrom && d <= api.asOf)
      const top = inYear.reduce((m, x) => (x[1] > m[1] ? x : m), ['', -Infinity])
      h.record(top[0] === api.high52Date ? 'pass' : 'fail', '52 周最高的日期对（按最高价）', `概况 ${api.high52Date} ${api.high52}；日线 ${top[0]} ${top[1]}`)
    } else h.record(/本地日线从 \d{2}-\d{2} 起，不足 1 年/.test(ov.text) ? 'pass' : 'fail', '不满一年时写明', ov.text.slice(-60))
    await g2Checks(h, ov.cells, [{ where: 'overview', asof: ov.asof, text: ov.text }], '美股概况')
    await h.shotThemes('y2-us-overview', { locator: h.page.locator('[data-ux-block="overview"]').first() })
    await h.check('美股页（概况页签，含报价头估值）') // 首屏解释性小字、帮助条目覆盖等（方案 5.2）
  },
})

SCENARIOS.push({
  id: 'Y3', suite: 'v8',
  dims: ['A', 'B', 'D', 'G'],
  title: '看一个币的位置并记笔记',
  phase: 'any',
  pass: 'BTCUSDT“概况”有四个涨跌幅、区间位置、最大回撤，写着“截至 UTC mm-dd”；近 1 年的起点是 365 天前那根。“笔记”里新建一条，笔记页“证券”分类里能看到，点链接回到加密页并选中 BTCUSDT；切到另一个交易所，笔记还在',
  async run(h) {
    const crypto = await h.apiJSON('/api/crypto')
    if (!crypto?.configured) { h.record('not-observed', '加密概况', '加密行情没开启'); return }
    const sym = (crypto.symbols ?? []).includes('BTCUSDT') ? 'BTCUSDT' : crypto.symbols?.[0]
    await h.goto(`#/markets/crypto?symbol=${sym}`)
    await h.find(['[data-ux-block="crypto-quote"]'], { timeout: 15000 })
    const tabs = await h.page.locator('[role="tablist"][aria-label="资料"] [role="tab"]').allInnerTexts().catch(() => [])
    h.record(tabs[0]?.trim() === '概况' && tabs.length <= 4 ? 'pass' : 'fail', '下方标签：概况在第一个，最多 4 个', tabs.map((t) => t.trim()).join(' / '))
    if (!(await g2Tab(h, '资料', '概况'))) { h.record('fail', '概况标签', '没有“概况”标签'); return }
    const ov = await g2Overview(h)
    const api = await h.apiJSON(`/api/crypto/overview?symbol=${sym}&venue=auto&market=spot`)
    if (!ov || !api) { h.record('fail', '概况块', '没读到概况'); return }
    h.record(ov.labels.length === 4 && /最大回撤/.test(ov.text) && /52 周/.test(ov.text) ? 'pass' : 'fail', '四个涨跌幅、区间位置、最大回撤', ov.labels.join(' · '))
    h.record(new RegExp(`截至 UTC ${api.asOf.slice(5)}`).test(ov.text) ? 'pass' : 'fail', '写着“截至 UTC mm-dd”', ov.text.slice(0, 160))
    if (api.yearFrom) {
      const days = (Date.parse(api.asOf) - Date.parse(api.yearFrom)) / 86400_000
      h.record(days === 365 ? 'pass' : 'fail', '近 1 年的起点是 365 天前那根（不是 250 根前）', `${api.yearFrom} → ${api.asOf}，${days} 天`)
    } else h.record('not-observed', '近 1 年的起点', `本地日线不足 1 年：${api.note ?? ''}`)
    await g2Checks(h, ov.cells, [{ where: 'overview', asof: ov.asof, text: ov.text }], '加密概况')
    await h.shotThemes('y3-crypto-overview', { locator: h.page.locator('[data-ux-block="overview"]').first() })
    await h.check('加密页（概况页签）')
    if (!(await g2Tab(h, '资料', '笔记'))) { h.record('fail', '笔记标签', '没有“笔记”标签'); return }
    if (!h.allowWrite) { h.record('not-observed', '新建笔记、笔记页能看到、换交易所还在', '只读模式不写（UX_ALLOW_WRITE=1 时在临时容器里做）'); return }
    const title = `Y3 ${sym} 止损放 52 周低点下方`
    const start = h.page.locator('main button', { hasText: /写第一条笔记|记一条/ }).first()
    await h.click(start, '点“写笔记”')
    await h.page.locator('input[placeholder^="标题"]').first().fill(title)
    await h.click(h.page.locator('main button.btn-primary', { hasText: '保存' }).first(), '保存笔记')
    await h.page.waitForTimeout(1200)
    const notes = await h.apiJSON(`/api/notes?target=${encodeURIComponent(`crypto:${sym}`)}`)
    const saved = (notes ?? []).find?.((n) => n.title === title) ?? (notes?.items ?? []).find((n) => n.title === title)
    h.record(saved ? 'pass' : 'fail', '笔记绑定 crypto:<交易对>（不带交易所）', saved ? `#${saved.id} ${saved.target}` : '接口里没找到')
    await h.shot('y3-crypto-note')
    const other = (crypto.venues ?? []).find((v) => v !== (new URLSearchParams(h.page.url().split('?')[1] ?? '').get('venue') ?? ''))
    if (other) {
      await h.goto(`#/markets/crypto?symbol=${sym}&venue=${other}`)
      await h.find(['[data-ux-block="crypto-quote"]'], { timeout: 15000 })
      await g2Tab(h, '资料', '笔记')
      h.record(await h.page.locator('main', { hasText: title }).count() ? 'pass' : 'fail', '切到另一个交易所，笔记还在', other)
    }
    await h.goto('#/research/notes')
    await h.page.waitForTimeout(1500)
    const cat = h.page.locator('button, [role="tab"]', { hasText: /^证券/ }).first()
    if (await cat.count().catch(() => 0)) await h.click(cat, '点“证券”分类')
    const link = h.page.locator('a', { hasText: `加密 ${sym.replace(/(USDT|USDC|USD|BTC|ETH)$/, '/$1')}` }).first()
    if (!(await link.count().catch(() => 0))) { h.record('fail', '笔记页“证券”里能看到并有链接', '没找到“加密 …”链接'); return }
    await h.shot('y3-notes-page')
    await h.click(link, '点笔记的链接')
    await h.page.waitForTimeout(1500)
    h.record(/markets\/crypto/.test(h.page.url()) && new URLSearchParams(h.page.url().split('?')[1] ?? '').get('symbol') === sym ? 'pass' : 'fail', '点链接回到加密页并选中这个交易对', h.page.url().replace(/^.*#/, '#'))
  },
})

// v7：看盘 K 线鼠标停住不动时图表上下跳、闪烁（主人录屏反馈）。UX_SCENARIOS=X20，只读。
// 起因是图例随悬停折行把图表推矮、价格轴随成交量标签变宽，分隔条与时间轴在静止的鼠标下面来回移动。
// 完整一轮：A 股日 K 开 BOLL（图例最长），三种宽度逐点停 2 秒加横扫，再按 40px 一档扫窗口宽度；其余图（周期、副图、美股、加密）各停两处加横扫。
const HOVER_WIDTHS = [1726, 1440, 1280]
const TECH_KEY = 'mt.klineIndicators'
const chartTab = (label) => [`main .seg button:text-is("${label}")`]

SCENARIOS.push({
  id: 'X20', suite: 'v7',
  dims: ['A', 'E', 'G'],
  title: '鼠标停在 K 线图的分隔条、时间轴交界处不动，图表不跳不闪',
  phase: 'any',
  pass: '1726、1440、1280 三种宽度：鼠标停在主图、分隔条上下、副图、时间轴交界、图表底边，图表高度、图例高度、价格轴宽度和没悬停时一样，2 秒内悬停状态不翻转；浮窗、图例、十字线每一帧都是同一根。分时、五日、分钟、周月 K，MACD / RSI / KDJ，美股、加密同样',
  async run(h) {
    const tech = async (value) => {
      await h.page.evaluate(([k, v]) => localStorage.setItem(k, JSON.stringify(v)), [TECH_KEY, value])
      await h.page.reload({ waitUntil: 'domcontentloaded' })
      await h.settle()
    }
    const ready = async () => {
      await h.page.locator('main .tv-lightweight-charts').first().waitFor({ state: 'visible', timeout: 15000 }).catch(() => {})
      await h.page.waitForTimeout(600)
      await h.page.evaluate(installHoverSampler, 'main')
      return h.page.evaluate(chartGeometry, 'main')
    }
    const openTab = async (label) => {
      const tab = await h.find(chartTab(label), { timeout: 5000 })
      if (tab) await h.click(tab, `切到“${label}”`)
      return !!tab
    }
    /** full：全部采样点各 2 秒；否则只停副图与时间轴交界。 */
    const probe = async (label, full = false) => {
      const geo = await ready()
      if (!geo) return h.record('not-observed', label, '没有图表（没有数据或模块未启用）')
      const points = hoverPoints(geo)
      const picked = full ? points : points.filter((p) => ['分隔条上方 8px', '时间轴上方 4px'].includes(p.name))
      const results = await sampleHoverPoints(h.page, picked, full ? 2000 : 800)
      const sweep = await sweepHover(h.page, geo, full ? 24 : 12)
      const bad = [...results.filter((r) => r.problems.length).map((r) => `${r.point}：${r.problems.join('，')}`), ...(sweep.problems.length ? [`横扫：${sweep.problems.join('，')}`] : [])]
      const one = (xs) => xs.join(' / ')
      h.record(bad.length ? 'fail' : 'pass', label, bad.length ? bad.join('；')
        : `${results.length} 处加横扫：图高 ${one(sweep.full.heights)}px，图例 ${one(sweep.full.legendHeights)}px，右轴 ${one(sweep.full.axes)}px${sweep.full.leftAxes[0] ? `，左轴 ${one(sweep.full.leftAxes)}px` : ''}，翻转 0 次`)
    }
    try {
      await h.goto(`#/watch?kind=stock&code=${h.code}`)
      await tech({ boll: true })
      if (!(await openTab('日K'))) return h.record('not-observed', '日 K', '没有找到“日K”周期按钮')
      for (const width of HOVER_WIDTHS) {
        await h.page.setViewportSize({ width, height: h.viewport.height })
        await h.page.waitForTimeout(500)
        await probe(`A 股日 K（BOLL、成交量）${width} 宽`, true)
        const geo = await h.page.evaluate(chartGeometry, 'main')
        const at = hoverPoints(geo).find((p) => p.name === '副图中部')
        if (at) { await h.page.mouse.move(at.x, at.y); await h.page.waitForTimeout(200); await h.shot(`day-${width}`) }
      }
      const widths = Array.from({ length: 14 }, (_, i) => 1240 + i * 40)
      const boll = await sweepWidths(h.page, 'main', widths, h.viewport.height)
      h.record(boll.length ? 'fail' : 'pass', 'A 股日 K（BOLL）1240–1760 每隔 40 宽，悬停前后几何不变', boll.join('；'))
      await h.page.setViewportSize({ width: 1280, height: h.viewport.height })
      await tech({})
      await openTab('日K')
      await probe('A 股日 K（默认均线）1280 宽', true)
      await tech({ boll: true })
      for (const label of ['分时', '五日', '5分', '周K', '月K']) {
        if (await openTab(label)) await probe(`A 股${label}`)
        else h.record('not-observed', `A 股${label}`, '没有这个周期按钮')
      }
      await openTab('日K')
      for (const label of ['MACD', 'RSI', 'KDJ']) if (await openTab(label)) await probe(`A 股日 K（${label}）`)
      await h.goto('#/us?code=AAPL')
      await tech({ boll: true })
      for (const label of ['日 K', '5 分（五日）', '分时（1 分）']) if (await openTab(label)) await probe(`美股${label}`)
      await h.goto('#/crypto')
      await probe('加密')
    } finally {
      await h.page.evaluate((k) => localStorage.removeItem(k), TECH_KEY).catch(() => {})
      await h.page.setViewportSize(h.viewport)
    }
  },
})

// v7：打开看盘页 1–2 秒后图表被晚到的报价统计行、概念标签、工具条往下推。UX_SCENARIOS=X22，只读。
// 切换标的分两种：同品种切换图表一点不动；换品种时字段本来就不同，只允许在切换那一下动一次，之后不动。
const SHIFT_CASES = [
  { name: '个股', open: '#/watch?kind=stock&code=002472', to: '#/watch?kind=stock&code=600519' },
  { name: 'ETF', open: '#/watch?kind=fund&code=510300', to: '#/watch?kind=fund&code=159915' },
  { name: '指数', open: '#/watch?kind=index&code=000300', to: '#/watch?kind=index&code=000001' },
  { name: '个股到指数', open: '#/watch?kind=stock&code=002472', to: '#/watch?kind=index&code=000300', cross: true },
  { name: '美股', open: '#/us?code=AAPL', to: '#/us?code=MSFT' },
  { name: '美股 ETF', open: '#/us?code=QQQ', to: '#/us?code=SPY' },
  { name: '美股指数到个股', open: '#/us?code=SPX', to: '#/us?code=AAPL', cross: true },
  { name: '加密', open: '#/crypto' },
]

SCENARIOS.push({
  id: 'X22', suite: 'v7',
  dims: ['A', 'E', 'G'],
  title: '打开看盘页、换标的，图表不被晚到的内容往下推',
  phase: 'any',
  pass: '1726、1440、1280 三种宽度，A 股个股、ETF、指数、美股、加密：从报价头出现起图表区的上边和左右都不动；同品种切换不动，换品种只在切换那一下动一次。等行情时统计行只有字段名，没有 0 和“—”',
  async run(h) {
    await h.page.addInitScript(installShiftLog)
    const read = () => h.page.evaluate(() => window.__uxShift.read()).then(summarizeShift)
    try {
      for (const width of HOVER_WIDTHS) {
        await h.page.setViewportSize({ width, height: h.viewport.height })
        for (const c of SHIFT_CASES) {
          await h.page.goto('about:blank') // 每次都是真正的重新打开，不是站内跳转
          await h.goto(c.open)
          await h.page.locator('main canvas').first().waitFor({ state: 'visible', timeout: 20000 }).catch(() => {})
          await h.page.waitForTimeout(2500)
          const opened = await read()
          const text = (s) => `上边移动 ${s.range}px、横向 ${s.sideRange}px、共 ${s.moves} 次${s.changed.length ? `（${s.changed.join('；')}）` : ''}，布局位移 ${s.cls}`
          h.record(!opened.frames ? 'not-observed' : opened.moves ? 'fail' : 'pass', `${width} 宽 打开${c.name}`, opened.frames ? text(opened) : '没有图表区')
          if (!c.to || !opened.frames) continue
          await h.page.evaluate((to) => { window.__uxShift.reset(); location.hash = to }, c.to)
          await h.page.waitForTimeout(4500)
          const switched = await read()
          h.record(switched.moves > (c.cross ? 1 : 0) ? 'fail' : 'pass', `${width} 宽 ${c.cross ? c.name : `${c.name}换一只`}`, text(switched))
        }
        await h.shot(`w${width}`)
      }
    } finally {
      await h.page.setViewportSize(h.viewport)
    }
  },
})

// ---- v8-G3a：Y5 财报前决定要不要减仓（方案 v8 第 5.1 节；“取不到”一支由假插件 -32003 的 Go 测试覆盖，浏览器里设 UX_Y5_FAILED=1 时再验） ----
SCENARIOS.push({
  id: 'Y5', suite: 'v8',
  dims: ['A', 'B', 'C', 'D'],
  title: '财报前决定要不要减仓',
  phase: 'any',
  pass: '一只 14 天内有财报的自选美股：报价头有“N 天后财报”，预估的标“预估”，悬停有美东日期和北京时间；风险地图在 7 天内有那一行提示；事件日历里有它（日期列写美东日期），可点进美股页。QQQ、SPX 没有。插件对 events.upcoming 回 -32003 时报价头写“财报日暂时取不到”和上次取到的日期，不是空白',
  async run(h) {
    const status = await h.apiJSON('/api/us/status')
    if (!status?.installed) { h.record('info', '美股插件', '没装或已停用：财报日整块不出现（本来就没有）'); return }
    const watch = (await h.apiJSON('/api/us/watch'))?.items ?? []
    let code = (process.env.UX_Y5_CODE || '').toUpperCase()
    let view = null
    for (const it of code ? [{ code }] : watch) {
      const v = await h.apiJSON(`/api/us/earnings/${encodeURIComponent(it.code)}`)
      if (v?.badge) { code = it.code; view = v; break }
    }
    if (!view) { h.record('not-observed', '14 天内有财报的自选美股', `自选 ${watch.length} 只里没有 14 天内的财报（或插件还是 0.1.1），设 UX_Y5_CODE 指定一只`); return }
    await h.goto(`#/us?code=${encodeURIComponent(code)}`)
    const badge = await h.find(['[data-ux-block="us-quote"] [data-flag^="us-earnings"]'], { timeout: 15000 })
    if (!badge) { h.record('fail', '报价头财报标签', `接口有“${view.badge}”，页面没有（挂载行在 G2 合入后加）`); return }
    const text = (await badge.textContent())?.trim() ?? ''
    if (view.failed) {
      h.record(/财报日暂时取不到/.test(text) ? 'pass' : 'fail', '取不到时写一行，不是空白', text)
    } else {
      h.record(/天后财报|今天.*财报|预估区间内/.test(text) ? 'pass' : 'fail', '报价头“N 天后财报”', text)
      const est = view.next?.estimated
      h.record((est === true ? /预估/.test(text) : est === null ? /待确认/.test(text) : !/预估|待确认/.test(text)) ? 'pass' : 'fail', '预估的标“预估”', `${text}（estimated=${est}）`)
      h.record(/美东/.test(view.tip ?? '') && (view.next?.timing ? /北京/.test(view.tip ?? '') : true) ? 'pass' : 'fail', '悬停有美东日期和北京时间', view.tip ?? '')
    }
    await badge.hover().catch(() => {})
    await h.shot('y5-badge', { locator: h.page.locator('[data-ux-block="us-quote"]').first() })
    if ((view.next?.daysUntil ?? 99) <= 7) {
      const tab = h.page.locator('.us-btabs [role="tab"]', { hasText: 'K 线读盘' }).first()
      if (await tab.count()) await h.click(tab, '切到 K 线读盘')
      const note = await h.find(['[data-ux-block="us-earnings-risk"]'], { timeout: 15000 })
      h.record(note ? 'pass' : 'fail', '风险地图 7 天内有提示', note ? ((await note.textContent()) ?? '').trim() : '没有提示')
      if (note) await h.shot('y5-risk', { locator: note })
    }
    for (const sym of ['QQQ', 'SPX']) {
      const v = await h.apiJSON(`/api/us/earnings/${sym}`)
      h.record(!v?.badge && !v?.riskNote ? 'pass' : 'fail', `${sym} 没有财报标签`, v?.badge || '无')
    }
    await h.goto('#/news?tab=calendar')
    await h.find(['[data-ux-block="calendar-events"]'], { timeout: 15000 })
    await h.page.evaluate(() => document.querySelectorAll('details.news-cal-week').forEach((d) => { d.open = true })) // 14 天内的财报可能落在后天那一周（默认收起）
    const row = await h.find([`[data-ux-block="calendar-events"] a[href*="us?code=${code}"]`], { timeout: 15000 })
    if (!row) { h.record('fail', '事件日历里有它', '没找到这只的财报行'); return }
    const cells = await row.evaluate((a) => [...(a.closest('tr')?.querySelectorAll('td') ?? [])].map((td) => td.textContent.trim()))
    h.record(/^美东 \d\d-\d\d( 至 \d\d-\d\d)?$/.test(cells[0] ?? '') ? 'pass' : 'fail', '日历日期列写美东日期', cells.join(' | '))
    await h.shot('y5-calendar', { locator: row.locator('xpath=ancestor::tr') })
    if (process.env.UX_Y5_FAILED !== '1') h.record('not-observed', '插件回 -32003 时写“财报日暂时取不到”', '见 internal/job/us_events_test.go 与 internal/web/us_earnings_test.go；临时容器换假插件后设 UX_Y5_FAILED=1 再验')
  },
})

// ---- v8-G3b：Y6 对照预期看财务、Y7 隔夜大涨大跌时找原因（方案 5.1），以及 Y11 里本包那部分（插件 0.1.1 时两个页签不出现、插件页有升级提示）。
// UX_SCENARIOS=Y6,Y7。只读；接口有数据而页面没有页签时记“未观察”。

/** 美股下方页签的文字（G2 起 tablist 的 aria-label 为“美股资料”）。 */
async function g3bUSTabs(h) {
  return (await h.page.locator('[role="tablist"][aria-label="美股资料"] [role="tab"]').allInnerTexts().catch(() => [])).map((t) => t.trim())
}

async function g3bOpenTab(h, label) {
  const tab = h.page.locator('[role="tablist"][aria-label="美股资料"] [role="tab"]', { hasText: label }).first()
  if (!(await tab.count().catch(() => 0))) return false
  await h.click(tab, `点“${label}”`)
  await h.page.waitForTimeout(600)
  return true
}

/** 新增块里的占位符格子：“—”、“-”、0（空白格是“这一期没有这一项”，只计数，不算占位符）。 */
function g3bPlaceholders(cells) {
  return cells.filter((c) => /^(—|-|–|0|0\.0+|0(\.0+)?%|\$0(\.0+)?)$/.test(c.text.trim()))
}

/**
 * 插件没有 v8 能力时的下方页签：没有“资讯”；“财务”只在库里留着以前取到的数据时出现，并写明“上次取到”（v8 G7 P2-4）。
 * 页面要先停在 #/us?code=<code>。
 */
async function g7OldPluginTabs(h, code) {
  const tabs = await g3bUSTabs(h)
  const fin = await h.apiJSON(`/api/securities/us/${code}/financials`)
  h.record(!tabs.includes('资讯') && tabs.includes('财务') === !!fin?.available ? 'pass' : 'fail', '插件没有 v8 能力：没有“资讯”；没有旧数据时也没有“财务”', `${tabs.join(' / ')}；库里${fin?.available ? '有' : '没有'}以前的财务数据`)
  if (!fin?.available || !(await g3bOpenTab(h, '财务'))) return
  const notes = await h.page.locator('[data-ux-block="us-financials"] [data-cell="fin-state"], [data-ux-block="us-financials"] [data-cell="estimate-state"]').allInnerTexts()
  h.record(notes.length > 0 && notes.every((t) => /不再更新 · 上次取到：\d{2}-\d{2}/.test(t)) ? 'pass' : 'fail', '“财务”里的旧数据写明上次取到的日期', notes.join('；') || '没有写')
}

/** 插件 0.1.1（没声明 v8 能力）时：没有“资讯”页签、旧数据写明日期、插件页有一行升级提示（Y11 本包部分）。 */
async function g3bOldPlugin(h, code) {
  const plugins = await h.apiJSON('/api/plugins')
  const us = (plugins?.items ?? []).find((p) => p.kind === 'market_source' && p.name === 'us-market' && p.installed)
  const caps = us?.capabilities ?? []
  if (!us || caps.includes('news') || caps.includes('financials')) return false
  await h.goto(`#/us?code=${code}`)
  await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
  await h.page.waitForTimeout(2500)
  await g7OldPluginTabs(h, code)
  await h.goto('#/system/plugins')
  const hint = await h.find(['[data-ux-block="plugin-upgrade-hint"]'], { timeout: 10000 })
  const text = hint ? (await hint.innerText()).trim() : ''
  h.record(text === '升级到 0.2 可看财报日、资讯和季度财务' ? 'pass' : 'fail', '插件页有一行升级提示', text || '没有')
  if (hint) await h.shotThemes('y11-plugin-upgrade-hint', { locator: hint })
  return true
}

SCENARIOS.push({
  id: 'Y6', suite: 'v8',
  dims: ['A', 'D', 'G'],
  title: '对照预期看财务',
  phase: 'any',
  pass: 'AAPL“财务”标签第一行是一致预期（带来源和日期）；下面是近 4–8 个单季，2026-09-26 那期营收是 1144.77 亿美元而不是 4788.34 亿；BABA 的单位按返回的币种写；没有财务数据的 ETF 没有这个标签；新增块里没有“—”和 0。EPS 口径（v8-G3b 跟进）：美国公司（AAPL）第一行写“本季 EPS 预期（分析师口径）”、表头“EPS（GAAP）”；ADR（BABA）第一行写“每份 ADS，分析师口径”、季度表不列 EPS 并写明按普通股计；财报币种不是美元的（TSM）不断言是 ADS、季度表不列 EPS、第一行也不写 EPS；EPS 预期币种不是 USD、CNY 的（SONY、TM）第一行不写 EPS',
  async run(h) {
    const st = await h.apiJSON('/api/us/status')
    if (!st?.installed) { h.record('not-observed', '美股财务', '没装美股插件：财务标签本来就不出现'); return }
    if (await g3bOldPlugin(h, 'AAPL')) return
    for (const code of ['AAPL', 'BABA', 'TSM', 'QQQ']) {
      let api = await h.apiJSON(`/api/securities/us/${code}/financials`)
      const firstOpen = !!api?.pending
      await h.goto(`#/us?code=${code}`)
      await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
      // 页签随这只的数据到达才出现（评审容器 1 核时切换要几秒）：有数据的等到“财务”出现，最多 10 秒；没有数据的等 3 秒再看
      let tabs = await g3bUSTabs(h)
      for (let i = 0; i < (api?.available ? 20 : 6) && !(api?.available && tabs.includes('财务')); i++) {
        await h.page.waitForTimeout(500)
        tabs = await g3bUSTabs(h)
      }
      if (!api?.available) {
        h.record(!tabs.includes('财务') ? 'pass' : 'fail', `${code} 没有财务数据时没有“财务”标签`, tabs.join(' / '))
        continue
      }
      if (!(await g3bOpenTab(h, '财务'))) { h.record('not-observed', `${code}“财务”标签`, `接口有数据但页面没有这个标签（挂载行等 G2 合入后加）：${tabs.join(' / ')}`); continue }
      h.record(tabs.length <= 5 ? 'pass' : 'fail', '下方标签最多 5 个', tabs.join(' / '))
      const block = await h.find(['[data-ux-block="us-financials"]'], { timeout: 8000 })
      if (!block) { h.record('fail', `${code} 财务块`, '没有找到'); continue }
      // 不在自选里的第一次打开：页签先在、写“正在取”，后台取到后换成季度表；页签不能先没有后出现、也不能中途消失（v8 G7 P2-2）
      const emptyLine = () => block.locator('[data-cell="fin-empty"]').innerText({ timeout: 500 }).catch(() => '')
      if (firstOpen) {
        const seen = await emptyLine()
        let steady = true
        for (let i = 0; i < 45 && /正在取/.test(await emptyLine()); i++) {
          await h.page.waitForTimeout(2000)
          steady = steady && (await g3bUSTabs(h)).includes('财务')
        }
        h.record(steady ? 'pass' : 'fail', `${code} 第一次打开：“财务”页签一直在`, `开始「${seen || '已有季度表'}」，之后「${(await emptyLine()) || '季度表'}」`)
        api = (await h.apiJSON(`/api/securities/us/${code}/financials`)) ?? api
      }
      const view = await block.evaluate((root) => ({
        estimate: root.querySelector('[data-cell="estimate"]')?.textContent?.trim() ?? '',
        caption: root.querySelector('caption')?.textContent?.trim() ?? '',
        rows: Array.from(root.querySelectorAll('tbody tr')).map((tr) => Array.from(tr.querySelectorAll('th,td')).map((c) => c.textContent.trim())),
        heads: Array.from(root.querySelectorAll('thead th')).map((c) => c.textContent.trim()),
        epsNote: root.querySelector('[data-cell="eps-note"]')?.textContent?.trim() ?? '',
        estState: root.querySelector('[data-cell="estimate-state"]')?.textContent?.trim() ?? '',
      }))
      if (api.estimate) h.record(/^一致预期（[^（），]+，\d{2}-\d{2}）：/.test(view.estimate) ? 'pass' : 'fail', `${code} 第一行是一致预期，带来源和日期`, view.estimate || '没有')
      else h.record('info', `${code} 一致预期`, '接口没有一致预期（这只还没同步过，或 Yahoo 没有），这一行不出现')
      if (!(api.quarters?.length > 0)) { // 接口没有季度表：页面写一行说明，不当成“少了几期”
        const line = await emptyLine()
        h.record(line ? 'pass' : 'fail', `${code} 没有季度表时写一行说明`, line || '没有写')
        await h.shotThemes(`y6-${code.toLowerCase()}-financials`, { locator: h.page.locator('[data-ux-block="us-financials"]').first() })
        continue
      }
      h.record(view.rows.length >= 2 && view.rows.length <= 8 ? 'pass' : 'fail', `${code} 近 4–8 个单季`, `${view.rows.length} 期：${view.rows.map((r) => r[0]).join('、')}`)
      const revCol = view.heads.indexOf('营收')
      if (code === 'AAPL' && revCol > 0) {
        const row = view.rows.find((r) => r[0] === '2026-09-26')
        h.record(row ? (row[revCol] === '1,144.77' ? 'pass' : 'fail') : 'info', 'AAPL 2026-09-26 营收是单季 1144.77 亿美元，不是全年 4788.34 亿',
          row ? `「${row[revCol]}」· ${view.caption}` : '这一期不在表里')
      }
      // EPS 口径：一致预期（Yahoo）分析师口径、ADR 按每份 ADS；季度表（东财）GAAP、按普通股。不可比时季度表不列 EPS
      const hasEpsCol = view.heads.some((x) => x.startsWith('EPS'))
      const estEps = view.estimate.match(/本季 EPS 预期（[^）]*）/)?.[0] ?? ''
      if (!api.epsHidden) {
        h.record(!hasEpsCol || view.heads.includes('EPS（GAAP）') ? 'pass' : 'fail', `${code}（美国公司）EPS 列写明 GAAP`, view.heads.join(' / '))
        if (estEps) h.record(estEps === '本季 EPS 预期（分析师口径）' ? 'pass' : 'fail', `${code} 一致预期 EPS 写明分析师口径、不写 ADS`, estEps)
      } else {
        const want = api.epsHidden === 'adr' ? 'EPS 按普通股计，与每份 ADS 的预期不可比，未列出' : '财报币种与股价不同，EPS 未列出'
        h.record(!hasEpsCol && view.epsNote === want ? 'pass' : 'fail', `${code}（${api.epsHidden === 'adr' ? 'ADR' : '财报币种不是美元'}）季度表不列 EPS 并写明原因`, `表头 ${view.heads.join(' / ')}；表下「${view.epsNote}」`)
        if (api.epsHidden === 'adr') { if (estEps) h.record(estEps === '本季 EPS 预期（每份 ADS，分析师口径）' ? 'pass' : 'fail', `${code} 一致预期 EPS 按每份 ADS`, estEps) }
        else if (view.estimate) h.record(!/EPS/.test(view.estimate) ? 'pass' : 'fail', `${code} 一致预期不写 EPS（插件给的 EPS 币种不可靠）`, view.estimate)
      }
      if (api.estimateState) h.record(view.estState ? 'pass' : 'fail', `${code} 一致预期同步失败时写一行`, view.estState || '没有')
      else h.record(!view.estState ? 'pass' : 'fail', `${code} 一致预期正常时没有多余的提示`, view.estState || '无')
      const unitWord = (c) => ({ USD: '美元', CNY: '元人民币', TWD: '新台币', HKD: '港元', JPY: '日元', EUR: '欧元', GBP: '英镑' })[c] ?? ` ${c}`
      if (api.currency) h.record(view.caption.includes(`亿${unitWord(api.currency)}`) ? 'pass' : 'fail', `${code} 单位按返回的币种（${api.currency}）`, view.caption)
      const cells = view.rows.flatMap((r) => r.slice(1).map((text, i) => ({ where: `${code} ${r[0]} ${view.heads[i + 1]}`, text })))
      const bad = g3bPlaceholders(cells)
      h.record(bad.length === 0 ? 'pass' : 'fail', `${code} 财务表没有“—”和 0（Y11）`, bad.length ? bad.map((b) => `${b.where}「${b.text}」`).join('、') : `${cells.filter((c) => c.text).length} 格有值，${cells.filter((c) => !c.text).length} 格这一期没有`)
      if (code !== 'QQQ') await h.shotThemes(`y6-${code.toLowerCase()}-financials`, { locator: h.page.locator('[data-ux-block="us-financials"]').first() })
    }
  },
})

SCENARIOS.push({
  id: 'Y7', suite: 'v8',
  dims: ['A', 'D', 'F'],
  title: '隔夜大涨大跌时找原因',
  phase: 'any',
  pass: 'AAPL 资讯每一条标题都含“苹果”或 AAPL；ACU 没有资讯标签；BABA 有结果；标签旁有“按名称匹配，可能含顺带提及”；外链都是 http 或 https；铃铛角标、资讯页、“与我相关”在打开资讯标签前后条数不变；资讯晚到时已选中的标签不跳',
  async run(h) {
    const st = await h.apiJSON('/api/us/status')
    if (!st?.installed) { h.record('not-observed', '美股资讯', '没装美股插件：资讯标签本来就不出现'); return }
    if (await g3bOldPlugin(h, 'AAPL')) return
    const before = await h.apiJSON('/api/news/counts')
    for (const [code, name] of [['AAPL', '苹果'], ['BABA', '阿里巴巴'], ['ACU', '']]) {
      await h.goto(`#/us?code=${code}`)
      await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
      const tabs0 = await g3bUSTabs(h)
      const sel0 = (await h.page.locator('[role="tablist"][aria-label="美股资料"] [role="tab"][aria-selected="true"]').first().innerText().catch(() => '')).trim()
      await h.page.waitForTimeout(6000) // 停留 800 毫秒后才问；插件冷启动可能先回 -32003，前端 5 秒后再问
      const tabs = await g3bUSTabs(h)
      const sel = (await h.page.locator('[role="tablist"][aria-label="美股资料"] [role="tab"][aria-selected="true"]').first().innerText().catch(() => '')).trim()
      const api = await h.apiJSON(`/api/securities/us/${code}/news`)
      if (!name) {
        h.record(!tabs.includes('资讯') && !api?.available ? 'pass' : 'fail', `${code}（没有中文名）没有资讯标签`, `${tabs.join(' / ')}；接口 available=${api?.available}`)
        continue
      }
      if (!tabs.includes('资讯')) {
        h.record(api?.available ? 'not-observed' : 'info', `${code} 资讯标签`, api?.available ? '接口有结果但页面没有标签（挂载行等 G2 合入后加）' : `接口没有结果（${api?.retryAfterSec ? '插件还在取' : '过滤后为空或取不到'}）`)
        continue
      }
      // 上一只点过“资讯”就记住了：资讯到了（3 秒以内）应回到资讯；没记住时晚到的页签不抢选中
      const remembered = (await h.page.evaluate(() => localStorage.getItem('mt-us-bottom-tab')).catch(() => null)) === 'news'
      if (remembered) h.record(sel === '资讯' ? 'pass' : 'info', `${code} 记住的是“资讯”时，换一只也回到资讯`, `之后选中「${sel}」${sel === '资讯' ? '' : '（资讯超过 3 秒才到时留在第一个）'}`)
      else h.record(!tabs0.includes('资讯') || sel === sel0 ? 'pass' : 'fail', `${code} 资讯标签晚到时选中的标签不跳`, `之前选中「${sel0}」，之后「${sel}」`)
      await g3bOpenTab(h, '资讯')
      if (code === 'AAPL') {
        await h.page.reload()
        await h.find(['[data-ux-block="us-quote"]'], { timeout: 15000 })
        const back = await h.find(['[data-ux-block="us-news"]'], { timeout: 6000 })
        h.record(back ? 'pass' : 'fail', '记住“资讯”后刷新，仍在资讯（v8 G7 P2-1）', back ? '资讯' : '没有回到资讯')
        if (!back) await g3bOpenTab(h, '资讯')
      }
      const view = await h.page.evaluate(() => {
        const root = document.querySelector('[data-ux-block="us-news"]')
        return {
          note: document.querySelector('[data-ux-block="us-news-note"]')?.textContent?.trim() ?? '',
          titles: Array.from(root?.querySelectorAll('li') ?? []).map((li) => (li.querySelector('a,span.flex-1')?.textContent ?? '').trim()),
          hrefs: Array.from(root?.querySelectorAll('a') ?? []).map((a) => a.getAttribute('href') ?? ''),
          asof: root?.getAttribute('data-asof') ?? '',
          text: root?.innerText ?? '',
        }
      })
      h.record(view.titles.length > 0 ? 'pass' : 'fail', `${code} 有结果`, `${view.titles.length} 条`)
      if (code === 'AAPL') {
        const off = view.titles.filter((t) => !t.includes('苹果') && !/\bAAPL\b/.test(t))
        h.record(off.length === 0 ? 'pass' : 'fail', 'AAPL 每一条标题都含“苹果”或 AAPL', off.length ? off.join('；') : `${view.titles.length} 条都含`)
      }
      h.record(/按名称.*匹配，可能含顺带提及 · 来源腾讯/.test(view.note) ? 'pass' : 'fail', '标签旁有“按名称匹配，可能含顺带提及”', view.note || '没有')
      const badHref = view.hrefs.filter((x) => !/^https?:\/\//.test(x))
      h.record(badHref.length === 0 ? 'pass' : 'fail', '外链都是 http 或 https', badHref.length ? badHref.join(' ') : `${view.hrefs.length} 个链接`)
      h.record(!view.asof || /\d{2}-\d{2} \d{2}:\d{2}/.test(view.text) ? 'pass' : 'fail', '带 data-asof 的块写着时间', view.text.slice(-30))
      if (code === 'AAPL') await h.shotThemes('y7-aapl-news', { locator: h.page.locator('[data-ux-block="us-news"]').first() })
    }
    const after = await h.apiJSON('/api/news/counts')
    // 只比条数（返回里的 windowStart 随时间走）；新闻采集在跑时条数本来就会变，不能归因，记 info（Go 测试 TestUSNewsEndpoint 断言 news 表不变）
    const pick = (c) => JSON.stringify({ all: c?.all ?? null, mine: c?.mine ?? null })
    const same = pick(before) === pick(after)
    h.record(same ? 'pass' : 'info', '铃铛角标、资讯页、“与我相关”条数不变（资讯不入 news 表）', same ? pick(after) : `采集在跑，条数有变化：${pick(before)} → ${pick(after)}`)
  },
})

// v8-G6：首页“我的”里有情况的美股自选和加密关注。UX_Y10_EMPTY=1 时要求两组都空（不同数据的容器各跑一遍）。
SCENARIOS.push({
  id: 'Y10', suite: 'v8',
  dims: ['A', 'B', 'D', 'G'],
  title: '早上一屏看完美股和加密',
  phase: 'any',
  pass: '首页“我的”里：7 天内有财报的自选美股、过热或冰点亮着的币出现并写着原因，财报写美东日期和盘前盘后，隔夜涨跌写是哪天的；没有“—”、0 和空格子；“异动 N”只数 A 股；没有金额合计；点一条进对应页面；两组都没有情况时标题和行都不出现',
  async run(h) {
    await h.goto('#/today')
    await h.find(['[data-ux-block="my-day"] .myday-kpis'], { timeout: 20000 })
    const api = await h.apiJSON('/api/home/global')
    const cryptoOn = (await h.apiJSON('/api/modules'))?.crypto === true
    const us = api?.us ?? []
    const crypto = cryptoOn ? api?.crypto ?? [] : []
    const expected = us.length + crypto.length
    const height = await h.page.evaluate(() => document.documentElement.scrollHeight)
    h.record('info', '首页整页高度', `${height}px（美股 ${us.length} 条、加密 ${crypto.length} 条）`)
    if (!expected) {
      await h.page.waitForTimeout(2000)
      const n = await h.page.locator('[data-ux-block="my-day-global"]').count()
      h.record(n === 0 ? 'pass' : 'fail', '两组都没有情况时整块不出现', `${n} 个`)
      await h.shotThemes('y10-empty')
      return
    }
    if (process.env.UX_Y10_EMPTY === '1') h.record('fail', '这次应该两组都空', `美股 ${us.length}、加密 ${crypto.length}`)
    const block = await h.find(['[data-ux-block="my-day-global"]'], { timeout: 10000 })
    if (!block) { h.record('fail', '“美股 · 加密”', `接口有 ${expected} 条，页面没有`); return }
    const view = await block.evaluate((root) => ({
      text: root.innerText,
      top: Math.round(root.getBoundingClientRect().top),
      rows: Array.from(root.querySelectorAll('li')).map((li) => ({
        sec: li.querySelector('[data-sec]')?.getAttribute('data-sec') ?? '',
        name: li.querySelector('.myday-name')?.innerText.replace(/\s+/g, ' ').trim() ?? '',
        cells: Array.from(li.querySelectorAll('.num')).map((c) => c.textContent.trim()),
        reasons: Array.from(li.querySelectorAll('.reasons > .tag')).map((c) => c.textContent.trim()),
      })),
    }))
    h.record('info', '这一组离视口顶部', `${view.top}px`)
    const head = await h.page.evaluate(() => { const el = document.querySelector('.myday-global-head'); const r = el?.getBoundingClientRect(); return el && { text: el.innerText.replace(/\s+/g, ' ').trim(), inView: r.top >= 0 && r.bottom <= innerHeight } })
    const bare = (s) => String(s ?? '').replace(/\s+/g, '')
    h.record(head?.inView && (view.top < (h.page.viewportSize()?.height ?? 900) || view.rows.some((r) => r.reasons[0] && bare(head.text).includes(`：${bare(r.reasons[0])}`))) ? 'pass' : 'fail', '不滚动就看得到标题；列表在下面时标题写出最要紧的一只和原因', head?.text ?? '没有标题')
    const shown = Math.min(5, us.length) + Math.min(5, crypto.length)
    h.record(view.rows.length === shown ? 'pass' : 'fail', '有情况的都列出来（每组最多 5 条）', `${view.rows.map((r) => `${r.name}：${r.reasons.join(' / ')}`).join('；')}`)
    h.record(view.rows.every((r) => r.reasons.length > 0) ? 'pass' : 'fail', '每条写着原因', `${view.rows.length} 条`)
    const dated = view.rows.flatMap((r) => r.reasons).filter((t) => /财报|隔夜|上个交易日/.test(t))
    h.record(dated.every((t) => /美东 \d{2}-\d{2}/.test(t)) && dated.filter((t) => t.includes('财报')).every((t) => /盘前|盘后|时点未定|至/.test(t)) ? 'pass' : 'fail', '财报写美东日期和盘前盘后，隔夜涨跌写是哪天的', dated.join('；') || '没有这两类')
    const { findPlaceholderCells } = await import('./checks.mjs')
    const bad = findPlaceholderCells(view.rows.flatMap((r) => r.cells.map((text) => ({ where: r.sec, text }))))
    h.record(bad.length === 0 ? 'pass' : 'fail', '没有“—”、0 和空格子（Y11）', bad.map((b) => `${b.where}「${b.text}」`).join('、') || '无')
    h.record(!/合计|总计|共 ?[$¥]/.test(view.text) ? 'pass' : 'fail', '没有金额合计', '')
    const myday = await h.apiJSON('/api/home/my-day')
    const count = (await h.page.locator('[data-ux-block="my-day"] [role="tab"]', { hasText: '异动' }).first().locator('.mono').textContent().catch(() => ''))?.trim()
    if (count) h.record(Number(count) === (myday?.counts?.flagged ?? 0) ? 'pass' : 'fail', '“异动 N”只数 A 股', `页签 ${count}，my-day ${myday?.counts?.flagged ?? 0}`)
    await block.scrollIntoViewIfNeeded().catch(() => {})
    await h.shotThemes('y10-home')
    for (const [kind, hash] of [['us', '#/us'], ['crypto', '#/markets/crypto']]) {
      const first = view.rows.find((r) => r.sec.startsWith(`${kind}:`))
      if (!first) continue
      const code = first.sec.split(':')[1]
      await h.goto('#/today')
      const li = await h.find([`[data-ux-block="my-day-global"] li:has([data-sec="${first.sec}"])`], { timeout: 20000 })
      if (!li) { h.record('fail', `${code} 回到首页后还在`, '没找到'); continue }
      await h.click(li, `点${first.name}这一行`)
      await h.page.waitForTimeout(1500)
      const now = await h.page.evaluate(() => location.hash)
      h.record(now.startsWith(hash) && now.includes(code) ? 'pass' : 'fail', `点${first.name}进对应页面`, now)
    }
  },
})

// ---- v8 G7 P2-11：Y4 版本错开、Y11 没数据不满屏 0、Y12 夜间一致性。
// Y4、Y11 看“当前这台实例”的状态，默认只读；装着假插件（tools/fakeplugins/us-market-fake）且 UX_ALLOW_WRITE=1 时，Y4 会把它切到
// “按 0.1.1 运行”再看一遍，看完切回来。Y12 只在美股常规时段（北京 22:30–05:00）有意义，盘外记“未观察”。

/** 新增块里的“值”格子与可见文字（美股页、加密页、首页通用；页面上没有的块不出现在结果里）。 */
async function g7NewBlocks(h) {
  return h.page.evaluate(() => {
    const cells = []
    const add = (where, root, selector) => { for (const el of root?.querySelectorAll(selector) ?? []) if (el.getClientRects().length) cells.push({ where, text: el.textContent.trim() }) }
    add('估值', document.querySelector('[data-ux-block="us-watch"]'), '.us-stats dd')
    add('概况', document.querySelector('[data-ux-block="overview"]'), '[data-cell] b')
    add('首页美股 · 加密', document.querySelector('[data-ux-block="my-day-global"]'), '.num, .reasons > .tag')
    const texts = [...document.querySelectorAll('[data-ux-block="us-financials"], [data-ux-block="us-news"], [data-ux-block="us-earnings-risk"], [data-ux-block="us-unavailable"], [data-ux-block="my-day-global"]')].map((el) => el.innerText)
    return { cells, texts, main: document.querySelector('main')?.innerText ?? '' }
  })
}

/** 逐页看：新增块没有占位符，页面没有原始错误串。pages：[[名称, hash, 等哪个元素]]。 */
async function g7WalkPages(h, pages, what) {
  const { findPlaceholderCells, findRawErrors } = await import('./checks.mjs')
  for (const [name, hash, ready] of pages) {
    await h.goto(hash)
    await h.find(ready, { timeout: 15000 })
    await h.page.waitForTimeout(3000)
    const view = await g7NewBlocks(h)
    const bad = findPlaceholderCells(view.cells)
    h.record(bad.length === 0 ? 'pass' : 'fail', `${what} · ${name}：新增块里没有“—”、0 和空格子`, bad.length ? bad.map((b) => `${b.where}「${b.text}」`).join('、') : `${view.cells.length} 格`)
    const raw = [...findRawErrors(view.main).map((x) => `${x.key}「${x.snippet}」`), ...(view.main.match(/-320\d\d/g) ?? [])]
    h.record(raw.length === 0 ? 'pass' : 'fail', `${what} · ${name}：没有原始错误串`, raw.join('；') || '无')
  }
}

const G7_US_READY = ['[data-ux-block="us-quote"]', '[data-ux-block="us-unavailable"]']
const G7_PAGES = [
  ['美股页 AAPL', '#/us?code=AAPL', G7_US_READY],
  ['美股页 QQQ', '#/us?code=QQQ', G7_US_READY],
  ['加密页', '#/markets/crypto?symbol=BTCUSDT', ['.crypto-pair', '[data-ux-block="crypto-archive"]', 'main']],
  ['首页', '#/today', ['[data-ux-block="my-day"] .myday-kpis']],
]

/** 正在运行的美股插件（清单里的一项）：装了但停用的不算；没有时为 undefined。 */
async function g7USPlugin(h) {
  return ((await h.apiJSON('/api/plugins'))?.items ?? []).find((p) => p.kind === 'market_source' && /^us-market/.test(p.name ?? '') && p.installed && p.enabled !== false)
}

SCENARIOS.push({
  id: 'Y4', suite: 'v8',
  dims: ['B', 'D', 'G'],
  title: '插件和主程序版本错开也不出错',
  phase: 'any',
  pass: '新主程序配没有 v8 能力的插件：美股页、首页没有原始错误、没有空页签，没有“资讯”；以前取到过的财报日和财务写“上次取到”，从没取到过的不出现；插件页有一行升级提示。四种搭配的契约测试在 internal/plugin/ext/market_v8_test.go',
  async run(h) {
    const us = await g7USPlugin(h)
    if (!us) { h.record('not-observed', '版本错开', '没装美股插件'); return }
    const old = async (code) => {
      await g7WalkPages(h, G7_PAGES, '插件没有 v8 能力')
      await h.goto(`#/us?code=${code}`)
      await h.find(G7_US_READY, { timeout: 15000 })
      await h.page.waitForTimeout(2500)
      await g7OldPluginTabs(h, code)
      const v = await h.apiJSON(`/api/us/earnings/${code}`)
      const badge = (await h.page.locator('[data-ux-block="us-quote"] [data-flag^="us-earnings"]').first().innerText({ timeout: 1000 }).catch(() => '')).trim()
      h.record(badge === (v?.badge ?? '') && (!badge || /不再更新 · 上次取到/.test(badge)) ? 'pass' : 'fail', '报价头的旧财报日写“上次取到”，没有就不出现', badge || '不出现')
      await h.shotThemes('y4-old-plugin')
    }
    const caps = us.capabilities ?? []
    if (!['events', 'estimates', 'news', 'financials'].some((c) => caps.includes(c))) {
      await old('AAPL')
      await h.goto('#/system/plugins')
      const hint = await h.find(['[data-ux-block="plugin-upgrade-hint"]'], { timeout: 10000 })
      h.record(hint ? 'pass' : 'fail', '插件页有一行升级提示', hint ? (await hint.innerText()).trim() : '没有')
      return
    }
    await g7WalkPages(h, G7_PAGES, '插件有 v8 能力')
    if (us.name !== 'us-market-fake' || !h.allowWrite) {
      h.record('not-observed', '新主程序配旧插件', '当前插件有 v8 能力；装假插件并设 UX_ALLOW_WRITE=1 时会切到“按 0.1.1 运行”再看')
      return
    }
    // 先让假插件把 AAPL 的数据写进库，再切旧：这样看到的是“回滚后留着旧数据”
    await h.goto('#/us?code=AAPL')
    for (let i = 0; i < 30 && (await h.apiJSON('/api/securities/us/AAPL/financials'))?.pending; i++) await h.page.waitForTimeout(2000)
    const save = (legacy) => h.apiSend('PUT', '/api/plugins/market_source/us-market-fake', { enabled: true, config: { legacy, down: '', delayed: '' } })
    const r = await save('1')
    if (r.status !== 200) { h.record('fail', '把假插件切到 0.1.1', `HTTP ${r.status} ${r.data?.error ?? ''}`); return }
    try {
      await h.page.reload() // 财报日在页面里缓存 10 分钟，不重新加载会看到切换之前的
      await old('AAPL')
    } finally {
      const back = await save('')
      h.record(back.status === 200 ? 'pass' : 'fail', '假插件已切回', `HTTP ${back.status}`)
    }
  },
})

SCENARIOS.push({
  id: 'Y11', suite: 'v8',
  dims: ['B', 'F'],
  title: '没数据不满屏 0',
  phase: 'any',
  pass: '没装美股插件、插件没有 v8 能力、没开永续这几种状态下，美股页、加密页、首页的新增块里“—”、0、空格子数量为 0，没有原始错误串；没有的整块不出现',
  async run(h) {
    const st = await h.apiJSON('/api/us/status')
    const us = await g7USPlugin(h)
    const crypto = await h.apiJSON('/api/crypto')
    const plugin = !st?.installed ? (st?.pluginState === 'disabled' ? '插件停用' : '没装插件') : (us?.capabilities ?? []).includes('events') ? '插件有 v8 能力' : '插件没有 v8 能力'
    const what = `${plugin}、永续${crypto?.perpEnabled ? '开' : '关'}`
    h.record('info', '这台实例的状态', what)
    await g7WalkPages(h, G7_PAGES, what)
    if (!st?.installed) {
      await h.goto('#/today')
      await h.find(['[data-ux-block="my-day"] .myday-kpis'], { timeout: 15000 })
      const rows = (await h.apiJSON('/api/home/global'))?.us ?? []
      const shown = await h.page.locator('[data-ux-block="my-day-global"] [data-sec^="us:"]').count()
      h.record(rows.length === 0 && shown === 0 ? 'pass' : 'fail', '没有插件时首页没有美股行', `接口 ${rows.length} 条，页面 ${shown} 条`)
    }
    if (!crypto?.perpEnabled) {
      await h.goto('#/markets/crypto?symbol=BTCUSDT')
      await h.page.waitForTimeout(2500)
      const tabs = (await h.page.locator('[role="tablist"][aria-label="资料"] [role="tab"]').allInnerTexts().catch(() => [])).map((t) => t.trim())
      h.record(!tabs.includes('合约指标') ? 'pass' : 'fail', '没开永续时没有“合约指标”页签', tabs.join(' / ') || '没有页签')
    }
    h.record('info', '其余状态', '换插件状态或永续开关后各跑一遍（三种状态要分开跑）')
  },
})

SCENARIOS.push({
  id: 'Y12', suite: 'v8',
  dims: ['A', 'B', 'G'],
  title: '夜间一致性',
  phase: 'any',
  pass: '美股常规时段内 1 分钟之内，2 只自选美股在报价头、设告警弹窗、告警规则表、首页“我的”四处的价格两两相差不超过 0.5%；7 天内有财报的，报价头、事件日历、首页是同一个日期',
  async run(h) {
    const st = await h.apiJSON('/api/us/status')
    if (!st?.installed) { h.record('not-observed', '夜间一致性', '没装美股插件'); return }
    if (!st.today?.trading) { h.record('not-observed', '夜间一致性', '现在不是美股常规时段（北京冬令时 22:30–05:00）'); return }
    const { evaluateLivePrices } = await import('./checks.mjs')
    const watch = ((await h.apiJSON('/api/us/watch'))?.items ?? []).filter((it) => it.type !== 'index').map((it) => it.code)
    const codes = (process.env.UX_Y12_CODES ? process.env.UX_Y12_CODES.toUpperCase().split(',').map((s) => s.trim()).filter(Boolean) : watch).slice(0, 2)
    if (codes.length === 0) { h.record('not-observed', '夜间一致性', '自选里没有美股个股或 ETF，设 UX_Y12_CODES 指定'); return }
    // 规则表要有规则才有价格：只在允许写入时临时加一条远离现价的（不会触发），看完删掉
    const added = []
    const rules = (await h.apiJSON('/api/alerts')) ?? []
    const read = async (where, root) => root.evaluate((el, w) => [...el.querySelectorAll('[data-live-sec^="us:"]')].map((x) => ({ sec: x.getAttribute('data-live-sec'), price: Number(x.getAttribute('data-live-price')), where: w })), where).catch(() => [])
    try {
      if (h.allowWrite) {
        for (const code of codes.filter((c) => !rules.some((r) => r.kind === 'us' && r.code === c && r.metric === 'price'))) {
          const r = await h.apiSend('POST', '/api/alerts', { kind: 'us', code, name: code, metric: 'price', op: 'lte', threshold: 0.01, cooldownMin: 60, enabled: true, note: 'Y12 临时' })
          if (r.data?.id) added.push(r.data.id)
        }
      }
      const started = Date.now()
      const prices = []
      for (const code of codes) {
        await h.goto(`#/us?code=${encodeURIComponent(code)}`)
        await h.find(['[data-ux-block="us-quote"] .us-qhead-px'], { timeout: 15000 })
        await h.page.waitForTimeout(1200)
        const head = await h.page.locator('[data-ux-block="us-quote"] .us-qhead-px').first().innerText()
        prices.push({ sec: `us:${code}`, price: Number((head.replace(/,/g, '').match(/\d+(\.\d+)?/) ?? [])[0]), where: '报价头' })
        const btn = h.page.locator('[data-ux-block="us-quote"] [data-ux-block="price-alert"] button').first()
        if (await btn.count()) {
          await h.click(btn, `${code} 设告警`)
          const dialog = h.page.locator('dialog[open]').first()
          await dialog.locator('[data-alert-part="quote"] [data-live-price]').first().waitFor({ timeout: 8000 }).catch(() => {})
          prices.push(...(await read('设告警弹窗', dialog)).filter((x) => x.sec === `us:${code}`))
          await h.page.keyboard.press('Escape')
        }
      }
      await h.goto('#/today')
      if (await h.find(['[data-ux-block="my-day-global"]'], { timeout: 12000 })) prices.push(...(await read('首页', h.page.locator('.myday-body').first())).filter((x) => codes.includes(x.sec.slice(3))))
      await h.click(h.page.locator('[data-ux-block="news-bell"]').first(), '打开消息中心')
      await h.click(h.page.locator('[data-ux-block="message-center"] [role="tab"]', { hasText: '告警' }).first(), '告警')
      await h.page.waitForTimeout(500)
      const list = h.page.locator('[data-ux-block="alerts-tab"] [role="tab"], [data-ux-block="alerts-tab"] button', { hasText: '规则' }).first()
      if (await list.count()) await h.click(list, '规则')
      await h.page.waitForTimeout(2500)
      prices.push(...(await read('告警规则表', h.page.locator('[data-ux-block="message-center"]').first())).filter((x) => codes.includes(x.sec.slice(3))))
      const seconds = Math.round((Date.now() - started) / 1000)
      h.record(seconds <= 60 ? 'pass' : 'info', '四处在 1 分钟之内读完', `${seconds} 秒`)
      const res = evaluateLivePrices(prices)
      for (const code of codes) {
        const own = prices.filter((x) => x.sec === `us:${code}`)
        const places = [...new Set(own.map((x) => x.where))]
        const diff = res.mismatches.find((m) => m.sec === `us:${code}`)
        h.record(own.length < 2 ? 'not-observed' : diff ? 'fail' : 'pass', `${code} 各处价格相差不超过 0.5%`, own.map((x) => `${x.where} ${x.price}`).join('，'))
        const missing = ['报价头', '设告警弹窗', '告警规则表', '首页'].filter((w) => !places.includes(w))
        if (missing.length) h.record('info', `${code} 没读到的地方`, `${missing.join('、')}（首页只列有情况的；规则表要有这只的价格规则）`)
      }
      // 财报日三处同一天
      const cal = ((await h.apiJSON('/api/calendar/events'))?.items ?? []).filter((it) => it.kind === 'us')
      const home = (await h.apiJSON('/api/home/global'))?.us ?? []
      let dated = 0
      for (const code of [...new Set([...codes, ...watch])]) {
        const next = (await h.apiJSON(`/api/us/earnings/${encodeURIComponent(code)}`))?.next
        if (!next || next.daysUntil > 7) continue
        dated++
        const day = next.date.slice(5)
        const inCal = cal.find((it) => it.code === code)?.dateLabel ?? ''
        const inHome = home.find((it) => it.code === code)?.reasons.find((x) => x.kind === 'earnings')?.text ?? ''
        const listed = watch.includes(code)
        h.record(!listed || (inCal.includes(day) && inHome.includes(day)) ? 'pass' : 'fail', `${code} 财报日三处一致`, `报价头 ${day}；日历「${inCal || '无'}」；首页「${inHome || '无'}」${listed ? '' : '（不在自选里，日历和首页不列）'}`)
      }
      if (!dated) h.record('not-observed', '财报日三处一致', '自选里没有 7 天内的财报')
    } finally {
      for (const id of added) await h.apiSend('DELETE', `/api/alerts/${id}`)
      if (added.length) h.record('info', '临时告警规则已删除', `${added.length} 条`)
    }
  },
})
