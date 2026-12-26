import assert from 'node:assert/strict'
import test from 'node:test'
import {
  BAND_LABELS, SCOPE_ORDER, SORT_ORDER, amountCompareText, bandOf, cloudFixOf, cloudKey, cloudStatus, compactAsOf, decodeCloud, headText, hitTest,
  cloudReturnTarget, readCloudReturn, rememberCloud,
  indexPctOf, layoutCloud, leaders, moneyText, pctText, refreshText, rowReader, scopeChange, scopeFixAction, scopeUnavailableText, searchStocks, sectorMembers,
  sideStatus, sizeNote, sizeNoteShort, sortMembers, sparkPaths, splitName, textEm, tileLabel, tileOf, tooltipParts, tooltipPosition,
} from './cloudModel.ts'

const FIELDS = ['code', 'name', 'pct', 'price', 'amount', 'mv', 'floatMv', 'amp']
const node = (code, name, pct, extra = {}) => ({ code, name, pct, est: false, amount: 0, size: 0, count: 0, up: 0, flat: 0, down: 0, halted: 0, ...extra })

/** 两个一级行业：电子（半导体、元件）与银行；北交所两只缺市值，一只停牌又缺市值。 */
function sample(size = 'mv') {
  return {
    size,
    fields: FIELDS,
    groups: [
      node('881318', '电子', -0.0298, {
        up: 1, down: 3, count: 5, amount: 90e8,
        children: [
          node('881319', '半导体', -0.0381, { up: 1, down: 2, count: 3, amount: 70e8, stocks: [
            ['688981', '中芯国际', -0.0603, 100, 40e8, 8e11, 2e11, 0.07],
            ['300661', '圣邦股份', 0.0223, 66.61, 20e8, 3e11, 2.5e11, 0.04],
            ['920001', '北交一号', -0.01, 10, 10e8, null, null, 0.02],
          ] }),
          node('881320', '元件', -0.0201, { up: 0, down: 1, count: 2, amount: 20e8, stocks: [
            ['002463', '沪电股份', -0.019, 40, 20e8, 7e11, 7e11, 0.03],
            ['920002', '北交停牌', null, 8, 0, null, null, null],
          ] }),
        ],
      }),
      node('881385', '银行', 0.0018, {
        up: 2, down: 0, count: 2, amount: 30e8,
        children: [node('881386', '全国性银行', 0.0029, { up: 2, count: 2, amount: 30e8, stocks: [
          ['601398', '工商银行', 0.0011, 7.7, 10e8, 2.7e12, 2e12, 0.01],
          ['601939', '建设银行', 0.005, 9, 20e8, 2.2e12, 9e10, 0.012],
        ] })],
      }),
      node('other', '其他', 0, { children: [node('other', '其他', 0, { stocks: [['920003', '北交三号', 0.03, 5, 1e8, null, null, 0.05]] })] }),
    ],
  }
}

test('rowReader reads columns by name, tolerates reordering and missing values', () => {
  const read = rowReader(['name', 'code', 'pct', 'amount'])
  assert.deepEqual(read(['工商银行', '601398', 0.01, 5e8]), { code: '601398', name: '工商银行', pct: 0.01, price: null, amount: 5e8, mv: null, floatMv: null, amp: null })
  assert.equal(rowReader(undefined)(['600000', '浦发', null, 9, 1e8, 2e11, 1e11, 0.02]).pct, null, 'null pct stays null (halted), never 0')
})

test('decodeCloud: stocks missing the size value get an amount-based area and are counted, not dropped', () => {
  const d = decodeCloud(sample('mv'))
  assert.equal(d.stocks.size, 8)
  assert.equal(d.approx, 2, 'two Beijing stocks lack market value but traded')
  assert.equal(d.hidden, 1, 'halted and no market value: cannot be drawn')
  const bj = d.stocks.get('920001')
  assert.ok(bj.approx && bj.weight > 0)
  // 折算系数 = 本范围“市值 / 成交额”的中位数
  const ratios = [8e11 / 40e8, 3e11 / 20e8, 7e11 / 20e8, 2.7e12 / 10e8, 2.2e12 / 20e8].sort((a, b) => a - b)
  assert.equal(bj.weight, 10e8 * ratios[2])
  assert.equal(d.stocks.get('920002').weight, 0)
  assert.equal(d.groups.at(-1).code, 'other', '“其他” stays last')
  assert.equal(d.groups[0].code, '881385', 'groups re-sorted by drawn weight (banks are bigger by market value)')
  assert.equal(d.sectors.get('881319').stocks[0].code, '688981', 'stocks sorted by weight')
})

test('decodeCloud: a scope where nobody has the size value falls back to plain amount', () => {
  const d = decodeCloud({ size: 'mv', fields: FIELDS, groups: [node('x', 'X', 0, { children: [node('y', 'Y', 0, { stocks: [['920001', 'A', 0.01, 1, 3e8, null, null, 0.01], ['920002', 'B', 0.01, 1, 1e8, null, null, 0.01]] })] })] })
  assert.equal(d.approx, 2)
  assert.deepEqual([...d.stocks.values()].map((s) => s.weight), [3e8, 1e8])
  assert.match(sizeNote(d), /2 只缺总市值.*按成交额折算/)
})

test('decodeCloud: the amount size never needs a fallback', () => {
  const d = decodeCloud(sample('amount'))
  assert.equal(d.approx, 0)
  assert.equal(d.hidden, 1, 'a halted stock has no amount')
  assert.equal(sizeNote(d), '1 只停牌且缺成交额，没有画出')
})

test('bandOf splits into the 7 bands of plan 7.1 and greys out halted stocks', () => {
  const cases = [[-0.05, 0], [-0.04, 0], [-0.0399, 1], [-0.02, 1], [-0.0199, 2], [-0.005, 3], [0, 3], [0.005, 3], [0.0051, 4], [0.0199, 4], [0.02, 5], [0.0399, 5], [0.04, 6], [0.1, 6]]
  for (const [pct, band] of cases) assert.equal(bandOf(pct), band, String(pct))
  assert.equal(bandOf(null), -1)
  assert.equal(bandOf(Number.NaN), -1)
  assert.equal(BAND_LABELS.length, 7)
})

test('layoutCloud tiles every drawable stock inside its sector and keeps areas proportional', () => {
  const d = decodeCloud(sample('mv'))
  const L = layoutCloud(d, 1000, 600, { gap: 0, groupHead: 0, sectorHead: 0 })
  assert.equal(L.cells, 7, 'the halted stock without area is not drawn')
  let area = 0
  for (const g of L.groups) {
    for (const s of g.sectors) {
      for (const c of s.stocks) {
        area += c.w * c.h
        assert.ok(c.x >= s.x - 1e-6 && c.y >= s.y - 1e-6 && c.x + c.w <= s.x + s.w + 1e-6 && c.y + c.h <= s.y + s.h + 1e-6, `${c.code} inside ${s.code}`)
      }
    }
  }
  assert.ok(Math.abs(area - 600000) < 1, 'cells fill the canvas without gaps or headers')
  const total = [...d.stocks.values()].reduce((s, x) => s + x.weight, 0)
  const icbc = tileOf(L, '601398')
  assert.ok(Math.abs((icbc.w * icbc.h) / 600000 - d.stocks.get('601398').weight / total) < 1e-6)
})

