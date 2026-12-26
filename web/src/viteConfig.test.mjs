import assert from 'node:assert/strict'
import test from 'node:test'
import config from '../vite.config.ts'

// ECharts 需保持单一分块：历史上的内部 code splitting 会打乱 echarts 模块的构造顺序（见 AGENTS.md 完整门禁）。
test('build keeps ECharts whole in one top-priority chunk', () => {
  const build = config.build ?? {}
  assert.equal(build.outDir, '../internal/webui/dist')
  assert.ok(build.chunkSizeWarningLimit >= 700, 'the single ECharts chunk (~668 kB) must not trigger a build warning')
  const { codeSplitting, manualChunks, advancedChunks } = build.rolldownOptions.output
  assert.equal(manualChunks, undefined)
  assert.equal(advancedChunks, undefined)
  for (const key of ['maxSize', 'minSize', 'maxModuleSize', 'minModuleSize', 'includeDependenciesRecursively']) assert.equal(codeSplitting[key], undefined, key)
  const ids = ['echarts/core.js', 'zrender/lib/zrender.js', 'tslib/tslib.es6.js'].map((file) => `/repo/web/node_modules/.pnpm/x/node_modules/${file}`)
  ids.push('/repo/web/src/echarts.ts')
  const owners = codeSplitting.groups.filter((group) => ids.some((id) => group.test(id)) && group.name === 'echarts')
  assert.equal(owners.length, 1)
  const [echarts] = owners
  assert.ok(ids.every((id) => echarts.test(id)))
  assert.ok(codeSplitting.groups.every((group) => group === echarts || group.priority < echarts.priority), '别的分块不能先把 echarts 的模块收走')
  assert.deepEqual(Object.keys(echarts).sort(), ['name', 'priority', 'test'], '不设任何大小上限或按入口细分')
})
