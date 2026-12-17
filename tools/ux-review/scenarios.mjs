// 产品体验评审：场景 S1–S10（v3 V0）、S11–S19（v4 P0）与 S20–S25（Z1：插件、美股、同花顺）的操作脚本。
// 每个场景只通过 h（run.mjs 里的 Session）操作页面：goto / click / shot / check / firstScreen / note / find。
// 定位优先用 data-ux-block 标记（新界面约定，见 docs/ux-review/README.md 第 6 节），其次按现有界面的文字兜底，
// 因此同一份脚本既能评审当前 main，也能评审 V7/V8 之后的新界面。
// 默认只读：不下模拟单、不点修复与同步按钮、不改配置；需要写入的步骤只在 UX_ALLOW_WRITE=1 时执行。

const UNUSUAL = ['[data-ux-block="unusual"]', 'section:has-text("盘中异动")', '.panel:has-text("盘中异动")']
const NEWS_BELL = ['[data-ux-block="news-bell"]', 'header button:has-text("资讯")', 'header button:has-text("快讯")', 'header button[aria-label*="通知"]']
const HEALTH_DOT = ['[data-ux-block="health-dot"]', 'header [aria-label*="数据状态"]', 'header [aria-label*="数据健康"]']
const POSITION = ['[data-ux-block="position"]', 'section[aria-label="市场概况"]', 'section:has-text("仓位")']
const TRACK_RECORD = /战绩|跑输|跑赢|基线|回测年化|上线以来/
const PRESET = ['[data-ux-block="preset"]', 'section:has-text("选股方案") button[aria-pressed]']
const RUN_BACKTEST = ['[data-ux-block="run-backtest"]', 'button:has-text("运行回测")', 'button:has-text("开始回测")']
const SEC_LINK = 'a[href*="#/quote"],a[href*="#/watch"]'
// v4 场景用到的定位与常量
const NAV_LINK = (label) => [`[data-ux-block="top-nav"] a:has-text("${label}")`, `nav[aria-label="一级导航"] a:has-text("${label}")`, `header a:has-text("${label}")`]
const CLOUD_ROOT = ['[data-ux-block="cloud"]', '[data-ux-block="cloud-map"]']
const AI_CITES = ':is([data-ux-block="ai-insight"]) :is([data-cite],[data-citation],[data-ux-block="ai-cite"],sup,button[aria-describedby])'
const AI_VERDICT = { cited: '带引用', rule: '规则摘要', unmarked: '未标注' }
const NL_SCREEN = '市值 100 亿以上、股息率 3% 以上、近 20 天没怎么跌的银行股'
const PALETTE_QUERIES = [
  { q: '通知阈值', expect: /通知|阈值/, want: '设置项，直达通知阈值那一行' },
  { q: '回测这只', expect: /回测/, want: '动作，回测当前个股' },
  { q: '问 AI 这只为什么跌', expect: /问\s*AI|AI/, want: '问 AI，带当前页面上下文打开抽屉' },
]
// 插件、美股、同花顺场景（Z1）用到的定位与常量
const US_HASH = (code) => `#/watch?kind=us&code=${encodeURIComponent(code)}`
const US_TAB = ['.wtabs a:has(.tag-us)', 'a[title*="美股看盘"]']
const OVERNIGHT = ['[data-ux-block="overnight-us"]', 'section[aria-label="隔夜美股"]']
const SITUATIONS = ['[data-ux-block="situations"]', 'section[aria-label="今天哪些股票有情况"]']
const PLUGIN_MARKET = ['[data-ux-block="plugin-market"]']
const PALETTE_INPUT = ['dialog[aria-label="投研命令面板"] [role=combobox]', '[role=dialog] [role=combobox]', 'dialog[open] input']
// 读盘区块里“只作描述”的说法（U3：美股五因子未通过回测），以及不该出现的买入字样。
const DESCRIBE_ONLY = /仅作描述|未通过回测|尚未经回测验证/
const BUY_WORDS = /可买|买入信号/