test('layoutCloud: zoom keeps one group, compact caps stocks per sector, headers only on big blocks', () => {
  const d = decodeCloud(sample('mv'))
  const zoom = layoutCloud(d, 800, 500, { zoom: '881318' })
  assert.deepEqual(zoom.groups.map((g) => g.code), ['881318'])
  assert.ok(zoom.groups[0].head, 'big block gets a title row')
  const compact = layoutCloud(d, 800, 500, { maxPerSector: 1 })
  assert.equal(compact.cells, 4, 'one per sector: 半导体, 元件, 全国性银行, 其他')
  const tiny = layoutCloud(d, 60, 30)
  assert.ok(tiny.groups.every((g) => g.head === null), 'no title rows when blocks are tiny')
  assert.deepEqual(layoutCloud(d, 0, 300).groups, [])
})

test('hitTest walks group → sector → stock and reports headers and gaps', () => {
  const d = decodeCloud(sample('mv'))
  const L = layoutCloud(d, 1000, 600, { gap: 2 })
  const icbc = tileOf(L, '601398')
  const hit = hitTest(L, icbc.x + icbc.w / 2, icbc.y + icbc.h / 2)
  assert.deepEqual({ kind: hit.kind, code: hit.code, sector: hit.sector, group: hit.group }, { kind: 'stock', code: '601398', sector: '881386', group: '881385' })
  const bank = L.groups.find((g) => g.code === '881385')
  assert.equal(hitTest(L, bank.head.x + 5, bank.head.y + 5).kind, 'group-head')
  const semi = L.groups.find((g) => g.code === '881318').sectors.find((s) => s.code === '881319')
  assert.deepEqual(hitTest(L, semi.head.x + 3, semi.head.y + 3), { kind: 'sector-head', code: '881319', group: '881318', rect: semi.head })
  assert.equal(hitTest(L, -5, -5), null)
  assert.equal(hitTest(L, bank.x + bank.w + 1, bank.y + 30), null, 'the gap between two groups hits nothing')
})

test('hitTest stays fast on a 5,000-cell map', () => {
  const groups = []
  for (let g = 0; g < 30; g++) {
    const children = []
    for (let s = 0; s < 4; s++) {
      const stocks = []
      for (let i = 0; i < 42; i++) stocks.push([String(g * 1000 + s * 100 + i).padStart(6, '0'), `股${i}`, ((i % 9) - 4) / 100, 10, 1e8 * (1 + i), 1e9 * (1 + (i * 7) % 13), 5e8, 0.03])
      children.push(node(`g${g}s${s}`, `二级${s}`, 0, { stocks }))
    }
    groups.push(node(`g${g}`, `一级${g}`, 0, { children }))
  }
  const d = decodeCloud({ size: 'mv', fields: FIELDS, groups })
  const L = layoutCloud(d, 1240, 820)
  assert.ok(L.cells >= 5000)
  const t0 = performance.now()
  for (let i = 0; i < 2000; i++) hitTest(L, (i * 37) % 1240, (i * 53) % 820)
  assert.ok(performance.now() - t0 < 500, '2,000 hit tests well under a frame each')
})

test('tileLabel: big tiles show name, change and price; small ones only colour', () => {
  assert.deepEqual(tileLabel(200, 140, '长鑫科技', -0.0474, 39.77).lines, ['长鑫科技', '−4.74%', '39.77'])
  assert.deepEqual(tileLabel(70, 34, '海光信息', -0.0438, 200).lines.length, 2)
  const small = tileLabel(30, 16, '中科曙光', 0.01, 50)
  assert.ok(small === null || small.lines.length === 1)
  assert.equal(tileLabel(12, 10, '平安银行', 0, 10), null)
  assert.ok(tileLabel(400, 300, '工商银行', 0.001, 7.7).size <= 40)
})

// 主人报告（main-85b1fd1）：首页小图里银行最大的几格（工商、建设、农业、中国银行）没有名称，小格反而有；很多格子只写“中国”“中”。
// 根因：① 小图把字号算出来 >14 的标签整个丢掉（格子越大字号越大，于是越大越没字）；② 名称按宽度硬截断成前几个字。
test('tileLabel: the biggest tiles always get a name, the font grows with the tile, capped not dropped', () => {
  // 截图里银行大格约 93×77 CSS 像素：以前算出 21px，被小图丢掉。
  const big = tileLabel(93, 77, '工商银行', -0.0112, 7.21, { maxSize: 24, code: '601398' })
  assert.ok(big, '大格必须有标签')
  assert.equal(big.lines[0], '工商银行')
  assert.ok(big.size > 14, '大格字号大于以前的 14px 门槛')
  // 封顶而不是丢弃：再大的格子也有名称，字号不超过上限。
  for (const [w, h] of [[160, 140], [300, 260], [600, 500]]) {
    const lab = tileLabel(w, h, '建设银行', -0.01, 9.1, { maxSize: 24, code: '601939' })
    assert.equal(lab.lines[0], '建设银行')
    assert.equal(lab.size, 24)
  }
  // 越大的格子字越大（不封顶时）。
  const sizes = [[60, 40], [90, 70], [140, 110], [220, 180], [400, 300]].map(([w, h]) => tileLabel(w, h, '农业银行', 0.003, 5.2).size)
  for (let i = 1; i < sizes.length; i++) assert.ok(sizes[i] >= sizes[i - 1], `字号随格子单调变大：${sizes}`)
  assert.ok(sizes.at(-1) > sizes[0])
  // 名称、涨跌、现价都在格子宽度内（按估算宽度）。
  for (const [w, h] of [[40, 30], [56, 50], [93, 77], [200, 140]]) {
    const lab = tileLabel(w, h, '中国银行', -0.0123, 5.67, { code: '601988' })
    if (!lab) continue
    lab.lines.forEach((line, i) => {
      const px = textEm(line) * (i < lab.nameLines ? lab.size : lab.sub)
      assert.ok(px <= w - 4 + 1e-9, `${w}×${h} 第 ${i + 1} 行“${line}”估算 ${px.toFixed(1)}px 超出`)
    })
    assert.ok(lab.lines.length * lab.size * 1.12 <= h, `${w}×${h} 行高超出`)
  }
})

