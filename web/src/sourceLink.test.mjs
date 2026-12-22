import assert from 'node:assert/strict'
import test from 'node:test'
import { SOURCE_REPO, sourceHref } from './sourceLink.ts'

test('源码链接指到正在运行的提交；没有注入提交号时指到仓库首页', () => {
  const full = '0123456789abcdef0123456789abcdef01234567'
  assert.equal(sourceHref(full), `${SOURCE_REPO}/tree/${full}`)
  assert.equal(sourceHref('abc1234'), `${SOURCE_REPO}/tree/abc1234`)
  for (const commit of ['none', '', null, undefined, '../x', 'abc123?y=1']) assert.equal(sourceHref(commit), SOURCE_REPO)
})
