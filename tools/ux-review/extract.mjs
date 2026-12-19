// V0 产品体验评审：在浏览器里执行的提取函数（经 page.evaluate 序列化后运行）。
// 这里的函数必须自包含：不能引用模块作用域里的任何变量，参数只用可序列化的纯数据。
// 判定逻辑不在这里，见 checks.mjs。

/**
 * 提取当前页面的表格、证券代码出现位置与可见文本。
 * args: { codeSource: string, maxRows?: number }
 * 返回 { tables: [{ where, rows }], codeOccurrences: [{ where, code, context, nameCells, rowText }], visibleText }
 */
export function extractPage(args) {
  const codeSource = args.codeSource
  const maxRows = args.maxRows || 300
  // scopeSelector 非空时只检查该元素内部（例如首页的某个区块）。
  const root = (args.scopeSelector && document.querySelector(args.scopeSelector)) || document.body
  const CODE_COL = /代码|名称|简称|证券|股票|标的|品种|基金|ETF|name|code|symbol/i
  const NAME_COL = /名称|简称|证券|股票|标的|name/i
  const SEC_LINK = 'a[href*="#/quote"],a[href*="#/watch"],a[href*="#/funds"]'

  const clean = (s) => String(s || '').replace(/\s+/g, ' ').trim()
  const isVisible = (el) => {
    if (!el || !el.getClientRects || el.getClientRects().length === 0) return false
    const style = getComputedStyle(el)
    return style.visibility !== 'hidden' && style.display !== 'none'
  }
  const codesIn = (text) => {
    const re = new RegExp(codeSource, 'g')
    const out = []
    let m
    while ((m = re.exec(text)) !== null) if (/^[012345689]/.test(m[1])) out.push(m[1])
    return out
  }
  const whereOf = (el) => {
    const box = el.closest('section,[role=region],[role=dialog],dialog,aside,.panel,article')
    if (!box) return clean(document.title).slice(0, 40)
    const label = box.getAttribute('aria-label') || box.getAttribute('data-ux-block')
    if (label) return clean(label).slice(0, 40)
    const head = box.querySelector('h1,h2,h3,h4,[role=heading],.panel-head strong,.panel-head')
    return clean(head ? head.textContent : box.className).slice(0, 40)
  }

  // 代码所在的最小元素（从 el 往下找含这个代码的最深子元素）。
  const innermost = (el, code) => {
    let node = el
    let descended = true
    while (descended) {
      descended = false
      for (const child of Array.from(node.children)) {
        if ((child.textContent || '').includes(code)) { node = child; descended = true; break }
      }
    }
    return node
  }
  // v5 W0 修正：证券行带 data-sec（行本身，或代码所在元素的祖先）时，记下它的值、文本和名称元素的文字。
  // 判定在 checks.mjs 的 secCoversOccurrence：这类出现只按 v5 的 data-sec 口径判（7.2 第 4 条），旧口径裸代码跳过。
  const secOf = (row, inner) => {
    const host = row && row.hasAttribute && row.hasAttribute('data-sec') ? row : inner && inner.closest ? inner.closest('[data-sec]') : null
    if (!host) return null
    const nameEl = host.querySelector('.sec-name, .mlist-name, [data-sec-name]')
    return { attr: host.getAttribute('data-sec') || '', row: host === row, text: clean(host.innerText).slice(0, 80), name: nameEl ? clean(nameEl.innerText) : '' }
  }

  const tables = []
  const codeOccurrences = []

  // 1. 表格（含 role=table / grid）
  const tableEls = Array.from(root.querySelectorAll('table,[role=table],[role=grid]')).filter(isVisible)
  for (const tableEl of tableEls) {
    if (tableEl.parentElement && tableEl.parentElement.closest('table,[role=table],[role=grid]')) continue
    const isNative = tableEl.tagName === 'TABLE'
    const where = whereOf(tableEl)
    let headers = []
    let rowEls = []
    if (isNative) {
      const headRows = tableEl.tHead ? Array.from(tableEl.tHead.rows) : []
      const lastHead = headRows[headRows.length - 1]
      headers = lastHead ? Array.from(lastHead.cells).map((c) => clean(c.textContent)) : []
      rowEls = Array.from(tableEl.rows).filter((r) => !r.closest('thead'))
    } else {
      const all = Array.from(tableEl.querySelectorAll('[role=row]'))
      const headRow = all.find((r) => r.querySelector('[role=columnheader]'))
      headers = headRow ? Array.from(headRow.querySelectorAll('[role=columnheader]')).map((c) => clean(c.textContent)) : []
      rowEls = all.filter((r) => r !== headRow)
    }
    const rows = []
    for (const rowEl of rowEls.slice(0, maxRows)) {
      if (!isVisible(rowEl)) continue
      const cellEls = isNative ? Array.from(rowEl.cells) : Array.from(rowEl.querySelectorAll('[role=cell],[role=gridcell],[role=rowheader]'))
      const cells = cellEls.map((c) => ({
        text: clean(c.innerText),
        header: c.tagName === 'TH' || c.getAttribute('role') === 'rowheader',
      }))
      if (!cells.length) continue
      rows.push(cells)
      const rowText = cells.map((c) => c.text).join(' | ')
      const nameCells = cells.filter((_, i) => headers[i] && NAME_COL.test(headers[i])).map((c) => c.text)
      cellEls.forEach((cellEl, i) => {
        const text = cells[i].text
        const codes = codesIn(text)
        if (!codes.length) return
        const inCodeColumn = !headers.length || (headers[i] && CODE_COL.test(headers[i])) || !!cellEl.querySelector(SEC_LINK)
        if (!inCodeColumn) return
        for (const code of codes) codeOccurrences.push({ where: `表格「${where}」`, code, context: text, nameCells, rowText, sec: secOf(rowEl, innermost(cellEl, code)) })
      })
    }
    tables.push({ where, headers, rows })
  }

  // 2. 列表项与证券链接（不在表格内）
  const listEls = Array.from(root.querySelectorAll(`li,[role=listitem],[role=option],${SEC_LINK}`))
    .filter((el) => !el.closest('table,[role=table],[role=grid]') && isVisible(el))
  for (const el of listEls) {
    const text = clean(el.innerText)
    if (!text || text.length > 400) continue
    const codes = codesIn(text)
    if (!codes.length) continue
    const isLink = el.matches(SEC_LINK)
    for (const code of codes) {
      // 代码所在的最小元素及其父级短文本作为上下文，避免把同一行里的描述文字当成名称。
      const node = innermost(el, code)
      const parent = node === el ? el : node.parentElement || el
      const parentText = clean(parent.innerText)
      const context = isLink ? clean((el.parentElement && clean(el.parentElement.innerText).length <= 60 ? el.parentElement : el).innerText)
        : parentText.length <= 60 ? parentText : clean(node.innerText)
      codeOccurrences.push({ where: `${isLink ? '链接' : '列表'}「${whereOf(el)}」`, code, context, nameCells: [], rowText: text, sec: secOf(el, node) })
    }
  }

  // 3. 标题
  for (const el of Array.from(root.querySelectorAll('h1,h2,h3,[role=heading]')).filter(isVisible)) {
    const text = clean(el.innerText)
    for (const code of codesIn(text)) codeOccurrences.push({ where: `标题「${whereOf(el)}」`, code, context: text, nameCells: [], rowText: text, sec: secOf(el, innermost(el, code)) })
  }

  // 4. v4 P0：帮助条目、AI 卡片、保存按钮与原生文件框（判定在 checks.mjs）。
  const PANEL_SEL = 'section,article,aside,dialog,details,[role=region],[role=dialog],.panel'
  const blocks = []
  for (const el of Array.from(root.querySelectorAll('[data-ux-block]')).filter(isVisible)) {
    const key = el.getAttribute('data-ux-block') || ''
    const helpEl = el.hasAttribute('data-help-key') ? el : el.querySelector('[data-help-key]')
    // 面板级：本身是 section/article/.panel 等容器，或内部有标题。
    const panel = el.matches(PANEL_SEL) || !!el.querySelector('h1,h2,h3,h4,[role=heading],.panel-head')
    blocks.push({ key, helpKey: helpEl ? helpEl.getAttribute('data-help-key') || '' : '', panel })
  }

  // AI 卡片：带 data-ux-block="ai-insight" 的元素；兜底找写着“AI 解读 / 规则摘要”的小标签所在的面板。
  const aiRoots = new Set(Array.from(root.querySelectorAll('[data-ux-block="ai-insight"]')).filter(isVisible))
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let textNode
  while ((textNode = walker.nextNode())) {
    const value = textNode.nodeValue || ''
    if (value.length > 40 || !/AI\s*解读|规则摘要/.test(value)) continue
    const host = textNode.parentElement
    if (!host || !isVisible(host) || host.closest('header,nav,[role=navigation],label,option,select,button')) continue
    const card = host.closest('[data-ux-block="ai-insight"]') || host.closest(PANEL_SEL)
    if (card && card !== document.body) aiRoots.add(card)
  }
  // 引用：P2 的 AIInsight 把每个 [F#] 渲染成带 aria-describedby 的小按钮（指向 role=tooltip 的原值、日期、来源）；
  // v5（D2a）起改成 EvidenceText 的淡虚线数字与 ※ 标记（[data-evidence]，悬停是 role=tooltip 的“来源 · 原值 · 时间”）。
  // v6 W0：data-evidence="backtest" / "live" 是来源标签（7.2 第 1 条），不是引用，不计入。
  // 也认 data-cite / data-citation / ai-cite / sup。模式：P2 在卡片头上标 data-insight-mode="ai|rule"。
  const aiCards = Array.from(aiRoots).map((card) => {
    const modeEl = card.querySelector('[data-insight-mode]')
    const source = (modeEl && modeEl.getAttribute('data-insight-mode')) || card.getAttribute('data-ai-source') || ''
    const cites = Array.from(card.querySelectorAll('[data-evidence]:not([data-evidence="backtest"]):not([data-evidence="live"]),[data-cite],[data-citation],[data-ux-block="ai-cite"],sup,button[aria-describedby]'))
      .filter((el) => !el.matches('button[aria-describedby]') || !!document.getElementById(el.getAttribute('aria-describedby') || '')?.matches('[role=tooltip]'))
    return {
      where: whereOf(card) || clean(card.getAttribute('aria-label') || ''),
      text: clean(card.innerText).slice(0, 300),
      cites: cites.length,
      rule: /规则摘要/.test(card.innerText) || source === 'rule',
      source,
    }
  })

  // 保存按钮：可见 button 文字含“保存”（“保存后立即生效”这类说明文字不是按钮，不算）。
  const saveButtons = Array.from(root.querySelectorAll('button,[role=button],input[type=submit]'))
    .filter((el) => isVisible(el) && /保存/.test(el.innerText || el.value || ''))
    .map((el) => ({ text: clean(el.innerText || el.value).slice(0, 30), where: whereOf(el) }))

  // 原生文件框：可见、有尺寸、不透明的 input[type=file]（浏览器会画出英文的 Choose File / No file chosen）。
  // 包在 label 里并用 sr-only 隐藏、自己写中文按钮的不算。
  const fileInputs = Array.from(root.querySelectorAll('input[type=file]')).map((el) => {
    const r = el.getBoundingClientRect()
    const style = getComputedStyle(el)
    const native = isVisible(el) && r.width > 4 && r.height > 4 && Number(style.opacity) > 0.05 && !/\bsr-only\b/.test(el.className)
      && style.clipPath === 'none' && style.clip !== 'rect(0px, 0px, 0px, 0px)'
    return { where: whereOf(el), native }
  })

  // 5. v4 P18（复评 P2-1）：悬浮通知（展开的卡片与“还有 N 条通知”小条）有没有盖住不能挡的区域。
  // 与应用里的规则（web/src/notifyRules.ts）各写一份：宽屏的首页首屏三块与重要资讯、设置页开关、云图图例、资讯详情的关联证券、
  // 以及标了 data-notify-avoid 的区域。只算露在视口里的部分；只压住区块顶部 30px 内的标题栏一角不算（v4 P18 补充）。
  const vw = window.innerWidth
  const vh = window.innerHeight
  const box = (el) => { const r = el.getBoundingClientRect(); return { left: r.left, top: r.top, right: r.right, bottom: r.bottom } }
  const inView = (b) => b.right > b.left && b.bottom > b.top && b.bottom > 0 && b.top < vh && b.right > 0 && b.left < vw
  const protectedSel = ['[data-notify-avoid]', '[data-ux-block="cloud-legend"]', 'main [role="switch"]']
  if (vw >= 1024) protectedSel.push('[data-ux-block="market-strip"]', '[data-ux-block="my-day"]', '[data-ux-block="position"]')
  // 首页宽屏的通知应是右上角一行：视口高时右下角浮出的卡片会盖住第三行的“重要资讯”，也算挡住（主人截图，main-85b1fd1）。
  // 只对右下角的卡片和小条判；右上角一行（data-notify-placement="top"）是约定的样式，页面滚到下面时压住的是哪块内容都一样。
  const floatOnlySel = vw >= 1024 ? ['[data-ux-block="important-news"]'] : []
  const notices = Array.from(document.querySelectorAll('[data-ux-block="notification"],[data-ux-block="notification-collapsed"]')).filter(isVisible)
  const notifyOverlap = []
  for (const n of notices) {
    const nb = box(n)
    if (!inView(nb)) continue
    const sel = n.closest('[data-notify-placement="top"]') ? protectedSel : [...protectedSel, ...floatOnlySel]
    for (const p of Array.from(document.querySelectorAll(sel.join(','))).filter(isVisible)) {
      const pb = box(p)
      if (!inView(pb) || !(nb.left < pb.right && pb.left < nb.right && nb.top < pb.bottom && pb.top < nb.bottom)) continue
      // 只压住区块顶部标题栏一角（相交部分在区块顶部 30px 以内，例如首页右上角的一行紧凑通知）不算挡住关键内容
      if (Math.min(nb.bottom, pb.bottom) - pb.top <= 30) continue
      const label = p.getAttribute('data-ux-block') || (p.getAttribute('role') === 'switch' ? `开关「${clean(p.getAttribute('aria-label') || p.closest('[data-setting-key]')?.getAttribute('data-setting-key') || '')}」` : whereOf(p) || 'data-notify-avoid')
      notifyOverlap.push({ notice: n.getAttribute('data-ux-block'), covered: label })
    }
  }

  return {
    tables, codeOccurrences, visibleText: root ? root.innerText : '',
    ux: { blocks, aiCards, saveButtons, fileInputs, notifyOverlap },
  }
}

