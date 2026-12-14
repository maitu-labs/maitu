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
        for (const code of codes) codeOccurrences.push({ where: `表格「${where}」`, code, context: text, nameCells, rowText })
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
      let node = el
      let descended = true
      while (descended) {
        descended = false
        for (const child of Array.from(node.children)) {
          if ((child.textContent || '').includes(code)) { node = child; descended = true; break }
        }
      }
      const parent = node === el ? el : node.parentElement || el
      const parentText = clean(parent.innerText)
      const context = isLink ? clean((el.parentElement && clean(el.parentElement.innerText).length <= 60 ? el.parentElement : el).innerText)
        : parentText.length <= 60 ? parentText : clean(node.innerText)
      codeOccurrences.push({ where: `${isLink ? '链接' : '列表'}「${whereOf(el)}」`, code, context, nameCells: [], rowText: text })
    }
  }

  // 3. 标题
  for (const el of Array.from(root.querySelectorAll('h1,h2,h3,[role=heading]')).filter(isVisible)) {
    const text = clean(el.innerText)
    for (const code of codesIn(text)) codeOccurrences.push({ where: `标题「${whereOf(el)}」`, code, context: text, nameCells: [], rowText: text })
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
  // 也认 data-cite / data-citation / ai-cite / sup。模式：P2 在卡片头上标 data-insight-mode="ai|rule"。
  const aiCards = Array.from(aiRoots).map((card) => {
    const modeEl = card.querySelector('[data-insight-mode]')
    const source = (modeEl && modeEl.getAttribute('data-insight-mode')) || card.getAttribute('data-ai-source') || ''
    const cites = Array.from(card.querySelectorAll('[data-cite],[data-citation],[data-ux-block="ai-cite"],sup,button[aria-describedby]'))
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
  // 与应用里的规则（web/src/notifyRules.ts）各写一份：宽屏的首页首屏四块与重要资讯、设置页开关、云图图例、资讯详情的关联证券、
  // 以及标了 data-notify-avoid 的区域。只算露在视口里的部分；只压住区块顶部 30px 内的标题栏一角不算（v4 P18 补充）。
  const vw = window.innerWidth
  const vh = window.innerHeight
  const box = (el) => { const r = el.getBoundingClientRect(); return { left: r.left, top: r.top, right: r.right, bottom: r.bottom } }
  const inView = (b) => b.right > b.left && b.bottom > b.top && b.bottom > 0 && b.top < vh && b.right > 0 && b.left < vw
  const protectedSel = ['[data-notify-avoid]', '[data-ux-block="cloud-legend"]', 'main [role="switch"]']
  if (vw >= 1024) protectedSel.push('[data-ux-block="market-strip"]', '[data-ux-block="my-day"]', '[data-ux-block="position"]', '[data-ux-block="data-status"]')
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
 * 首屏四块定位（调用前先滚动到顶部）。优先找 data-ux-block 标记，其次按文字兜底。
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
    'data-status': /数据状态|数据完整|数据健康|项数据(?:有问题|异常)/,
  }
  const out = {}
  for (const key of ['market-strip', 'my-day', 'position', 'data-status']) {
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