export const SCENARIOS = [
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
    pass: '不离开首页就能看到回测与上线战绩，以及和基线的对比',
    async run(h) {
      await h.goto('#/today')
      const block = await h.find(POSITION, { timeout: 10000 })
      if (!block) return h.note('首页找不到仓位建议')
      await h.shot('position', { locator: block })
      const marked = await h.find(['[data-ux-block="track-record"]'], { timeout: 1000 })
      const nearby = await block.innerText().catch(() => '')
      h.note(`战绩条：${marked ? 'data-ux-block=track-record 可见' : TRACK_RECORD.test(nearby) ? '仓位区块里有战绩相关文字' : '仓位区块旁没有战绩与基线对比'}`)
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
        h.note(`第一个方案：「${cardText.replace(/\s+/g, ' ').slice(0, 60)}」，${TRACK_RECORD.test(cardText) ? '带战绩' : '没有战绩'}`)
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
        const pos = /仓位[^\n]{0,12}?\d{1,3}\s*%/.test(text)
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
    pass: '结果第一行是白话结论',
    async run(h) {
      await h.goto('#/strategy')
      const run = await h.find(RUN_BACKTEST, { timeout: 10000 })
      if (!run) return h.note('找不到运行回测按钮')
      await h.click(run, '点运行回测')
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
      await h.goto('#/sim')
      await h.shot('sim')
      const bars = await h.page.locator('[data-ux-block="risk-quota"], [role=progressbar], progress').count()
      h.note(`风控额度进度条：${bars ? `${bars} 个` : '没有'}`)
      await h.check('模拟盘')
      if (!h.allowWrite) h.note('只读模式：未执行下单步骤（UX_ALLOW_WRITE=1 时才会尝试“按建议调仓”）')
      else {
        const rebalance = await h.find(['[data-ux-block="rebalance"]', 'a:has-text("模拟盘调仓")', 'button:has-text("按建议调仓")'], { timeout: 5000 })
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
    pass: '浮窗 ≤800ms 出现；S 切排序、Space 固定可用；Enter 或点击 1 次进看盘；浮窗内全部名称 + 代码',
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
      h.note(`浮窗：日 K ${/日K|日 K|MA5|均线/.test(await text()) ? '可见' : '不可见'}；子行业 ${/子行业|所属/.test(await text()) ? '可见' : '不可见'}`)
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
      await h.shot('pinned')
      await h.press('Enter', '进看盘')
      const landed = await h.page.evaluate(() => location.hash)
      const ok = /^#\/(watch|quote)\//.test(landed)
      h.note(ok ? `Enter 进看盘：${landed}` : `Enter 没有进看盘（当前 ${landed}）`)
      h.clue('D', ok ? '悬停 → Enter 1 步进看盘' : '没能 1 步进看盘')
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
    pass: '顶栏 1 次点击到“加密与预测”；Polymarket 不是空页（有事件列表，或写清缺什么并能一键补）',
    async run(h) {
      await h.goto('#/today')
      let entry = await h.find(NAV_LINK('加密与预测'), { timeout: 3000 })
      if (!entry) {
        // P5：宽度不到 1440 时“加密与预测”折进“更多 ▾”（data-ux-block=top-nav-more）。
        const more = await h.find(['[data-ux-block="top-nav-more"] button', 'nav[aria-label="一级导航"] button:has-text("更多")'], { timeout: 1000 })
        if (more) {
          await h.click(more, '点顶栏“更多 ▾”')
          entry = await h.find(['[role=menu] a[href*="#/markets/"]', '[role=menuitem]:has-text("加密")'], { timeout: 2000 })
        }
      }
      if (entry) {
        await h.click(entry, '点顶栏“加密与预测”')
        h.clue('H', `顶栏 ${h.clicks} 次点击到“加密与预测”`)
        await h.shot('markets')
        await h.check('加密与预测落地页')
      } else {
        h.markStatus('not-live', '顶栏“加密与预测”一级入口（P5）')
        h.clue('H', '顶栏没有“加密与预测”；现状在“研究 ▾”菜单里（2 次点击）')
      }
      const tab = entry ? await h.find(['[role=tab]:has-text("Polymarket")', 'main a:has-text("Polymarket")'], { timeout: 2000 }) : null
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
    pass: '看盘页签 1 次点击进美股；报价旁写明数据来源性质（非交易所授权）；读盘区块写明“评分未通过回测，仅作描述”，不出现“可买”；指数不给风险地图',
    async run(h) {
      const status = await h.apiJSON('/api/us/status')
      if (status?.installed !== true) {
        h.markStatus('not-live', '美股插件没有安装（/api/us/status installed=false），美股看盘场景不适用，见 S22')
        return
      }
      await h.goto(`#/watch?code=${h.code}`)
      const tab = await h.find(US_TAB, { timeout: 4000 })
      if (tab) await h.click(tab, '点看盘页签上的“美股”')
      else h.note('看盘页签上没有“美股”入口')
      const codes = (process.env.UX_US_CODES || 'QQQ,SPX').split(',').map((s) => s.trim()).filter(Boolean)
      for (const [i, code] of codes.entries()) {
        await h.goto(US_HASH(code))
        const root = await h.find(['[data-ux-block="us-watch"]'], { timeout: 8000 })
        if (!root) { h.note(`${code}：没有打开美股看盘页`); await h.shot(`us-${code}-missing`); continue }
        await h.waitLoaded(root, 20000)
        await h.shot(`us-${code}`)
        const quote = await h.blockText('us-quote')
        h.note(`${code} 报价头：「${(quote ?? '未标记').slice(0, 120)}」`)
        h.note(`${code}：数据来源角标${(await h.textVisible(/非交易所授权/)) ? '可见' : '首屏不可见'}`)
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
      h.note(`美东收盘日${/美东\s*\d{2}-\d{2}\s*收盘/.test(text) ? '已写明' : '没写'}；数据性质${/非交易所授权/.test(text) ? '已写明' : '没写'}`)
      await h.check('隔夜美股卡', card)
      const item = card.locator('a[href*="kind=us"]').nth(1)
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
      expect('看盘页签“美股”', !!(await h.find(US_TAB, { timeout: 2500 })), usOn)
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
      const sitSeen = !!(await h.find(SITUATIONS, { timeout: 1500 }))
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
      h.note(`首页：“今天哪些股票有情况”${(await h.find(SITUATIONS, { timeout: 1500 })) ? '出现' : '没有'}；“盘中异动”${(await h.find(UNUSUAL, { timeout: 1500 })) ? '出现' : '没有'}`)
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
      h.note(`署名：${/数据由同花顺金融数据 API 提供/.test(text) ? '有' : '没有'}；数据时间：${/数据时间/.test(text) ? '有' : '没有'}`)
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