/**
 * 首屏三块定位（调用前先滚动到顶部）。优先找 data-ux-block 标记，其次按文字兜底。
 * 返回 { [key]: { found, top, bottom, via } }
 */
export function detectFirstScreenBlocks() {
  const clean = (s) => String(s || '').replace(/\s+/g, ' ').trim()
  const isVisible = (el) => {
    if (!el || !el.getClientRects || el.getClientRects().length === 0) return false
    const style = getComputedStyle(el)
    return style.visibility !== 'hidden' && style.display !== 'none'
  }
  const rectOf = (el, via) => {
    const r = el.getBoundingClientRect()
    return { found: true, top: Math.round(r.top), bottom: Math.round(r.bottom), via }
  }
  const byText = (re, selector) => {
    const candidates = Array.from(document.querySelectorAll(selector)).filter(isVisible)
    let best = null
    for (const el of candidates) {
      const label = el.getAttribute('aria-label') || ''
      const text = clean(el.textContent).slice(0, 80)
      if (!re.test(label) && !re.test(text)) continue
      const top = el.getBoundingClientRect().top
      if (!best || top < best.top) best = { el, top, matched: re.test(label) ? label : text }
    }
    return best
  }
  const LABEL_SEL = 'section[aria-label],[role=region][aria-label],h1,h2,h3,h4,[role=heading],dt,strong,.panel-head,[role=status],header [aria-label],button[aria-label]'
  const fallbacks = {
    'my-day': /我的今天/,
    position: /仓位建议|建议仓位|目标仓位/,
  }
  const out = {}
  for (const key of ['market-strip', 'my-day', 'position']) {
    const marked = Array.from(document.querySelectorAll(`[data-ux-block="${key}"]`)).find(isVisible)
    if (marked) { out[key] = rectOf(marked, 'data-ux-block'); continue }
    if (key === 'market-strip') {
      // 兜底：一个不高于 200px 的元素里同时出现至少 3 个主要指数名。
      const names = ['上证', '深成', '深证成指', '创业板', '沪深300', '科创50', '北证50']
      let best = null
      for (const el of Array.from(document.querySelectorAll('main *'))) {
        const text = el.textContent || ''
        if (text.length > 600) continue
        const hits = names.filter((n) => text.includes(n)).length
        if (hits < 3 || !isVisible(el)) continue
        const r = el.getBoundingClientRect()
        if (r.height > 200) continue
        if (!best || text.length < best.len) best = { el, len: text.length }
      }
      out[key] = best ? rectOf(best.el, 'text:指数名') : { found: false, top: null, bottom: null, via: '' }
      continue
    }
    const hit = byText(fallbacks[key], LABEL_SEL)
    out[key] = hit ? rectOf(hit.el, `text:${clean(hit.matched).slice(0, 24)}`) : { found: false, top: null, bottom: null, via: '' }
  }
  return out
}

