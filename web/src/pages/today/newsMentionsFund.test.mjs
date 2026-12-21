import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { newsMentionsFund } from '../portfolio/portfolioModel.ts'

// v7 W1：前端和 Go（internal/web/home_myday.go）的 newsMentionsFund 跑同一组用例，规则改了两边一起改。
test('newsMentionsFund: shared cases with the Go implementation', () => {
  const doc = JSON.parse(readFileSync(new URL('../../../../internal/web/testdata/news_mentions_fund.json', import.meta.url), 'utf8'))
  assert.ok(doc.cases.length >= 10)
  for (const c of doc.cases) assert.equal(newsMentionsFund(c.title, c.code, c.name), c.want, `${c.title} / ${c.code} ${c.name}`)
})
