import assert from 'node:assert/strict'
import test from 'node:test'
import { GLOSSARY, LABEL_TERMS, TERM_LABELS, glossary, termDefinition, termLabel } from './glossary.ts'

// v4 方案第 9 节：术语表从 17 条回测指标扩到约 60 条，覆盖首页、看盘、选股、云图、战绩。
// v5（方案 8.2）：批次 1 的页面包会把括号注释挪进术语表，上限放宽到 160。
test('glossary covers about 60 terms across the product', () => {
  const n = Object.keys(GLOSSARY).length
  assert.ok(n >= 55 && n <= 160, `glossary has ${n} terms`)
  for (const k of ['erp', 'valuationPct', 'temperature', 'volumeRatio', 'turnoverRate', 'outerInner', 'orderRatio', 'peTTM', 'pb', 'pct5y', 'roe', 'dividendYield', 'floatMv', 'amplitude', 'hitRate', 'excess', 'outSample']) {
    assert.ok(k in GLOSSARY, `missing ${k}`)
  }
})

test('the original backtest terms are unchanged', () => {
  for (const k of ['totalRet', 'cagr', 'maxDD', 'sharpe', 'sortino', 'calmar', 'infoRatio', 'turnover', 'exposure', 'switches', 'excess', 'hitRate', 'winRate', 'profitFactor', 'vol', 'outSample', 'baseline']) {
    assert.ok(k in GLOSSARY, `original term ${k} was removed`)
  }
  assert.equal(glossary('maxDD'), '从最高点跌到之后最低点的最大跌幅：拿着它最难受的时候会亏多少。')
})

test('every term has a plain-language explanation and a display label', () => {
  for (const [k, text] of Object.entries(GLOSSARY)) {
    assert.ok(text.length >= 8 && text.length <= 120, `${k}: explanation length ${text.length}`)
    assert.match(text, /[。）]$/, `${k}: end the explanation with a full stop`)
    assert.ok(TERM_LABELS[k], `${k} has no display label`)
    assert.equal(termLabel(k), TERM_LABELS[k])
  }
})

test('label → term mapping only points at existing terms', () => {
  for (const [label, k] of Object.entries(LABEL_TERMS)) assert.ok(k in GLOSSARY, `${label} → ${k}`)
  assert.equal(LABEL_TERMS['量比'], 'volumeRatio')
  assert.equal(LABEL_TERMS['PE(TTM)'], 'peTTM')
})

test('termDefinition never repeats the term name (“股债利差：股债利差：…”)', () => {
  assert.deepEqual(termDefinition('erp'), { name: '股债利差', text: GLOSSARY.erp.slice('股债利差：'.length) })
  assert.equal(termDefinition('peTTM').name, '市盈率 PE(TTM)')
  assert.equal(termDefinition('sortino').name, '下跌风险比（Sortino 比率）')
  assert.deepEqual(termDefinition('maxDD'), { name: '最大回撤', text: GLOSSARY.maxDD }, 'a colon inside the sentence is not a name')
  assert.deepEqual(termDefinition('totalRet'), { name: '累计收益', text: GLOSSARY.totalRet })
  for (const k of Object.keys(GLOSSARY)) {
    const { name, text } = termDefinition(k)
    assert.ok(name && text, k)
    assert.ok(!text.startsWith(name), `${k}: definition repeats its name`)
    assert.ok(name.length <= 24, `${k}: name too long`)
  }
})

test('v5-W1 terms: US market rules, crypto derivatives and name prefixes are explained', () => {
  for (const k of ['luld', 'pdt', 'circuitBreaker', 'extendedHours', 'resonance', 'basis', 'longShortRatio', 'dataStale', 'secPrefix']) {
    assert.ok(k in GLOSSARY, `missing ${k}`)
  }
  assert.equal(LABEL_TERMS.LULD, 'luld')
  assert.equal(LABEL_TERMS['多空比'], 'longShortRatio')
  assert.equal(termDefinition('luld').name, 'LULD 涨跌幅限制')
})