// ---------------------------------------------------------------------------
// v5 W0：方案 7.2 节 8 项检查的页面提取（判定在 checks.mjs）。
// ---------------------------------------------------------------------------

/**
 * 画布文字钩子：经 context.addInitScript 在页面脚本之前安装。ECharts 把坐标轴标签画在 canvas 上，DOM 里读不到；
 * 这里包一层 CanvasRenderingContext2D.fillText，按画布记下每次画的文字与坐标（已乘变换矩阵），整块清屏时清空，
 * 留下的就是当前一帧画出来的文字。只记录、不改画法；每块画布最多 2000 条。
 */
export function installCanvasTextHook() {
  try {
    if (window.__uxCanvasText) return
    const store = new WeakMap()
    const canvases = new Set()
    const P = CanvasRenderingContext2D.prototype
    const fill = P.fillText
    const clear = P.clearRect
    P.fillText = function (text, x, y, ...rest) {
      try {
        const canvas = this.canvas
        canvases.add(canvas)
        const list = store.get(canvas) || []
        if (list.length < 2000) {
          const t = this.getTransform()
          list.push({ text: String(text), x: t.a * x + t.c * y + t.e, y: t.b * x + t.d * y + t.f })
        }
        store.set(canvas, list)
      } catch { /* 记录失败不影响绘制 */ }
      return fill.call(this, text, x, y, ...rest)
    }
    P.clearRect = function (x, y, w, h) {
      try {
        const canvas = this.canvas
        if (x <= 0 && y <= 0 && w >= canvas.width && h >= canvas.height) store.set(canvas, [])
      } catch { /* 同上 */ }
      return clear.call(this, x, y, w, h)
    }
    window.__uxCanvasText = () => Array.from(canvases).filter((c) => c.isConnected).map((canvas) => ({ canvas, texts: store.get(canvas) || [] }))
  } catch { /* 没有 canvas 的环境忽略 */ }
}

