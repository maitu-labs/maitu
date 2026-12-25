import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { SOURCE_REPO, feedbackHref, sourceHref, versionText } from './sourceLink.ts'

test('主程序版本查询只在打开系统菜单时触发，插件页只检查插件', () => {
  const menu = readFileSync(new URL('./ui/TopNav.tsx', import.meta.url), 'utf8')
  const plugins = readFileSync(new URL('./pages/plugins/Plugins.tsx', import.meta.url), 'utf8')
  assert.match(menu, /if \(!open\) return[^}]*versionApi\.check\(\)/)
  assert.match(plugins, /api\.refreshPluginSources\(/)
  assert.doesNotMatch(plugins, /versionApi\.check|\/api\/version\/check/)
})

test('源码链接指到正在运行的提交；没有注入提交号时指到仓库首页', () => {
  const full = '0123456789abcdef0123456789abcdef01234567'
  assert.equal(sourceHref(full), `${SOURCE_REPO}/tree/${full}`)
  assert.equal(sourceHref('abc1234'), `${SOURCE_REPO}/tree/abc1234`)
  for (const commit of ['none', '', null, undefined, '../x', 'abc123?y=1']) assert.equal(sourceHref(commit), SOURCE_REPO)
})

test('反馈链接只带问题模板和版本号，不带别的', () => {
  const url = new URL(feedbackHref('v1.0.0', '0123456789abcdef'))
  assert.equal(url.origin + url.pathname, `${SOURCE_REPO}/issues/new`)
  assert.deepEqual([...url.searchParams], [['template', 'bug.yml'], ['version', 'v1.0.0 · 0123456']])
  assert.equal(new URL(feedbackHref('dev', 'none')).searchParams.get('version'), 'dev')
  assert.equal(versionText('v1.0.0'), 'v1.0.0')
})

test('反馈链接用到的模板存在，并且有版本这一栏', () => {
  for (const name of ['bug.yml', 'feature.yml']) {
    const form = readFileSync(new URL(`../../.github/ISSUE_TEMPLATE/${name}`, import.meta.url), 'utf8')
    assert.match(form, /^    id: version$/m, name)
  }
})