test('tileLabel: never a truncated name — full name, a wrapped full name, the code, or nothing', () => {
  const names = ['中国人寿', '中国平安', '中国神华', '华', '五粮液', '宁德时代', '中芯国际', '工业富联', 'TCL科技', '贵州茅台', '招商银行', '东方财富信息', '中国船舶重工集团']
  let wrapped = 0
  let coded = 0
  for (const name of names) {
    for (let w = 16; w <= 220; w += 7) {
      for (let h = 10; h <= 160; h += 6) {
        const lab = tileLabel(w, h, name, -0.0059, 12.3, { maxSize: 24, code: '600000' })
        if (!lab) continue
        const head = lab.lines.slice(0, lab.nameLines).join('')
        assert.ok(head === name || head === '600000', `${w}×${h} ${name} 写成了“${head}”`)
        if (lab.nameLines === 2) wrapped++
        if (head === '600000') coded++
      }
    }
  }
  assert.ok(wrapped > 0, '窄高格会把名称折成两行')
  assert.ok(coded > 0, '名称放不下时写代码')
  // 名称放不下、代码也放不下：不写字（悬停仍有完整名称 + 代码）。
  assert.equal(tileLabel(24, 14, '中国船舶重工集团', 0.01, 3, { code: '600150' }), null)
  // 窄格写代码，不写“中国”。
  assert.deepEqual(tileLabel(46, 16, '中国船舶重工集团', 0.01, 3, { code: '600150' })?.lines, ['600150'])
  assert.deepEqual(splitName('中国人寿'), ['中国', '人寿'])
  assert.deepEqual(splitName('五粮液'), ['五粮', '液'])
  assert.equal(splitName('华'), null)
})

test('tileLabel: names with an exchange prefix are stripped before drawing and still fit', () => {
  const d = decodeCloud({
    size: 'mv', fields: FIELDS, plainNames: { '601988': '中国银行' },
    groups: [{ code: 'bank', name: '银行', pct: -0.01, children: [{ code: 'bank2', name: '国有大型银行', pct: -0.01, stocks: [
      ['601988', 'XD中国银', -0.0112, 5.6, 1e9, 1.6e12, 1.2e12, 0.02],
      ['601398', 'XD工商银', -0.0112, 7.2, 2e9, 2.5e12, 1.9e12, 0.02],
      ['601939', 'N', 0.01, 9.1, 1e9, 2.2e12, 2e12, 0.02],
    ] }] }],
  })
  assert.equal(d.stocks.get('601988').name, '中国银行', '能找回原简称时用原简称')
  assert.equal(d.stocks.get('601398').name, '工商银', '找不回时去掉前缀')
  assert.equal(d.stocks.get('601939').name, 'N', '只有前缀字母、后面没有汉字的不当前缀')
  assert.equal(tileLabel(93, 77, d.stocks.get('601988').name, -0.0112, 5.6, { maxSize: 24 }).lines[0], '中国银行')
  assert.equal(tileLabel(93, 77, '', -0.0112, 5.6, { maxSize: 24, code: '601988' }).lines[0], '601988', '名称为空时写代码')
})

test('formatters: signs, halted, money units', () => {
  assert.equal(pctText(0.0209), '+2.09%')
  assert.equal(pctText(-0.033), '−3.30%')
  assert.equal(pctText(0.00001), '0.00%')
  assert.equal(pctText(null), '停牌')
  assert.equal(moneyText(1.72e12), '1.72 万亿')
  assert.equal(moneyText(4.61e10), '461 亿')
  assert.equal(moneyText(-3.2e9), '−32.0 亿')
  assert.equal(headText({ name: '电子', up: 102, down: 405, pct: -0.0298, est: false }, true), '电子 涨102 跌405 −2.98%')
  assert.equal(headText({ name: '银行', up: 1, down: 1, pct: 0.01, est: true }, false), '银行 ≈+1.00%')
})

test('sortMembers: every key, nulls last, current stock pinned to the top', () => {
  const rows = [
    { code: 'a', pct: 0.02, amp: 0.05, amount: 1, mv: 3, floatMv: null },
    { code: 'b', pct: -0.03, amp: 0.01, amount: 3, mv: null, floatMv: 2 },
    { code: 'c', pct: null, amp: null, amount: 0, mv: 1, floatMv: 1 },
    { code: 'd', pct: 0.05, amp: 0.02, amount: 2, mv: 2, floatMv: 3 },
  ]
  const codes = (key, cur) => sortMembers(rows, key, cur).map((r) => r.code).join('')
  assert.equal(codes('pct'), 'dabc')
  assert.equal(codes('pctAsc'), 'badc')
  assert.equal(codes('amp'), 'adbc')
  assert.equal(codes('amount'), 'bdac')
  assert.equal(codes('mv'), 'adcb')
  assert.equal(codes('float'), 'dbca')
  assert.equal(codes('pct', 'b'), 'bdac', 'current stock first, others keep order')
  assert.equal(codes('pct', 'zzz'), 'dabc')
  assert.deepEqual(SORT_ORDER, ['pct', 'pctAsc', 'amp', 'amount', 'mv', 'float'])
})

test('cloudKey state machine: pin, sort cycling both ways, size, scopes skipping unavailable, enter, esc order, search', () => {
  const s0 = { pinned: false, sort: 'pct', size: 'mv', scope: 'all', zoom: null, searching: false }
  assert.equal(cloudKey(s0, { key: ' ', hasTarget: false }), null, 'Space without a hovered stock is not ours (page scroll)')
  const pinned = cloudKey(s0, { key: ' ', hasTarget: true }).state
  assert.equal(pinned.pinned, true)
  assert.equal(cloudKey(pinned, { key: ' ', hasTarget: false }).state.pinned, false, 'unpin works even after the mouse left')
  assert.equal(cloudKey(s0, { key: 's', hasTarget: true }).state.sort, 'pctAsc')
  assert.equal(cloudKey(s0, { key: 'S', shift: true, hasTarget: true }).state.sort, 'float', 'Shift+S goes backwards and wraps')
  assert.equal(cloudKey(s0, { key: 's', hasTarget: false }), null)
  let st = s0
  for (const want of ['float', 'amount', 'mv']) {
    st = cloudKey(st, { key: 'a', hasTarget: false }).state
    assert.equal(st.size, want)
  }
  const avail = ['all', 'sh', 'sz', 'cyb', 'kcb', 'bj']
  assert.equal(cloudKey(s0, { key: ']', hasTarget: false, available: avail }).state.scope, 'sh')
  assert.equal(cloudKey({ ...s0, scope: 'sz' }, { key: ']', hasTarget: false, available: avail }).state.scope, 'cyb', 'skips 沪深300 / 中证A500 when unavailable')
  assert.equal(cloudKey(s0, { key: '[', hasTarget: false, available: avail }).state.scope, 'bj', 'wraps backwards, skipping 自选 when empty')
  const scoped = cloudKey({ ...s0, pinned: true, zoom: '881318' }, { key: ']', hasTarget: false })
  assert.equal(scoped.state.zoom, null, 'changing scope leaves zoom')
  assert.equal(scoped.state.pinned, false)
  assert.equal(cloudKey(s0, { key: 'Enter', hasTarget: true }).effect, 'open-watch')
  assert.equal(cloudKey(s0, { key: 'Enter', hasTarget: false }), null)
  const zoomedPinned = { ...s0, pinned: true, zoom: '881318' }
  const e1 = cloudKey(zoomedPinned, { key: 'Escape', hasTarget: true })
  assert.deepEqual([e1.state.pinned, e1.state.zoom, e1.effect], [false, '881318', 'close-tooltip'], 'Esc first closes the pinned tooltip')
  const e2 = cloudKey(e1.state, { key: 'Escape', hasTarget: false })
  assert.equal(e2.state.zoom, null, 'then leaves the zoom')
  assert.equal(cloudKey(e2.state, { key: 'Escape', hasTarget: false }), null)
  const search = cloudKey(s0, { key: '/', hasTarget: false })
  assert.deepEqual([search.state.searching, search.effect], [true, 'focus-search'])
  assert.equal(cloudKey(search.state, { key: 'Escape', hasTarget: false }).state.searching, false)
  assert.equal(cloudKey(s0, { key: 'x', hasTarget: true }), null)
  assert.equal(SCOPE_ORDER.length, 9)
})