/**
 * v5 提取：小字文本块、F 角标、证券行（名称 + 代码）、画布坐标轴标签、区块里的值格子、空状态高度、二级导航、紧急资讯遮挡。
 * args: { scopeSelector?: string }。没有 scopeSelector 时只看 main（没有 main 时看 body），顶栏与悬浮通知不算页面内容。
 * 坐标一律换算成相对页面顶部（加 scrollY），检查时按视口高度判“首屏”。
 */
export function extractV5(args) {
  const scoped = args && args.scopeSelector ? document.querySelector(args.scopeSelector) : null
  const root = scoped || document.querySelector('main') || document.body
  const clean = (s) => String(s || '').replace(/\s+/g, ' ').trim()
  const isVisible = (el) => {
    if (!el || !el.getClientRects || el.getClientRects().length === 0) return false
    const style = getComputedStyle(el)
    return style.visibility !== 'hidden' && style.display !== 'none' && Number(style.opacity) > 0.02
  }
  const docBox = (el) => {
    const r = el.getBoundingClientRect()
    return { top: Math.round(r.top + window.scrollY), bottom: Math.round(r.bottom + window.scrollY), left: Math.round(r.left), right: Math.round(r.right), height: Math.round(r.height), width: Math.round(r.width) }
  }
  const whereOf = (el) => {
    const box = el.closest('[data-ux-block],section,[role=region],[role=dialog],dialog,aside,.panel,article')
    if (!box) return clean(document.title).slice(0, 40)
    const label = box.getAttribute('data-ux-block') || box.getAttribute('aria-label')
    if (label) return clean(label).slice(0, 40)
    const head = box.querySelector('h1,h2,h3,h4,[role=heading],.panel-head')
    return clean(head ? head.textContent : box.className).slice(0, 40)
  }

  // 1. 小字文本块：同一个“块级祖先”（display 不是 inline / contents 的最近祖先）下的直接文字算一个文本块。
  //    raw：截图 README 的口径（只看可见、字号、长度）；filtered：再排除数据单元格、表格、证券名、控件、资讯与摘要正文。
  const EXCLUDE = [
    'table', '[role=table]', '[role=grid]', '[role=row]', '[role=cell]', '[role=gridcell]',
    '[data-sec]', '.sec', 'a[href*="#/quote"]', 'a[href*="#/watch"]', 'a[href*="#/us"]',
    'button', '[role=button]', '[role=tab]', '[role=option]', '[role=menuitem]', '[role=switch]', 'select', 'option', 'input', 'textarea', 'label > input',
    '[role=tooltip]', 'pre', 'code', 'kbd', 'svg', 'canvas',
    '[data-ux-block="notification"]', '[data-ux-block="notification-collapsed"]',
    '[data-ux-block="news-item"]', '[data-ux-block="news-detail"]',
    // v5 F2（复评 P2-12）：今日“我的”栏每只股票的原因徽章（「资讯：…」「涨 3.2%」等，接口 home_myday 给的原因）是数据，
    // 和证券名同口径排除；否则有资讯的股票越多，今日页的小字计数越高。
    '[data-ux-block="my-day"] .reasons',
  ].join(',')
  const blockOf = (el) => {
    let node = el
    while (node && node !== document.body) {
      const display = getComputedStyle(node).display
      if (display !== 'inline' && display !== 'contents') return node
      node = node.parentElement
    }
    return document.body
  }
  const blocks = new Map()
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let node
  while ((node = walker.nextNode())) {
    const value = node.nodeValue || ''
    if (!value.trim()) continue
    const parent = node.parentElement
    if (!parent || !isVisible(parent) || parent.closest('script,style,noscript,[hidden],[aria-hidden="true"]')) continue
    const block = blockOf(parent)
    let entry = blocks.get(block)
    if (!entry) { entry = { raw: '', rawSmall: 0, text: '', small: 0 }; blocks.set(block, entry) }
    const size = parseFloat(getComputedStyle(parent).fontSize) || 16
    const chars = value.replace(/\s+/g, '').length
    entry.raw += value
    if (size <= 12.5) entry.rawSmall += chars
    // AI / 规则摘要的正文（标题与页脚之外的部分）不算解释性小字。
    const insight = parent.closest('[data-ux-block="ai-insight"]')
    if (parent.closest(EXCLUDE) || (insight && !parent.closest('header,footer'))) continue
    entry.text += value
    if (size <= 12.5) entry.small += chars
  }
  const smallText = []
  for (const [block, entry] of blocks) {
    const rawLen = entry.raw.replace(/\s+/g, '').length
    if (rawLen < 8 || entry.rawSmall / rawLen < 0.5) continue
    const box = docBox(block)
    const textLen = entry.text.replace(/\s+/g, '').length
    smallText.push({
      where: whereOf(block), raw: clean(entry.raw).slice(0, 120), rawLen, rawSmall: entry.rawSmall,
      text: clean(entry.text).slice(0, 120), len: textLen, small: entry.small,
      top: box.top, bottom: box.bottom, left: box.left, right: box.right,
    })
  }

  // 2. F 角标：可见、文字正好是 F12 / [F12] 的最小元素（不含“依据”打开后的证据表）；另记正文里漏成纯文字的 [F12]。
  const fBadges = []
  for (const el of Array.from(root.querySelectorAll('button,span,sup,a,mark,i,em,b,small'))) {
    const text = clean(el.textContent)
    if (!/^\[?F\d{1,3}\]?$/.test(text) || el.closest('table') || !isVisible(el)) continue
    if (Array.from(el.children).some((child) => clean(child.textContent) === text)) continue
    const box = docBox(el)
    fBadges.push({ id: text.replace(/[[\]]/g, ''), where: whereOf(el), top: box.top, kind: 'chip' })
  }
  const textWalker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  while ((node = textWalker.nextNode())) {
    const parent = node.parentElement
    if (!parent || parent.closest('table') || !isVisible(parent)) continue
    for (const m of (node.nodeValue || '').matchAll(/\[(F\d{1,3})\]/g)) {
      fBadges.push({ id: m[1], where: whereOf(parent), top: docBox(parent).top, kind: 'text' })
    }
  }

  // 3. 名称 + 代码：带 data-sec 的证券行（v5 约定，值为 "<市场>:<代码>"，市场取 a / us / crypto，可省略）；
  //    没有 data-sec 时退回 SecName 的 .sec 元素（现状）。
  const secRows = []
  const secEls = Array.from(root.querySelectorAll('[data-sec]')).filter(isVisible)
  const secSource = secEls.length ? 'data-sec' : root.querySelector('.sec') ? 'sec-class' : 'none'
  for (const el of (secEls.length ? secEls : Array.from(root.querySelectorAll('.sec')).filter(isVisible)).slice(0, 600)) {
    const attr = el.getAttribute('data-sec') || ''
    const box = docBox(el)
    secRows.push({ attr, kind: el.getAttribute('data-sec-kind') || '', text: clean(el.innerText).slice(0, 80), where: whereOf(el), top: box.top })
  }

  // 4. 画布坐标轴标签（需要 installCanvasTextHook）：只送代码样子或带汉字的标签，附画布所在区块。
  const pageText = (root.innerText || '')
  const canvasCharts = []
  const hook = typeof window.__uxCanvasText === 'function' ? window.__uxCanvasText() : null
  for (const { canvas, texts } of hook || []) {
    if (!root.contains(canvas) || !isVisible(canvas)) continue
    const labels = []
    for (const t of texts) {
      const text = String(t.text || '').trim()
      if (!text || text.length > 40) continue
      const codeLike = /^(?:sh|sz|bj|SH|SZ|BJ)?\d{6}(?:\.(?:SH|SZ|BJ|sh|sz|bj))?$/.test(text)
      if (!codeLike && !/\p{Script=Han}/u.test(text)) continue
      labels.push({ text, x: Math.round(t.x), y: Math.round(t.y), inPage: codeLike ? pageText.includes(text.replace(/\D/g, '')) : false })
      if (labels.length >= 400) break
    }
    canvasCharts.push({ where: whereOf(canvas), top: docBox(canvas).top, hooked: true, labels })
  }

  // 5. 区块里的值格子：按文档顺序收集短叶子文本（没有子元素、1–24 字），每个区块记下自己覆盖的连续区间。
  const leaves = []
  const leafIndex = new Map()
  for (const el of Array.from(root.querySelectorAll('*'))) {
    if (el.children.length && Array.from(el.children).some((c) => !['BR', 'SVG', 'svg', 'WBR'].includes(c.tagName))) continue
    if (el.closest('svg,script,style,button,[role=button],[role=tab],select,option,[role=tooltip]')) continue
    const text = clean(el.textContent)
    if (!text || text.length > 24 || !isVisible(el)) continue
    leafIndex.set(el, leaves.length)
    leaves.push(text)
    if (leaves.length >= 6000) break
  }
  const containers = []
  for (const el of Array.from(root.querySelectorAll('[data-ux-block],section,article,.panel,[role=region]')).filter(isVisible)) {
    // 叶子按文档顺序编号，一个区块里的叶子正好是一段连续区间。
    let from = -1
    let to = -1
    for (const child of Array.from(el.querySelectorAll('*'))) {
      const i = leafIndex.get(child)
      if (i === undefined) continue
      if (from < 0) from = i
      to = i + 1
    }
    if (from < 0) continue
    containers.push({ where: whereOf(el), key: el.getAttribute('data-ux-block') || '', from, to, top: docBox(el).top })
  }

  // 6. 空状态高度：v5 约定 [data-empty]；现状 StateViews 的 EmptyState 是 .empty[role=status]。
  const emptyMarked = Array.from(root.querySelectorAll('[data-empty]')).filter(isVisible)
  const emptySource = emptyMarked.length ? 'data-empty' : 'empty-class'
  const empties = (emptyMarked.length ? emptyMarked : Array.from(root.querySelectorAll('.empty[role=status]')).filter(isVisible))
    .map((el) => ({ where: whereOf(el), height: Math.round(el.getBoundingClientRect().height), text: clean(el.innerText).slice(0, 60) }))

  // 7. 二级导航：只有一页的工作区不该出现（W2 约定 nav.workspace-subnav[data-subnav]，现状只有 nav.workspace-subnav）。
  const subnavSource = document.querySelector('[data-subnav]') ? 'data-subnav' : 'class'
  const subnavs = Array.from(document.querySelectorAll('[data-subnav],nav.workspace-subnav')).filter(isVisible)
    .map((el) => ({ label: clean(el.getAttribute('aria-label') || ''), items: Array.from(el.querySelectorAll('a,button,[role=tab]')).filter(isVisible).map((a) => clean(a.innerText)).filter(Boolean) }))

  // 8. 紧急资讯遮挡：通知（W2 的单行条是 notification + data-notify-placement="bar"，现状是卡片与“还有 N 条”小条）
  //    与市场带、逐笔、涨跌家数在视口内是否相交（不留余量）。
  const vh = window.innerHeight
  const vw = window.innerWidth
  const vbox = (el) => { const r = el.getBoundingClientRect(); return { left: r.left, top: r.top, right: r.right, bottom: r.bottom } }
  const inView = (b) => b.right > b.left && b.bottom > b.top && b.bottom > 0 && b.top < vh && b.right > 0 && b.left < vw
  const notices = Array.from(document.querySelectorAll('[data-ux-block="notification"],[data-ux-block="notification-collapsed"]')).filter(isVisible)
  const guarded = Array.from(document.querySelectorAll('[data-ux-block="market-strip"],[data-ux-block="ticks"],[data-ux-block="breadth"]')).filter(isVisible)
  const occlusion = { notices: notices.length, bar: notices.some((n) => n.getAttribute('data-notify-placement') === 'bar'), guarded: guarded.map((g) => g.getAttribute('data-ux-block')), hits: [] }
  for (const n of notices) {
    const nb = vbox(n)
    if (!inView(nb)) continue
    for (const g of guarded) {
      const gb = vbox(g)
      if (!inView(gb)) continue
      if (nb.left < gb.right && gb.left < nb.right && nb.top < gb.bottom && gb.top < nb.bottom) {
        occlusion.hits.push({ notice: n.getAttribute('data-ux-block'), covered: g.getAttribute('data-ux-block') })
      }
    }
  }

  return {
    viewport: { width: vw, height: vh }, scope: scoped ? 'scope' : root.tagName.toLowerCase(),
    smallText, fBadges, secRows, secSource, canvasCharts, canvasHook: !!hook, leaves, containers, empties, emptySource, subnavs, subnavSource, occlusion,
  }
}

