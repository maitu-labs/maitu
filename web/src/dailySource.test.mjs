import './test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { isBeijingShare } from './dailySource.ts'

const { NoBeijingDaily } = await import('./ui/NoBeijingDaily.tsx')

test('北交所代码与后端 ds.IsBeijingShare 同一口径', () => {
  for (const code of ['920121', '920002', '430047', '830799', '870199', '889999']) assert.equal(isBeijingShare(code), true, code)
  for (const code of ['600519', '000001', '688981', '159915', '900901', '921000', '92012', '9201210', '']) assert.equal(isBeijingShare(code), false, code)
})

test('没有北交所日线时直说，并给出导入说明的链接', () => {
  const markup = ReactDOMServer.renderToStaticMarkup(React.createElement(NoBeijingDaily))
  assert.equal(markup.replace(/<[^>]+>/g, ''), '内置数据源没有北交所的历史日线，可以自己导入')
  assert.match(markup, /href="https:\/\/github\.com\/maitu-labs\/maitu\/blob\/main\/docs\/import\.md" target="_blank" rel="noreferrer noopener" class="[^"]*underline/)
})