test('scope copy: index change when quoted, weighted otherwise, honest reasons when unavailable', () => {
  const idx = new Map([['000300', { pct: -0.0068, name: '沪深300' }]])
  assert.deepEqual(scopeChange({ key: 'hs300', name: '沪深300', indexCode: '000300', available: true, count: 300, pct: -0.007 }, idx), { pct: -0.0068, basis: '沪深300' })
  assert.deepEqual(scopeChange({ key: 'a500', name: '中证A500', indexCode: '000510', available: true, count: 500, pct: -0.0085 }, idx), { pct: -0.0085, basis: '成分按流通市值加权' })
  assert.deepEqual(scopeChange({ key: 'a500', name: '中证A500', available: false, count: 0, pct: 0 }, idx), { pct: null, basis: '' })
  assert.equal(scopeUnavailableText({ key: 'a500', name: '中证A500', available: false, reason: '成分数据暂时取不到（中证官网超时），其余范围照常' }), '成分数据暂时取不到（中证官网超时），其余范围照常')
  assert.match(scopeUnavailableText({ key: 'hs300', name: '沪深300', available: false }), /沪深300成分数据暂时取不到/)
  assert.match(scopeUnavailableText({ key: 'mine', name: '自选与持仓', available: false }), /先在看盘页加自选/)
  assert.equal(scopeUnavailableText({ key: 'sh', name: '上证A股', available: true }), '')
})

test('status, refresh and amount-compare copy never invent numbers', () => {
  assert.equal(cloudStatus(null).kind, 'scanning')
  assert.deepEqual(cloudStatus({ available: false, groups: [], fix: 'sync.boards', reason: '缺行业分类' }), { kind: 'fix', text: '缺行业分类', fix: 'sync.boards', running: false, canSync: true })
  // v9 L13-C：同步中不再给“立即同步”；没启用板块同步的实例也不给。
  const syncing = cloudStatus({ available: false, groups: [], fix: 'sync.boards', reason: '正在同步行业分类', boards: { enabled: true, running: true, ready: false } })
  assert.deepEqual([syncing.running, syncing.canSync], [true, false])
  assert.equal(cloudStatus({ available: false, groups: [], fix: 'sync.boards', boards: { enabled: false, running: false, ready: false } }).canSync, false)
  assert.equal(cloudStatus({ available: false, groups: [], fix: '', reason: '正在扫描全市场，约 1 分钟' }).kind, 'scanning')
  assert.equal(cloudStatus({ available: false, groups: [], fix: '', asOf: '2026-12-11T14:32:00+08:00', reason: '还没有自选' }).text, '还没有自选')
  assert.equal(cloudStatus({ available: true, groups: [{}], fix: '' }).kind, 'ok')
  // 首页中栏：缺行业分类时写进度并定时再看；画得出时不占位。
  assert.deepEqual(cloudFixOf({ available: false, groups: [], fix: 'sync.boards', reason: '正在同步行业分类', boards: { enabled: true, running: true, ready: false } }), { text: '正在同步行业分类', canSync: false, pollMs: 10_000 })
  assert.deepEqual(cloudFixOf({ available: false, groups: [], fix: 'sync.boards', reason: '缺行业分类', boards: { enabled: true, running: false, ready: false } }), { text: '缺行业分类', canSync: true, pollMs: 30_000 })
  assert.equal(cloudFixOf({ available: true, groups: [{}], fix: '' }), null)
  assert.equal(refreshText({ phase: 'trading', asOf: '2026-12-11T14:32:05+08:00' }), '最近刷新 14:32 · 每分钟一次')
  assert.equal(refreshText({ phase: 'closed', asOf: '2026-12-11T23:22:00+08:00', quoteDay: '2026-12-11' }), '已收盘 · 12-11 收盘定格')
  assert.equal(refreshText({ phase: 'offhours', asOf: '2026-12-25T02:07:00+08:00', day: '2026-12-25', quoteDay: '2026-12-24' }), '非交易时段 · 12-24 收盘定格')
  assert.equal(refreshText({ phase: 'trading', asOf: '2026-12-25T02:07:00+08:00', quoteDay: '2026-12-24', note: '今天还没开盘' }), '今天还没开盘 · 12-24 收盘定格')
  assert.match(refreshText({ phase: 'trading', asOf: '2026-12-11T14:32:05+08:00', stale: true }), /扫描失败/)
  assert.deepEqual(amountCompareText({ basis: '沪深两市', today: 1.7e12, comparable: true, delta: 4.61e10 }), { text: '较昨日同时 +461 亿 放量', tone: 'up' })
  assert.equal(amountCompareText({ basis: '沪深两市', today: 1.7e12, comparable: true, delta: -2e10 }).text, '较昨日同时 −200 亿 缩量')
  assert.match(amountCompareText({ basis: '沪深两市', today: 1e12, comparable: false, prevDay: '2026-12-10' }).text, /还没攒够/)
  assert.match(amountCompareText(undefined).text, /只有全市场口径/)
  assert.equal(amountCompareText({ basis: '沪深两市', today: 1.36e12, comparable: false, final: true, prevFilling: true }).text, '较上一交易日：日线补齐中，暂不比较')
  // v4 P17：没有同一时刻曲线时与今日页同一口径：收盘后比上一交易日全天，盘中只写上一交易日全天。
  assert.deepEqual(amountCompareText({ basis: '沪深两市', today: 1.2e12, comparable: false, prevDay: '2026-12-10', prevTotal: 1.1e12, prevSource: 'daily', final: true }), { text: '较上一交易日全天 +1,000 亿 放量', tone: 'up' })
  assert.match(amountCompareText({ basis: '沪深两市', today: 6e11, comparable: false, prevDay: '2026-12-10', prevTotal: 1.1e12, prevSource: 'daily' }).text, /^上一交易日全天 1\.10 万亿/)
  // v7 W1：开盘头 5 分钟写“开盘统计中”；“同一时刻还没攒够”的原因收进悬停，左栏只占一行。
  const live = { basis: '沪深两市', today: 2.39e10, comparable: true, delta: -3.37e10 }
  assert.equal(amountCompareText(live, '2026-12-21T09:31:00+08:00').text, '较昨日同时：开盘统计中')
  assert.equal(amountCompareText(live, '2026-12-21T09:35:00+08:00').text, '较昨日同时 −337 亿 缩量')
  assert.deepEqual(amountCompareText({ basis: '沪深两市', today: 6e11, comparable: false, prevDay: '2026-12-10', prevTotal: 1.1e12 }), { text: '上一交易日全天 1.10 万亿', tone: '', title: '同一时刻的数据还没攒够，先写上一交易日全天' })
})