/**
 * 顶栏控件（方案 5.1、5.2）：一级导航的文字项、右侧控件（不含搜索框）、有没有横向溢出或折进“更多”。
 * 按 W2 的约定取：一级导航 [data-ux-block=top-nav]、市场组 [data-ux-block=market-group]、右侧 5 个控件的容器
 * [data-ux-block=topbar-utils]；现状没有后两个标记，右侧控件退回 .topbar-right 的直接子项（display: contents 的往下展开），
 * 并在 markers 里记下哪些标记还没上线。
 */
export function extractTopBar() {
  const clean = (s) => String(s || '').replace(/\s+/g, ' ').trim()
  const isVisible = (el) => {
    if (!el || !el.getClientRects || el.getClientRects().length === 0) return false
    const style = getComputedStyle(el)
    const r = el.getBoundingClientRect()
    return style.visibility !== 'hidden' && style.display !== 'none' && r.width > 1 && r.height > 1
  }
  const header = document.querySelector('header.topbar') || document.querySelector('body > div header, header')
  if (!header) return { found: false }
  const nav = header.querySelector('[data-ux-block="top-nav"]') || header.querySelector('nav')
  const group = header.querySelector('[data-ux-block="market-group"]')
  const navItems = []
  const navEls = new Set([...(nav ? Array.from(nav.querySelectorAll('a,button')) : []), ...(group ? Array.from(group.querySelectorAll('a,button')) : [])])
  if (navEls.size) {
    for (const el of Array.from(navEls).sort((a, b) => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1))) {
      if (!isVisible(el) || el.closest('[role=menu]')) continue
      const label = clean(el.innerText) || clean(el.getAttribute('aria-label'))
      const r = el.getBoundingClientRect()
      if (label) navItems.push({ label: label.replace(/\s*[▾▼]\s*$/, ''), right: Math.round(r.right), top: Math.round(r.top), height: Math.round(r.height) })
    }
  }
  const utils = header.querySelector('[data-ux-block="topbar-utils"]')
  const rightRoot = utils || header.querySelector('.topbar-right')
  const flatten = (el) => Array.from(el.children).flatMap((c) => (getComputedStyle(c).display === 'contents' ? flatten(c) : [c]))
  const controls = rightRoot
    ? flatten(rightRoot).filter((el) => isVisible(el) && el.getAttribute('data-ux-block') !== 'search' && !el.querySelector('[data-ux-block="search"]'))
      .map((el) => clean(el.getAttribute('aria-label') || el.getAttribute('title') || el.querySelector('[aria-label]')?.getAttribute('aria-label') || el.innerText).slice(0, 40))
    : []
  const more = header.querySelector('[data-ux-block="top-nav-more"]')
  const vw = window.innerWidth
  const headerRect = header.getBoundingClientRect()
  return {
    found: true, viewportWidth: vw,
    markers: { topNav: !!header.querySelector('[data-ux-block="top-nav"]'), marketGroup: !!group, utils: !!utils },
    navItems: navItems.map((x) => x.label),
    controls,
    folded: !!(more && isVisible(more) && more.querySelector('button')),
    overflow: header.scrollWidth > header.clientWidth + 1 || document.documentElement.scrollWidth > vw + 1 || navItems.some((x) => x.right > vw),
    // 换行在 checks.mjs 里按位置判（市场组胶囊里的项会比普通项低几个像素，不算换行）。
    navBoxes: navItems.map((x) => ({ top: x.top, height: x.height })),
    height: Math.round(headerRect.height),
  }
}

