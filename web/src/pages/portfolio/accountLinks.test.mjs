import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { resolveHash } from '../../navigationModel.ts'
import { simAccountFromHash, simQuoteHash } from '../../quoteTargets.ts'
import { securityNewsHref } from '../../notifyRules.ts'
import { loadOrderAccount } from '../watch/accountOrders.ts'
import { parseNewsRoute, newsRouteHash } from '../news/newsPageModel.ts'
import { holdingFeed } from './portfolioModel.ts'

const { ReviewTotals } = await import('./ReviewTotals.tsx')
const accounts = [{ id: 1 }, { id: 2 }]
const stock = { code: '600000', kind: 'stock', name: '浦发银行' }
const selected = async href => (await loadOrderAccount(accounts, simAccountFromHash(href), 1, async id => ({ account: { id } })))?.account.id

test('看盘上次用甲户，乙户逐票贡献和交易记录指向同一账户', async () => {
  const result = { items: [{ ...stock, realized: 10, unrealized: 0 }], equity: 110, baseEquity: 100 }
  const html = renderToStaticMarkup(React.createElement(ReviewTotals, { result, accountId: 2 }))
  const href = html.match(/href="([^"]+)"/)[1].replaceAll('&amp;', '&')
  assert.equal(await selected(href), 2)
  assert.equal(href, simQuoteHash(stock, 2))
})

test('乙户持仓动态绕过资讯详情再看盘仍在乙户，普通资讯不指定账户', async () => {
  const now = new Date('2026-12-25T06:00:00Z')
  const [item] = holdingFeed([], [{ id: 'cls:1/2', ts: now.getTime(), title: '公告', codes: ['600000'], importance: 1 }],
    ['600000'], {}, 5, now, 3, [], 2)
  const parse = href => { const r = resolveHash(href); return parseNewsRoute(r.rest, r.query, false) }
  const detail = parse(newsRouteHash(parse(item.newsHref)))
  const link = securityNewsHref(detail.fromCode, detail.id, detail.simAccount)
  assert.equal(await selected(link), 2)
  assert.equal(new URLSearchParams(resolveHash(link).query).get('news'), 'cls:1/2')
  assert.equal(await selected(securityNewsHref('600000', 'one')), 1)
  assert.equal(await selected(securityNewsHref('600000', 'one', parse(item.newsHref + '&simAccount=1').simAccount)), undefined)
})

test('后退按当前历史项恢复账户，指定账户已删时须重选', async () => {
  const { portfolioAccount } = await import('./portfolioModel.ts')
  assert.equal(portfolioAccount(accounts, { portfolioAccount: 2 }), 2)
  assert.equal(portfolioAccount(accounts.slice(0, 1), { portfolioAccount: 2 }), 0)
  assert.equal(portfolioAccount(accounts, null, 2), 2)
  assert.equal(portfolioAccount(accounts, null), 1)
})