test('searchStocks ranks exact code, code prefix, name prefix, then name contains', () => {
  const d = decodeCloud(sample('mv'))
  assert.equal(searchStocks(d, '601398')[0].code, '601398')
  assert.deepEqual(searchStocks(d, '6019').map((s) => s.code), ['601939'])
  assert.equal(searchStocks(d, '工商')[0].name, '工商银行')
  assert.deepEqual(searchStocks(d, '银行').map((s) => s.code).sort(), ['601398', '601939'])
  assert.deepEqual(searchStocks(d, '  '), [])
})

test('leaders answers “where is the money going” in 10 seconds (S11)', () => {
  const d = decodeCloud(sample('mv'))
  const l = leaders(d)
  assert.deepEqual(l.up.map((g) => g.name), ['银行'])
  assert.deepEqual(l.down.map((g) => g.name), ['电子'])
  assert.equal(l.busiest[0].name, '半导体')
})

test('sectorMembers pairs rows with their minute sparkline; sparkPaths breaks at gaps', () => {
  const rows = sectorMembers({ fields: FIELDS, stocks: [['600000', '浦发银行', 0.01, 10, 1e8, 3e11, 3e11, 0.02]], spark: [[0, 5, null, 12]] })
  assert.equal(rows[0].name, '浦发银行')
  assert.deepEqual(rows[0].spark, [0, 5, null, 12])
  const p = sparkPaths([0, 5, null, 12], 4, 30, 10)
  assert.equal(p.segments.length, 2)
  assert.equal(p.last, 12)
  assert.equal(sparkPaths([], 240, 60, 16).segments.length, 0)
})

test('tooltipPosition flips near the right and bottom edges and stays on screen', () => {
  const vp = { w: 1440, h: 900 }
  const size = { w: 420, h: 560 }
  assert.deepEqual(tooltipPosition({ x: 100, y: 100 }, size, vp), { left: 116, top: 116 })
  const right = tooltipPosition({ x: 1300, y: 100 }, size, vp)
  assert.equal(right.left, 1300 - 16 - 420)
  const bottom = tooltipPosition({ x: 100, y: 800 }, size, vp)
  assert.equal(bottom.top, 800 - 16 - 560)
  const huge = tooltipPosition({ x: 10, y: 10 }, { w: 2000, h: 2000 }, vp)
  assert.deepEqual(huge, { left: 8, top: 8 })
})