/**
 * v6 W0（方案 7.2 节）：来源标签、禁用词用的可见文本、策略卡、面板候选、调仓预览与整页高度。
 * 判定在 checks.mjs 的 runV6Checks；口径见 docs/ux-review/README.md 第 8c 节。
 * 在页面里执行（page.evaluate），所以不能引用外部变量。
 */
export function extractV6(args) {
  const scoped = args && args.scopeSelector ? document.querySelector(args.scopeSelector) : null
  const root = scoped || document.querySelector('main') || document.body
  const clean = (s) => String(s || '').replace(/\s+/g, ' ').trim()
  const isVisible = (el) => {
    if (!el || !el.getClientRects || el.getClientRects().length === 0) return false
    const style = getComputedStyle(el)
    return style.visibility !== 'hidden' && style.display !== 'none' && Number(style.opacity) > 0.02
  }
  const docTop = (el) => Math.round(el.getBoundingClientRect().top + window.scrollY)
  const CELL = 'td,th,[role=cell],[role=gridcell],[role=columnheader]'

  // 0. 整页高度（1440 宽下的文档高度，和整页截图同口径）。
  const height = Math.max(document.documentElement.scrollHeight, document.body ? document.body.scrollHeight : 0)

  // 1. 来源标签：表格单元格只看列头（含分组表头，按 colSpan 对齐）；不在表格里的看所在卡片。
  const columnHeader = (cell) => {
    const table = cell.closest('table')
    const row = cell.closest('tr')
    if (!table || !row) return ''
    let col = 0
    for (const c of Array.from(row.cells)) {
      if (c === cell) break
      col += c.colSpan || 1
    }
    const headRows = table.tHead ? Array.from(table.tHead.rows) : Array.from(table.rows).filter((r) => Array.from(r.cells).every((c) => c.tagName === 'TH') && r !== row)
    const parts = []
    for (const hr of headRows) {
      let at = 0
      for (const c of Array.from(hr.cells)) {
        const span = c.colSpan || 1
        if (col >= at && col < at + span) { parts.push(clean(c.innerText)); break }
        at += span
      }
    }
    return parts.join(' / ')
  }
  const evidence = []
  for (const el of Array.from(root.querySelectorAll('[data-evidence="backtest"],[data-evidence="live"]')).filter(isVisible)) {
    const cell = el.closest('td,th')
    const card = cell ? null : el.closest('[data-strategy-card],[data-ux-block],.panel,section,article,[role=region]')
    evidence.push({
      kind: el.getAttribute('data-evidence'),
      header: cell ? columnHeader(cell) : '',
      card: card ? clean(card.innerText).slice(0, 3000) : '',
      sample: clean(el.innerText).slice(0, 60),
    })
  }
  const mixedCells = Array.from(root.querySelectorAll(CELL))
    .filter((c) => c.querySelector('[data-evidence="backtest"]') && c.querySelector('[data-evidence="live"]'))
    .map((c) => ({ text: clean(c.innerText).slice(0, 80) }))

  // 2. 可见文本（禁用词）：innerText 不含 display:none 的折叠内容。
  const text = String(root.innerText || '').slice(0, 300000)

  // 3. 策略卡：名称、类型、来源、标的（data-sec 证券，或卡片文字里的 6 位代码及其所在元素的文字）。
  const cards = Array.from(root.querySelectorAll('[data-strategy-card]')).filter(isVisible).map((card) => {
    const pick = (sel) => {
      const el = card.querySelector(sel)
      return el ? clean(el.innerText) : ''
    }
    const secs = Array.from(card.querySelectorAll('[data-sec]')).filter(isVisible)
      .map((el) => ({ attr: el.getAttribute('data-sec') || '', kind: el.getAttribute('data-sec-kind') || '', text: clean(el.innerText).slice(0, 80) }))
    const codes = []
    const walker = document.createTreeWalker(card, NodeFilter.SHOW_TEXT)
    let node
    while ((node = walker.nextNode())) {
      const host = node.parentElement
      if (!host || host.closest('[data-sec]') || !isVisible(host)) continue
      const m = String(node.nodeValue || '').match(/(?<![\d.:/\-,%])\d{6}(?![\d.:/\-,%])/g)
      if (!m) continue
      const ctx = clean((host.closest('li,tr,p,span,div') || host).innerText).slice(0, 80)
      for (const code of m) codes.push({ code, context: ctx })
    }
    return {
      key: card.getAttribute('data-strategy-card') || '',
      name: pick('[data-strategy-name]') || pick('h2,h3,h4,[role=heading],strong'),
      kind: pick('[data-strategy-kind]'),
      source: pick('[data-strategy-source]'),
      text: clean(card.innerText).slice(0, 600),
      secs,
      codes,
    }
  })

  // 4. 面板候选：有 data-ux-panel 就只取最外层的它们；否则取最外层的 .panel / section / article / role=region / data-ux-block，
  //    不含页头、导航、对话框和浮层；不是 .panel 却包着 2 个以上 .panel 的（布局外壳）往里拆；矮于 24px 的不算。
  const marked = Array.from(root.querySelectorAll('[data-ux-panel]')).filter(isVisible)
  const SKIP = 'header,nav,[role=navigation],dialog,[role=dialog],[role=tooltip],[role=menu],.page-head,[data-ux-block="notification"]'
  let candidates
  if (marked.length) candidates = marked.filter((el) => !el.parentElement || !el.parentElement.closest('[data-ux-panel]'))
  else {
    const CAND = '.panel,section,article,[role=region],[data-ux-block]'
    const all = Array.from(root.querySelectorAll(CAND)).filter((el) => el !== root && isVisible(el) && !el.closest(SKIP))
    const set = new Set(all)
    const isWrapper = (el) => !el.classList.contains('panel') && el.querySelectorAll('.panel').length >= 2
    candidates = all.filter((el) => {
      if (isWrapper(el)) return false
      for (let p = el.parentElement; p && p !== root; p = p.parentElement) {
        if (set.has(p) && !isWrapper(p)) return false
      }
      return true
    })
  }
  const groups = new Map()
  const panels = candidates.map((el) => {
    const r = el.getBoundingClientRect()
    const parent = el.parentElement
    if (!groups.has(parent)) groups.set(parent, groups.size)
    const head = el.querySelector('.panel-head,h1,h2,h3,h4,[role=heading],strong')
    const label = el.getAttribute('data-ux-panel') || el.getAttribute('aria-label') || el.getAttribute('data-ux-block') || (head ? clean(head.innerText) : clean(el.innerText).slice(0, 20))
    return { label: clean(label).slice(0, 40), top: docTop(el), height: Math.round(r.height), group: groups.get(parent), marked: el.hasAttribute('data-ux-panel') }
  }).filter((b) => b.height >= 24)

  // 5. 调仓预览（W1a 的 RebalancePreview）：来源行、“不会动的持仓”行、“目标之外的持仓”块；没有标记时按文字找。
  const previews = Array.from(document.querySelectorAll('[data-rebalance-preview]')).filter(isVisible).map((p) => {
    const t = clean(p.innerText)
    const other = p.getAttribute('data-other-holdings')
    return {
      source: !!p.querySelector('[data-preview-source],[data-rebalance-source]') || /来自策略|来源[:：]/.test(t),
      protectedRow: !!p.querySelector('[data-preview-protected],[data-rebalance-protected]') || /不会动的持仓/.test(t),
      outOfTarget: !!p.querySelector('[data-preview-out-of-target],[data-rebalance-out-of-target]') || /目标之外的持仓/.test(t),
      otherHoldings: other == null || other === '' ? null : Number(other),
      sells: p.querySelectorAll('[data-preview-order][data-side="sell"]').length,
      buys: p.querySelectorAll('[data-preview-order][data-side="buy"]').length,
      text: t.slice(0, 200),
    }
  })

  return { height, evidence, mixedCells, text, cards, panels, previews, panelSource: marked.length ? 'marked' : 'structure' }
}
