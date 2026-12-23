// 生成仓库根目录的 THIRD_PARTY_NOTICES：列出真正进入发布产物的第三方组件，并附上许可证原文。
//
// 用法（在仓库根目录，先 pnpm --dir web install；需要联网取 DuckDB 自带组件和 SecLists 的许可证）：
//   node tools/third-party-notices/generate.mjs
//
// 口径：
//   - Go：对每个发布平台、两种引擎分别跑 go list -deps ./cmd/mt，只算真正编译进去的模块（go.mod 里多出来的不算）；
//   - 前端：pnpm licenses list --prod，加上产物里带的 Tailwind 样式、Vite / Rolldown 运行时代码和两个字体；
//   - 嵌入的数据：常见口令表（internal/web/common_passwords.txt）取自 SecLists，联网取它的许可证；
//   - DuckDB：只有带 DuckDB 的构建才有，它静态链接的组件按 DUCKDB_TAG 从 DuckDB 仓库取许可证。
//     升级 duckdb-go 时同步改 DUCKDB_TAG（对应关系见 duckdb-go-bindings 的 README），并核对下面的组件表。
// 遇到不在 COMPATIBLE 里的许可证会列在最后并以退出码 1 结束，需要人工判断。
import { execFile, execFileSync } from 'node:child_process'
import { readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { promisify } from 'node:util'

const DUCKDB_TAG = 'v1.4.5'
const OUT = 'THIRD_PARTY_NOTICES'

// 可以和 AGPL-3.0 的代码合在一起发布的许可证（依据 FSF 的许可证列表）。
const COMPATIBLE = new Set(['MIT', 'ISC', '0BSD', 'BSD-2-Clause', 'BSD-3-Clause', 'Apache-2.0', 'Unicode-DFS-2016', 'OFL-1.1', 'BSL-1.0', 'MIT AND Apache-2.0', 'MIT AND BSD-3-Clause'])
// 已知不兼容：只在不对外发布的 DuckDB 镜像里有（2026-12-22 决定）。只放行这里列出的，新出现的照样报错。
const KNOWN_ISSUES = new Set(['DuckDB / TPC-H 数据生成器', 'DuckDB / TPC-DS 数据生成器'])

const run = (cmd, args, env = {}) => execFileSync(cmd, args, { encoding: 'utf8', env: { ...process.env, ...env }, maxBuffer: 64 << 20, shell: cmd === 'pnpm' })
const read = (path) => readFileSync(path, 'utf8').replaceAll('\r\n', '\n').trim()

/** 按许可证原文的特征句识别类型；认不出来返回“未识别”，不猜。 */
function detect(text) {
  const t = text.replace(/\s+/g, ' ')
  if (/Apache License,? Version 2\.0/i.test(t) && /MIT License|Permission is hereby granted, free of charge/i.test(t)) return 'MIT AND Apache-2.0'
  if (/Apache License Version 2\.0/i.test(t)) return 'Apache-2.0'
  if (/Permission is hereby granted, free of charge/i.test(t)) return 'MIT'
  if (/Permission to use, copy, modify, and\/or distribute this software/i.test(t)) return /provided that the above copyright notice/i.test(t) ? 'ISC' : '0BSD'
  if (/Redistribution and use in source and binary forms/i.test(t)) return /Neither the names? /i.test(t) ? 'BSD-3-Clause' : 'BSD-2-Clause'
  return '未识别'
}

const items = [] // { name, version, license, where, texts: [] }

// ---- Go 模块 ----
const goroot = run('go', ['env', 'GOROOT']).trim()
items.push({ name: 'Go 标准库与运行时', version: run('go', ['env', 'GOVERSION']).trim(), license: 'BSD-3-Clause', where: '全部', texts: [read(join(goroot, 'LICENSE'))] })
const targets = [
  ['0', 'linux', 'amd64'], ['0', 'linux', 'arm64'], ['0', 'windows', 'amd64'], ['0', 'darwin', 'arm64'],
  ['1', 'linux', 'amd64'], ['1', 'linux', 'arm64'],
]
const mods = new Map()
const listed = await Promise.all(targets.map(async ([cgo, os, arch]) => {
  const args = ['list', '-deps', '-f', '{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}', './cmd/mt']
  const { stdout } = await promisify(execFile)('go', args, { env: { ...process.env, CGO_ENABLED: cgo, GOOS: os, GOARCH: arch }, maxBuffer: 64 << 20 })
  return [cgo, stdout]
}))
for (const [cgo, out] of listed) {
  for (const line of new Set(out.split('\n').filter(Boolean))) {
    const [path, version, dir] = line.split('\t')
    const mod = mods.get(path) ?? { path, version, dir, builds: new Set() }
    mod.builds.add(cgo)
    mods.set(path, mod)
  }
}
for (const mod of [...mods.values()].sort((a, b) => a.path.localeCompare(b.path))) {
  // 只取许可证与版权声明；LICENSE-LOGO 是图片出处，LICENSE-SQLITE_VEC 对应没有用到的子包。
  const files = readdirSync(mod.dir).filter((f) => /^(LICEN[CS]E|COPYING|NOTICE)/i.test(f) && !/LOGO|SQLITE_VEC|3RD-PARTY/i.test(f) && !f.endsWith('.go')).sort()
  if (mod.path === 'modernc.org/libc') files.push('LICENSE-3RD-PARTY.md') // 内含由 musl libc 翻译来的代码
  const texts = files.map((f) => read(join(mod.dir, f)))
  items.push({ name: mod.path, version: mod.version, license: detect(texts[0] ?? ''), where: mod.builds.has('0') ? '全部' : '仅 DuckDB 版', texts })
}

// ---- 前端 ----
const pkgText = (dir) => {
  const files = readdirSync(dir).filter((f) => /^(LICEN[CS]E|NOTICE|CopyrightNotice)/i.test(f) && statSync(join(dir, f)).isFile()).sort()
  return files.map((f) => read(join(dir, f)))
}
const web = JSON.parse(run('pnpm', ['--dir', 'web', 'licenses', 'list', '--prod', '--json']))
const webItems = Object.entries(web).flatMap(([license, list]) => list.map((p) => ({ name: p.name, version: p.versions.join(', '), license, where: '前端', texts: pkgText(p.paths[0]) })))
const echarts = webItems.find((p) => p.name === 'echarts')
echarts.texts.push(read('web/node_modules/echarts/licenses/LICENSE-d3'))
for (const p of webItems) {
  // fancy-canvas 的 npm 包没有附许可证文件，按 package.json 声明的 MIT 写明出处。
  if (p.texts.length === 0) p.texts.push(`npm 包没有附许可证文件，package.json 声明为 ${p.license}。来源：https://www.npmjs.com/package/${p.name}`)
}
const pkgVersion = (dir) => JSON.parse(read(join(dir, 'package.json'))).version
const rolldown = join('web/node_modules/.pnpm/node_modules/rolldown')
webItems.push({ name: 'tailwindcss（生成的样式）', version: pkgVersion('web/node_modules/tailwindcss'), license: 'MIT', where: '前端', texts: pkgText('web/node_modules/tailwindcss') })
webItems.push({ name: 'vite（按需加载的运行时代码）', version: pkgVersion('web/node_modules/vite'), license: 'MIT', where: '前端', texts: [read('web/node_modules/vite/LICENSE.md').split('\n# Licenses of bundled dependencies')[0].trim()] })
webItems.push({ name: 'rolldown（模块运行时代码）', version: pkgVersion(rolldown), license: 'MIT', where: '前端', texts: [read(join(rolldown, 'LICENSE'))] })
webItems.push({ name: 'Inter 字体', version: '-', license: 'OFL-1.1', where: '前端', texts: [read('web/public/fonts/OFL-Inter.txt')] })
webItems.push({ name: 'JetBrains Mono 字体', version: '-', license: 'OFL-1.1', where: '前端', texts: [read('web/public/fonts/OFL-JetBrainsMono.txt')] })
items.push(...webItems.sort((a, b) => a.name.localeCompare(b.name)))

// ---- DuckDB 静态链接的组件 ----
const duck = [
  ['ICU（排序规则与时区）', 'Unicode-DFS-2016', 'extension/icu/third_party/icu/LICENSE'],
  ['jemalloc', 'BSD-2-Clause', 'extension/jemalloc/jemalloc/LICENSE'],
  ['ALP', 'MIT', 'src/include/duckdb/storage/compression/alp/algorithm/LICENSE'],
  ['brotli', 'MIT', 'third_party/brotli/LICENSE'],
  ['concurrentqueue', 'BSD-2-Clause', 'third_party/concurrentqueue/LICENSE'],
  ['fast_float', 'MIT', 'third_party/fast_float/LICENSE'],
  ['FastPFor', 'Apache-2.0', 'third_party/fastpforlib/LICENSE'],
  ['fmt', 'MIT', 'third_party/fmt/LICENSE'],
  ['FSST', 'MIT', 'third_party/fsst/LICENSE'],
  ['cpp-httplib', 'MIT', 'third_party/httplib/LICENSE'],
  ['HyperLogLog（Art.sy、Redis）', 'MIT AND BSD-3-Clause', 'third_party/hyperloglog/LICENSE'],
  ['jaro_winkler', 'MIT', 'third_party/jaro_winkler/LICENSE'],
  ['libpg_query', 'BSD-3-Clause', 'third_party/libpg_query/LICENSE'],
  ['LZ4', 'BSD-2-Clause', 'third_party/lz4/LICENSE'],
  ['Mbed TLS', 'Apache-2.0', 'third_party/mbedtls/LICENSE'],
  ['miniz', 'MIT', 'third_party/miniz/LICENSE'],
  ['Parquet 格式定义', 'Apache-2.0', 'third_party/parquet/LICENSE'],
  ['PCG', 'MIT', 'third_party/pcg/LICENSE'],
  ['pdqsort', 'BSD-3-Clause', 'third_party/pdqsort/LICENSE'],
  ['RE2', 'BSD-3-Clause', 'third_party/re2/LICENSE'],
  ['ska_sort', 'BSL-1.0', 'third_party/ska_sort/LICENSE'],
  ['skiplist', 'MIT', 'third_party/skiplist/LICENSE'],
  ['Snappy', 'BSD-3-Clause', 'third_party/snappy/LICENSE'],
  ['t-digest', 'Apache-2.0', 'third_party/tdigest/LICENSE', 'third_party/tdigest/NOTICES'],
  ['Apache Thrift', 'Apache-2.0', 'third_party/thrift/thrift/LICENSE'],
  ['utf8proc', 'MIT', 'third_party/utf8proc/LICENSE'],
  ['vergesort', 'MIT', 'third_party/vergesort/LICENSE'],
  ['yyjson', 'MIT', 'third_party/yyjson/LICENSE'],
  ['Zstandard', 'BSD-3-Clause', 'third_party/zstd/LICENSE'],
  ['TPC-H 数据生成器', 'TPC EULA', 'extension/tpch/dbgen/LICENSE'],
  ['TPC-DS 数据生成器', 'TPC 保留全部权利', 'extension/tpcds/dsdgen/dsdgen-c/address.cpp'],
]
const fetchText = async (path, repo = `duckdb/duckdb/${DUCKDB_TAG}`) => {
  const res = await fetch(`https://raw.githubusercontent.com/${repo}/${path}`)
  if (!res.ok) throw new Error(`${path}: HTTP ${res.status}`)
  const text = (await res.text()).replaceAll('\r\n', '\n').trim()
  return path.endsWith('.cpp') ? text.slice(0, text.indexOf('*/') + 2) : text // TPC-DS 的声明写在每个源文件开头
}
items.push({ name: 'SecLists（常见口令表，有删改）', version: '-', license: 'MIT', where: '全部', texts: [await fetchText('LICENSE', 'danielmiessler/SecLists/master')] })
items.push(...await Promise.all(duck.map(async ([name, license, ...paths]) => {
  const texts = await Promise.all(paths.map((path) => fetchText(path)))
  const found = detect(texts[0])
  if (found !== '未识别' && !found.includes(license)) console.warn(`核对：DuckDB / ${name} 表里写 ${license}，原文像 ${found}`)
  return { name: `DuckDB / ${name}`, version: `随 DuckDB ${DUCKDB_TAG}`, license, where: '仅 DuckDB 版', texts }
})))

// ---- 输出 ----
const line = '='.repeat(80)
const pad = (s, n) => s + ' '.repeat(Math.max(1, n - [...s].reduce((w, c) => w + (c.charCodeAt(0) > 255 ? 2 : 1), 0)))
const seen = new Map() // 原文相同的只印一次
const body = items.map((it, i) => {
  const texts = it.texts.map((text) => {
    const first = seen.get(text)
    if (first) return `（许可证原文与第 ${first} 项相同）`
    seen.set(text, i + 1)
    return text
  })
  return `${line}\n${i + 1}. ${it.name} ${it.version}\n许可证：${it.license}　用在：${it.where}\n${line}\n\n${texts.join('\n\n----\n\n')}\n`
})
const doc = `脉图投研 Maitu：第三方组件与许可证

Copyright (C) 2026 Maitu Labs
本项目自己的代码按 AGPL-3.0 发布（仅此版本，AGPL-3.0-only），见 LICENSE。发布的程序和镜像里还包含
下列第三方组件，它们各自按自己的许可证授权，版权归各自的作者。

由 tools/third-party-notices/generate.mjs 生成，不要手工修改。
正式发布的单文件程序和镜像（:latest、:vX.Y.Z）只含标“全部”和“前端”的组件，都可以和 AGPL-3.0 的代码一起发布。

标“仅 DuckDB 版”的组件只在 CGO_ENABLED=1 的构建里有，也就是项目自己测试机用的镜像（:main、:sha-*、:pr-*），
它不是正式发布产物，但放在公开的镜像仓库里，任何人都能拉取；拉取或使用前请先确认能接受下面的条款。
请特别注意其中的 TPC-H、TPC-DS 数据生成器：它们随 DuckDB 的预编译库静态链接进来，
本项目没有使用。TPC-H 部分适用 TPC 最终用户许可协议 2.2 版，它不是开源许可证，和 AGPL-3.0 不兼容，主要限制有：
  - 再分发时必须沿用并附上该协议全文，标明 “THE TPC SOFTWARE IS AVAILABLE WITHOUT CHARGE FROM TPC.”，不得收费；
  - 公开用它得出的性能结果有限制；
  - TPC 保留全部权利，违反协议时可以终止授权。
TPC-DS 部分的源文件只写明 TPC 保留全部权利，没有给出许可条款。两者原文都附在后面。
以上是摘要，以原文为准。

镜像的基础层是 distroless（Debian），其中系统文件的许可证在镜像的 /usr/share/doc 下。

${pad('组件', 52)}${pad('版本', 44)}${pad('许可证', 22)}用在
${items.map((it) => `${pad(it.name, 52)}${pad(it.version, 44)}${pad(it.license, 22)}${it.where}`).join('\n')}

移植或参考的项目：
  simonlin1212/a-stock-data，Apache-2.0，https://github.com/simonlin1212/a-stock-data
  筹码分布算法（internal/indicator/cyq.go）由它的 Python 版本移植为 Go；公开数据接口的用法参考了它的说明。
  Apache-2.0 全文见下面 echarts 一项。

${body.join('\n')}`
writeFileSync(OUT, doc)

const bad = items.filter((it) => !COMPATIBLE.has(it.license))
const missing = items.filter((it) => it.texts.length === 0)
console.log(`${OUT}：${items.length} 个组件，${(doc.length / 1024).toFixed(0)} KB`)
for (const it of bad) console.log(`需要人工判断：${it.name}（${it.license}）${KNOWN_ISSUES.has(it.name) ? '，已登记' : ''}`)
for (const it of missing) console.log(`没有找到许可证原文：${it.name}`)
if (missing.length || bad.some((it) => !KNOWN_ISSUES.has(it.name))) process.exitCode = 1