test('hover tooltip shows the day K without pinning; ranking and mini charts still wait for Space (v7, 12-21 regression)', async () => {
  assert.deepEqual(tooltipParts(false), { kline: true, sector: false })
  assert.deepEqual(tooltipParts(true), { kline: true, sector: true })
  // 源码断言：浮窗按 tooltipParts 决定取数和渲染，日 K 的取数与区块都不能再挂在 pinned 上。
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./CloudTooltip.tsx', import.meta.url), 'utf8')
  const fetchAt = src.indexOf('api.marketCloudKline(code')
  assert.ok(fetchAt >= 0, 'day K is requested for the hovered code')
  const klineEffect = src.slice(src.lastIndexOf('useEffect(() => {', fetchAt), fetchAt)
  assert.match(klineEffect, /if \(!parts\.kline\) return/, 'day K fetch is gated by tooltipParts, not by pinned')
  assert.doesNotMatch(klineEffect, /pinned/, 'day K fetch must not wait for pinning')
  assert.match(src, /\{parts\.kline && \(\s*<div className="cloud-tip-k"/, 'day K block renders from tooltipParts')
  const klineBlock = src.slice(src.indexOf('<div className="cloud-tip-k"'), src.indexOf('<div className="cloud-tip-sector">'))
  assert.ok(klineBlock.indexOf('parts.sector && <>') > klineBlock.indexOf('</Suspense>'), 'day K block sits before (outside) the pinned-only section')
})

test('polling: every minute while trading, every 10 s while the first scan runs, otherwise never', async () => {
  const { cloudPollMs, cloudQueryKey } = await import('./cloudModel.ts')
  assert.equal(cloudPollMs({ phase: 'trading', available: true, fix: '', asOf: 'x' }), 60_000)
  assert.equal(cloudPollMs({ available: false, fix: '' }), 10_000)
  assert.equal(cloudPollMs({ available: false, fix: 'sync.boards' }), null, 'no board sync on this instance: polling cannot help')
  assert.equal(cloudPollMs({ available: false, fix: 'sync.boards', boards: { enabled: false, running: false, ready: false } }), null)
  assert.equal(cloudPollMs({ available: false, fix: 'sync.boards', boards: { enabled: true, running: true, ready: false } }), 10_000, 'the map appears by itself once industries are in')
  assert.equal(cloudPollMs({ available: false, fix: 'sync.boards', boards: { enabled: true, running: false, ready: false } }), 30_000)
  assert.equal(cloudPollMs({ phase: 'closed', available: true, fix: '', asOf: 'x', capsDay: '2026-12-23', capsFilling: true }), 60_000, '收盘后市值只补到一部分：接着取')
  assert.equal(cloudPollMs({ phase: 'closed', available: true, fix: '', asOf: 'x', capsDay: '2026-12-23', capsFilling: false }, Date.parse('2026-12-23T16:00:00+08:00')), 600_000, '补完或不再变多就不再每分钟取')
  assert.equal(cloudPollMs(null), null)
  assert.equal(cloudQueryKey('all', 'mv'), 'market-cloud:all:mv')
})

test('deep link #/cloud?code= is parsed strictly and located honestly', async () => {
  const { cloudCodeParam, locateTarget } = await import('./cloudModel.ts')
  assert.equal(cloudCodeParam('code=600519'), '600519')
  assert.equal(cloudCodeParam('scope=all&code=%20000001%20'), '000001')
  assert.equal(cloudCodeParam('code=60051'), null)
  assert.equal(cloudCodeParam('code=abc123'), null)
  assert.equal(cloudCodeParam(''), null)
  assert.equal(cloudCodeParam(undefined), null)
  const d = decodeCloud(sample('mv'))
  assert.deepEqual(locateTarget(d, '601398', null, 'A股全图'), { found: true, group: '881385', leaveZoom: false })
  assert.deepEqual(locateTarget(d, '601398', '881318', 'A股全图'), { found: true, group: '881385', leaveZoom: true }, 'zoomed into another group: leave the zoom first')
  assert.deepEqual(locateTarget(d, '601398', '881385', 'A股全图'), { found: true, group: '881385', leaveZoom: false })
  const missing = locateTarget(d, '000001', null, '沪深300')
  assert.equal(missing.found, false)
  assert.match(missing.reason, /不在当前范围（沪深300）/)
  assert.match(locateTarget(d, '920002', null, 'A股全图').reason, /停牌且缺总市值/)
})

test('deep link outside the current scope switches to the whole market first', async () => {
  const { deepLinkAction } = await import('./cloudModel.ts')
  const d = decodeCloud(sample('mv'))
  assert.equal(deepLinkAction(d, '601398', 'hs300'), 'locate')
  assert.equal(deepLinkAction(d, '000001', 'hs300'), 'switch-all')
  assert.equal(deepLinkAction(d, '000001', 'all'), 'locate', 'already the whole market: locate reports why it is missing')
  assert.equal(deepLinkAction(d, '920002', 'bj'), 'locate', 'present but without area: say why, do not switch')
})

// v4 P18（复评 P2-9）：格子里去掉交易所临时前缀（XD 除息、XR、DR、N、C），浮窗里保留交易所写法并解释。
test('cloud tiles drop exchange name prefixes and keep them for the tooltip', async () => {
  const { splitExchangeName, exchangePrefixNote } = await import('./cloudModel.ts')
  assert.deepEqual(splitExchangeName('XD中国银', '中国银行'), { name: '中国银行', exName: 'XD中国银', prefix: 'XD' })
  assert.deepEqual(splitExchangeName('XD交通银'), { name: '交通银', exName: 'XD交通银', prefix: 'XD' })
  assert.deepEqual(splitExchangeName('C猎奇'), { name: '猎奇', exName: 'C猎奇', prefix: 'C' })
  for (const name of ['TCL科技', 'ST海王', '*ST天山', '中国银行', 'N']) assert.deepEqual(splitExchangeName(name), { name, prefix: '' })
  const d = decodeCloud({
    size: 'mv', fields: FIELDS, plainNames: { '601988': '中国银行' },
    groups: [node('x', 'X', 0, { children: [node('y', 'Y', 0, { stocks: [['601988', 'XD中国银', 0, 5, 1e9, 1e12, 1e12, 0.01], ['601328', 'XD交通银', 0, 7, 1e9, 5e11, 5e11, 0.01]] })] })],
  })
  assert.equal(d.stocks.get('601988').name, '中国银行')
  assert.equal(d.stocks.get('601328').name, '交通银')
  assert.match(exchangePrefixNote(d.stocks.get('601988')), /XD中国银.*除息日/)
  assert.equal(exchangePrefixNote({ name: '中国银行' }), '')
})

// v4 P18（复评 P2-5、P2-3）：首页小图用自己的缓存 key（只有前 12 只），不能占用全图的 key；云图页只拿它做先画出来的占位。
test('compact cloud has its own cache key and the page uses it only as a placeholder', async () => {
  const { readFileSync } = await import('node:fs')
  const { cloudCompactKey, cloudQueryKey, COMPACT_TOP } = await import('./cloudModel.ts')
  assert.equal(COMPACT_TOP, 12)
  assert.notEqual(cloudCompactKey(), cloudQueryKey('all', 'mv'))
  const today = readFileSync(new URL('../today/TodayPage.tsx', import.meta.url), 'utf8')
  assert.doesNotMatch(today, /cloudQueryKey\(/, 'today page must not write the compact payload under the full-cloud key')
  const compact = readFileSync(new URL('./CloudCompact.tsx', import.meta.url), 'utf8')
  assert.match(compact, /cloudCompactKey\(\)/)
  const page = readFileSync(new URL('./CloudPage.tsx', import.meta.url), 'utf8')
  assert.match(page, /queryCache\.get<MarketCloud>\(cloudCompactKey\(\)\)/)
})

const saved = { scope: 'all', size: 'amount', zoom: '881318', band: 0, sort: 'amount', pin: '688981', opened: '300661' }

test('离开云图只改当前历史项，保留原字段，不保存报价；新入口与显式深链照旧', () => {
  const h = { state: { previous: 1 }, replaceState(next) { this.state = next } }
  rememberCloud(h, { ...saved, price: 123, x: 450 })
  assert.deepEqual(h.state, { previous: 1, cloudReturn: saved })
  assert.deepEqual(readCloudReturn(h.state, ''), saved)
  assert.equal(readCloudReturn(null, ''), null)
  assert.equal(readCloudReturn(h.state, 'code=601939'), null)
  assert.equal(readCloudReturn({ cloudReturn: { ...saved, sort: 'wrong' } }, ''), null)
  for (const invalid of [{ band: -1 }, { band: 7 }, { pin: '123' }, { opened: '' }, { scope: 'invalid' }, { size: 'volume' }]) {
    assert.equal(readCloudReturn({ cloudReturn: { ...saved, ...invalid } }, ''), null)
  }
  rememberCloud(h, null)
  assert.deepEqual(h.state, { previous: 1 })
  assert.doesNotThrow(() => rememberCloud({ replaceState() { throw new Error() } }, saved))
})

test('等待完整且匹配的快照，跨日按新数据找固定股和刚点的同行，普通图块只闪烁', () => {
  const full = { ...sample('amount'), available: true, scope: 'all', quoteDay: '2026-12-28' }
  const map = decodeCloud(full)
  assert.equal(cloudReturnTarget(saved, undefined, map), null, '只有首页前十二只占位')
  assert.equal(cloudReturnTarget(saved, { ...full, available: false, scanning: true }, null), null)
  assert.equal(cloudReturnTarget(saved, { ...full, scope: 'mine' }, map), null)
  assert.equal(cloudReturnTarget(saved, { ...full, size: 'mv' }, map), null)
  assert.deepEqual(cloudReturnTarget(saved, full, map), { zoom: '881318', pin: '688981', row: '300661', flash: null })
  assert.deepEqual(cloudReturnTarget({ ...saved, pin: null }, full, map), { zoom: '881318', pin: null, row: null, flash: '300661' })
  assert.deepEqual(cloudReturnTarget({ ...saved, pin: '600000' }, full, map), { zoom: '881318', pin: null, row: null, flash: null })
  assert.deepEqual(cloudReturnTarget({ ...saved, pin: null, opened: '600000' }, full, map), { zoom: '881318', pin: null, row: null, flash: null })
  const changed = decodeCloud({ ...full, groups: full.groups.slice(1) })
  assert.deepEqual(cloudReturnTarget(saved, full, changed), { zoom: null, pin: null, row: null, flash: null })
})

test('cloud deep links wait for the full map instead of the top-12 placeholder', async () => {
  const { readFileSync } = await import('node:fs')
  const page = readFileSync(new URL('./CloudPage.tsx', import.meta.url), 'utf8')
  assert.match(page, /if \(!linked \|\| data\?\.scope !== scope \|\| partial\) return/)
})

test('v5 W6: compact cloud head shows only time and state (≤12 chars), full refresh text goes to the hover', () => {
  assert.equal(compactAsOf({ phase: 'trading', asOf: '2026-12-11T14:32:05+08:00' }), '14:32')
  assert.equal(compactAsOf({ phase: 'closed', asOf: '2026-12-11T23:22:00+08:00', quoteDay: '2026-12-11' }), '12-11 收盘')
  assert.equal(compactAsOf({ phase: 'offhours', asOf: '2026-12-25T02:07:00+08:00', quoteDay: '2026-12-24' }), '12-24 收盘', '过了零点写数据是哪天的')
  assert.equal(compactAsOf({ phase: 'trading', asOf: '2026-12-25T02:07:00+08:00', quoteDay: '2026-12-24', note: '今天还没开盘' }), '12-24 收盘', '9:25 撮合前还是上一交易日')
  assert.equal(compactAsOf({ phase: 'trading', asOf: '2026-12-11T14:32:05+08:00', stale: true }), '14:32 未更新')
  assert.equal(compactAsOf({ phase: 'trading' }), '')
  assert.equal(compactAsOf(null), '')
})

test('v5 W6 (6.9): the sidebar keeps one status tag; the full refresh text goes to its hover', () => {
  assert.deepEqual(sideStatus({ phase: 'trading', asOf: '2026-12-11T14:32:05+08:00' }), { text: '盘中 14:32', warn: false })
  assert.deepEqual(sideStatus({ phase: 'closed', asOf: '2026-12-11T23:22:00+08:00', quoteDay: '2026-12-11' }), { text: '12-11 收盘', warn: false })
  assert.deepEqual(sideStatus({ phase: 'offhours', asOf: '2026-12-25T02:07:00+08:00', quoteDay: '2026-12-24' }), { text: '12-24 收盘', warn: false })
  assert.deepEqual(sideStatus({ phase: 'trading', asOf: '2026-12-11T14:32:05+08:00', stale: true }), { text: '14:32 未更新', warn: true })
  assert.deepEqual(sideStatus({ phase: 'trading' }), { text: '', warn: false })
})

test('v5 W6 (6.9): the size note becomes a short label with the full note on hover', () => {
  assert.equal(sizeNoteShort({ approx: 361, hidden: 0 }), '折算 361 只')
  assert.equal(sizeNoteShort({ approx: 2, hidden: 1 }), '折算 2 只 · 未画 1 只')
  assert.equal(sizeNoteShort({ approx: 0, hidden: 3 }), '未画 3 只')
  assert.equal(sizeNoteShort({ approx: 0, hidden: 0 }), '')
})

test('v5 W6 (6.9): an unavailable scope says why and offers one action', () => {
  assert.deepEqual(scopeFixAction({ key: 'mine', available: false }), { label: '去看盘页加自选', page: 'quote' })
  assert.deepEqual(scopeFixAction({ key: 'hs300', available: false }), { label: '去数据健康', page: 'data' })
  assert.equal(scopeFixAction({ key: 'bj', available: false }), null)
  assert.equal(scopeFixAction({ key: 'mine', available: true }), null)
})

// v7 W1：“自选与持仓”的悬停注明只含股票（场内基金不在云图里），其他范围不加。
test('scope row title: mine says ETFs are not in the cloud', async () => {
  const { scopeRowTitle } = await import('./cloudModel.ts')
  assert.equal(scopeRowTitle({ key: 'mine', name: '自选与持仓', available: true, count: 13 }, '成分按流通市值加权'), '自选与持仓：13 只 · 涨跌口径：成分按流通市值加权；只含股票，场内基金（ETF 等）不在云图里')
  assert.equal(scopeRowTitle({ key: 'mine', name: '自选与持仓', available: false, count: 0 }), '还没有自选或持仓：先在看盘页加自选；只含股票，场内基金（ETF 等）不在云图里')
  assert.equal(scopeRowTitle({ key: 'hs300', name: '沪深300', available: true, count: 300 }, '指数实时涨跌'), '沪深300：300 只 · 涨跌口径：指数实时涨跌')
})

test('左栏指数涨跌：云图还是 12-24 的、指数已换到 12-25 时不混用', () => {
  const idx = (time) => [{ code: '000001', name: '上证指数', price: 3577.83, preClose: 3583.72, pct: -0.0016, time }]
  const sh = { key: 'sh', name: '上证A股', indexCode: '000001', available: true, count: 2300, pct: 0.0021 }
  const change = (time, quoteDay) => scopeChange(sh, indexPctOf(idx(time), quoteDay))
  assert.deepEqual(change('2026-12-25 09:11:00', '2026-12-24'), { pct: 0.0021, basis: '成分按流通市值加权' }, '9:10 的空报价不写成 12-24 的 0.00%')
  assert.deepEqual(change('2026-12-25 09:25:48', '2026-12-24'), { pct: 0.0021, basis: '成分按流通市值加权' }, '9:25 撮合后、云图还没扫到今天')
  assert.equal(change('2026-12-25 09:31:00', '2026-12-25').pct, -0.0016, '同一天照常用指数')
  assert.equal(change('2026-12-24 16:14:09', '2026-12-24').pct, -0.0016, '盘前、周末都是上一交易日的')
  assert.equal(change('2026-12-25 09:31:00', undefined).pct, -0.0016, '旧接口没有 quoteDay')
})

test('云图写的时间：午间休市不写成收盘，15:00 起写当天收盘，看上一交易日写上一交易日', () => {
  const at = (phase, asOf, quoteDay, extra = {}) => { const d = { phase, asOf, quoteDay, ...extra }; return [compactAsOf(d), sideStatus(d).text, refreshText(d)] }
  const day = '2026-12-25'
  assert.deepEqual(at('trading', `${day}T11:29:40+08:00`, day), ['11:29', '盘中 11:29', '最近刷新 11:29 · 每分钟一次'])
  assert.deepEqual(at('offhours', `${day}T11:45:50+08:00`, day), ['午间休市', '午间休市', '午间休市 · 上午收盘时的数据'], '今天 11:45')
  assert.deepEqual(at('trading', `${day}T13:00:20+08:00`, day), ['13:00', '盘中 13:00', '最近刷新 13:00 · 每分钟一次'], '今天 13:00 刚开盘')
  assert.deepEqual(at('trading', `${day}T15:03:10+08:00`, day), ['12-25 收盘', '12-25 收盘', '已收盘 · 12-25 收盘定格'], '15:00–15:05 后端还算交易时段')
  assert.deepEqual(at('closed', `${day}T15:05:30+08:00`, day), ['12-25 收盘', '12-25 收盘', '已收盘 · 12-25 收盘定格'], '今天 15:00 之后')
  assert.deepEqual(at('offhours', `${day}T15:05:30+08:00`, day), ['12-25 收盘', '12-25 收盘', '非交易时段 · 12-25 收盘定格'], '过了零点、还没重新扫描')
  assert.deepEqual(at('offhours', '2026-12-26T12:10:00+08:00', day), ['12-25 收盘', '12-25 收盘', '非交易时段 · 12-25 收盘定格'], '周末中午扫到的是周五的')
  assert.deepEqual(at('offhours', `${day}T05:31:12+08:00`, '2026-12-24'), ['12-24 收盘', '12-24 收盘', '非交易时段 · 12-24 收盘定格'], '开盘前')
  assert.deepEqual(at('trading', `${day}T05:31:12+08:00`, '2026-12-24', { note: '今天还没开盘' }), ['12-24 收盘', '12-24 收盘', '今天还没开盘 · 12-24 收盘定格'], '集合竞价')
  assert.deepEqual(at('offhours', `${day}T11:45:50+08:00`, day, { stale: true })[1], '11:45 未更新')
})

test('页面一直开着：午休、盘前停下的云图到点自己接着刷新', async () => {
  const { cloudPollMs, resumeDelay } = await import('./cloudModel.ts')
  const at = (t) => Date.parse(`2026-12-25T${t}+08:00`)
  const off = { phase: 'offhours', available: true, fix: '', asOf: 'x' }
  assert.equal(cloudPollMs(off, at('11:33:00')), 600_000, '午休：10 分钟看一次')
  assert.equal(cloudPollMs(off, at('12:55:00')), 200_000, '12:58:20 那一次拿到的就是交易时段')
  assert.equal(cloudPollMs(off, at('09:10:00')), 320_000, '9:15:20')
  assert.equal(cloudPollMs({ ...off, phase: 'closed' }, at('18:00:00')), 600_000)
  assert.equal(cloudPollMs({ ...off, phase: 'trading' }, at('13:00:00')), 60_000)
  // 从午休任意时刻开始，按返回的间隔一直等，12:58–12:59 之间必有一次
  for (let start = at('11:33:00'); start < at('12:57:59'); start += 97_000) {
    let t = start
    while (t < at('12:58:00')) t += resumeDelay(t)
    assert.ok(t < at('12:59:00'), new Date(t).toISOString())
  }
})

test('待核股本与缺估值分别计数，旧数据仍可用', () => {
  const raw = sample()
  raw.fields = [...FIELDS, 'sharesPending']
  raw.groups[0].children[0].stocks[2].push(1)
  const d = decodeCloud(raw)
  assert.equal(d.stocks.get('920001').sharesPending, true)
  assert.match(sizeNote(d), /1 只股本待核/)
  assert.match(sizeNote(d), /1 只缺总市值/)
})

test('重启时有快照先画，标明时间并等推送；没快照且失败不转圈', async () => {
  const { cloudWaitsForScan, cloudPollMs } = await import('./cloudModel.ts')
  const snapshot = { available: true, fix: '', asOf: '2026-12-25T10:02:00+08:00', quoteDay: '2026-12-25', phase: 'trading',
    restored: true, stale: true, snapshotLabel: '快照 12-25 10:02', staleReason: '历史快照 · 12-25 10:02，非实时行情', groups: [{}] }
  assert.equal(cloudStatus(snapshot).kind, 'ok')
  assert.equal(cloudWaitsForScan(snapshot), true)
  assert.equal(cloudPollMs(snapshot), 10_000)
  assert.equal(compactAsOf(snapshot), snapshot.snapshotLabel)
  assert.deepEqual(sideStatus(snapshot), { text: snapshot.snapshotLabel, warn: true })
  assert.equal(refreshText(snapshot), snapshot.staleReason)
  const close = { ...snapshot, phase: 'offhours', stale: false, asOf: '2026-12-25T15:06:00+08:00' }
  assert.deepEqual(sideStatus(close), { text: '12-25 收盘', warn: false })
  assert.equal(cloudWaitsForScan(close), true)
  assert.equal(cloudWaitsForScan({ ...close, restored: false }), false)
  const failed = { available: false, fix: '', scanFailed: true, reason: '行情读取失败，上次尝试 12-25 10:08:15' }
  assert.deepEqual(cloudStatus(failed), { kind: 'failed', text: failed.reason })
  assert.equal(cloudWaitsForScan(failed), true)
})

test('重启后第一轮扫描没完：扫完的推送一到就重取，不等 10 秒轮询', async () => {
  const { cloudWaitsForScan, onScanDone } = await import('./cloudModel.ts')
  const { createStreamHub } = await import('../../hooks/streamHubCore.ts')
  assert.equal(cloudWaitsForScan({ available: false, fix: '', scanning: true }), true)
  assert.equal(cloudWaitsForScan({ available: false, fix: 'sync.boards' }), false, '缺行业分类，扫完也画不出')
  assert.equal(cloudWaitsForScan({ available: false, fix: '', asOf: 'x' }), false, '有快照但这个范围没有数据')
  assert.equal(cloudWaitsForScan({ available: true, fix: '', asOf: 'x' }), false)
  assert.equal(cloudWaitsForScan(null), false)

  const sources = []
  const timers = []
  const hub = createStreamHub({
    createEventSource: (url) => {
      const listeners = {}
      const source = { url, listeners, addEventListener: (type, fn) => { listeners[type] = fn }, close() { source.closed = true } }
      sources.push(source)
      return source
    },
    setTimeout: (fn) => { timers.push(fn); return timers.length }, clearTimeout: (id) => { timers[id - 1] = () => {} },
  })
  let refreshed = 0
  const stop = onScanDone(hub, () => { refreshed += 1 })
  for (const fn of timers.splice(0)) fn() // 订阅合并的短延时
  assert.match(sources[0].url, /topics=home/)
  sources[0].onopen()
  assert.equal(refreshed, 1, '订阅生效前就扫完的那一轮不会补推，连上时取一次')
  sources[0].listeners.home_breadth({ data: JSON.stringify({ topic: 'home', data: {} }) })
  assert.equal(refreshed, 2)
  stop()
  sources[0].listeners.home_breadth({ data: JSON.stringify({ topic: 'home', data: {} }) })
  assert.equal(refreshed, 2, '画出来之后不再跟着每轮扫描重取')
})
