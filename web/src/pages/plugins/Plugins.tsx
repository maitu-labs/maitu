import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowRight,
  ArrowUpCircle,
  Blocks,
  CheckCircle2,
  Coins,
  Database,
  Download,
  FolderGit2,
  Globe,
  History,
  Layers,
  Play,
  Plus,
  Power,
  RefreshCw,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  Terminal,
  Trash2,
  X,
} from 'lucide-react'
import { api, ApiError, type PluginInfo, type PluginSource } from '../../api'
import { versionApi } from '../../api/endpoints'
import { bjDateTime } from '../../fmt'
import { useConfirm, useToast } from '../../ui/Feedback'
import { Modal } from '../../ui/Modal'
import { pageHref } from '../../navigationModel'
import { EmptyState, ErrorState } from '../../ui/StateViews'
import { invalidateUSStatus } from '../../hooks/useUSMarket'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip, SourceTip } from '../../ui/Term'
import { defaultVersion, needsUnsignedConfirm, pluginEntry, pluginProcessError, pluginStateTag, signatureBadge, sourceTrustText, versionActions, versionLabel } from './pluginTrustModel'
import { PageHeader } from '../../ui/PageHeader'
import { pluginUpgradeHint } from './pluginUpgradeHint' // v8-G3b
import { hashHref, plainError } from '../../ui/stateViewsModel'

type CenterTab = 'market' | 'installed' | 'sources'
type TestResult = { busy: boolean; text?: string; error?: string }
// 安装对话框的用途：安装 / 升级 / 安装指定版本 / 回滚到上一个版本。
type InstallMode = 'install' | 'version' | 'rollback'
type InstallTarget = { plugin: PluginInfo; mode: InstallMode }

const CATEGORY_FILTER = [
  { key: 'all', label: '全部插件' },
  { key: 'cn_market', label: 'A 股与基金数据源' },
  { key: 'global', label: '加密与预测市场' },
  { key: 'notify', label: '消息推送渠道' },
  { key: 'custom', label: '自定义与扩展' },
] as const

const RUNTIME_BADGE: Record<string, { text: string; cls: string }> = {
  go: { text: 'Go 原生进程', cls: 'tag-cold' },
  python: { text: 'Python 插件', cls: 'tag-warn' },
  binary: { text: '独立子进程', cls: 'tag-muted' },
}

export default function Plugins() {
  const [tab, setTab] = useState<CenterTab>('market')
  const [items, setItems] = useState<PluginInfo[]>([])
  const [sources, setSources] = useState<PluginSource[]>([])
  const [modules, setModules] = useState<Record<string, boolean>>({})
  const [cat, setCat] = useState<string>('all')
  const [q, setQ] = useState('')
  const [loading, setLoading] = useState(true)
  const [busyId, setBusyId] = useState<string>('')
  const [refreshingSrc, setRefreshingSrc] = useState(false)
  const [error, setError] = useState('')
  const [tests, setTests] = useState<Record<string, TestResult>>({})
  const [configModal, setConfigModal] = useState<PluginInfo | null>(null)
  const [installModal, setInstallModal] = useState<InstallTarget | null>(null)
  const [logModal, setLogModal] = useState<PluginInfo | null>(null)

  // 新增插件源表单
  const [srcName, setSrcName] = useState('')
  const [srcURL, setSrcURL] = useState('')
  // v4 P16：空状态“去添加插件源”跳到插件源管理并把光标放进地址框。
  const srcURLInput = useRef<HTMLInputElement>(null)
  const openAddSource = useCallback(() => {
    setTab('sources')
    window.setTimeout(() => { srcURLInput.current?.scrollIntoView({ block: 'center' }); srcURLInput.current?.focus() }, 60)
  }, [])
  const [srcPassword, setSrcPassword] = useState('')
  const [srcPubkey, setSrcPubkey] = useState('')
  const [addingSrc, setAddingSrc] = useState(false)

  const confirm = useConfirm()
  const toast = useToast()

  const load = useCallback(() => {
    setLoading(true)
    setError('')
    api
      .pluginsCatalog()
      .then((res) => {
        setItems(res.items ?? [])
        setSources(res.sources ?? [])
        setModules(res.modules ?? {})
      })
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false))
    invalidateUSStatus() // 装、卸、启停插件后美股入口随之出现或消失
  }, [])

  useEffect(() => {
    load()
  }, [load])

  const notifyModulesChanged = (next: Record<string, boolean>) => {
    setModules(next)
    window.dispatchEvent(new CustomEvent('mt-modules-changed', { detail: next }))
  }

  const install = async (target: InstallTarget, password: string, opts: { version?: string; allowUnsigned?: boolean }) => {
    const p = target.plugin
    setBusyId(p.id)
    setError('')
    try {
      if (target.mode === 'rollback') {
        await api.rollbackPlugin(p.kind, p.name, password)
        toast.success(`已把「${p.label}」${versionActions(p).rollback?.verb ?? '回滚'}到 v${p.previousVersion}`)
      } else {
        await api.installPlugin(p.sourceId ?? '', p.id, password, opts)
        const ver = opts.version ? ` v${opts.version}` : ''
        toast.success(`${p.installed ? '已切换' : '已安装并启用'}插件「${p.label}」${ver}`)
      }
      const latestMods = await api.uiModules().catch(() => modules)
      notifyModulesChanged(latestMods)
      setInstallModal(null)
      load()
    } catch (e) {
      // 失败原因（例如健康检查未通过、留在旧版本）也会显示在插件卡片上。
      load()
      throw e
    } finally {
      setBusyId('')
    }
  }

  const uninstall = async (p: PluginInfo) => {
    const ok = await confirm({
      title: '卸载插件',
      message: `确定卸载插件「${p.label}」吗？卸载将停止其独立子进程并删除插件目录（已入库的历史市场数据会安全保留，后续可随时从插件市场重新安装）。`,
      confirmText: '确认卸载',
      danger: true,
    })
    if (!ok) return
    setBusyId(p.id)
    try {
      await api.uninstallPlugin(p.kind, p.name)
      toast.success(`已卸载插件「${p.label}」`)
      load()
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusyId('')
    }
  }

  const togglePluginEnabled = async (p: PluginInfo) => {
    setBusyId(p.id)
    try {
      await api.savePlugin(p.kind, p.name, { enabled: !p.enabled, config: {} })
      toast.success(`${!p.enabled ? '已启用' : '已停用'}插件「${p.label}」`)
      const latestMods = await api.uiModules().catch(() => modules)
      notifyModulesChanged(latestMods)
      load()
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusyId('')
    }
  }

  const testPlugin = async (p: PluginInfo) => {
    setTests((t) => ({ ...t, [p.id]: { busy: true } }))
    try {
      const r = await api.testPlugin(p.kind, p.name)
      const text = `${r.target}：成功获取 ${r.count} 条记录，耗时 ${r.elapsedMs} ms`
      setTests((t) => ({ ...t, [p.id]: { busy: false, text: r.error ? undefined : text, error: r.error } }))
    } catch (e) {
      setTests((t) => ({ ...t, [p.id]: { busy: false, error: e instanceof Error ? e.message : String(e) } }))
    }
    load()
  }

  const addSource = async () => {
    if (!srcURL.trim() || !srcPassword) return
    const password = srcPassword
    setSrcPassword('')
    setAddingSrc(true)
    setError('')
    try {
      const s = await api.addPluginSource(srcName.trim(), srcURL.trim(), password, srcPubkey.trim())
      setSrcName('')
      setSrcURL('')
      setSrcPubkey('')
      toast.success(`已添加插件源「${s.name}」`)
      load()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setAddingSrc(false)
    }
  }

  const refreshSources = async (id = '') => {
    if (!id) void versionApi.check()
    setRefreshingSrc(true)
    try {
      await api.refreshPluginSources(id)
      toast.success('已检查更新：插件源索引已同步并验签')
      load()
    } catch (e) {
      // 部分插件源失败（例如官方源尚未发布）时，其余源已经更新，照样刷新列表。
      toast.error(e instanceof ApiError ? e.message : String(e))
      load()
    } finally {
      setRefreshingSrc(false)
    }
  }

  const removeSource = async (s: PluginSource) => {
    const ok = await confirm({
      title: '移除第三方插件源',
      message: `确认移除插件源「${s.name}」？（已安装的插件不受影响）`,
      confirmText: '确认移除',
      danger: true,
    })
    if (!ok) return
    try {
      await api.removePluginSource(s.id)
      toast.success(`已移除插件源「${s.name}」`)
      load()
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : String(e))
    }
  }

  const installedCount = items.filter((x) => x.installed).length
  const updatableCount = items.filter((x) => x.installed && x.updateAvailable).length

  const filteredItems = useMemo(() => {
    const kw = q.trim().toLowerCase()
    return items.filter((p) => {
      if (tab === 'installed' && !p.installed) return false
      if (cat !== 'all') {
        const raw = p.category || ''
        let norm = raw
        if (raw === 'a_share' || raw === 'fund') norm = 'cn_market'
        else if (raw === 'crypto' || raw === 'predict') norm = 'global'
        else if (raw === 'example') norm = 'custom'
        else if (!norm) {
          norm =
            p.kind === 'notifier'
              ? 'notify'
              : p.kind === 'crypto_source' || p.kind === 'prediction_source'
                ? 'global'
                : 'cn_market'
        }
        if (norm !== cat) return false
      }
      if (kw) {
        const hay = `${p.label} ${p.name} ${p.description ?? ''} ${(p.tags ?? []).join(' ')}`.toLowerCase()
        if (!hay.includes(kw)) return false
      }
      return true
    })
  }, [items, tab, cat, q])

  return (
    <div className="page">
      {/* v5 W10（方案 6.8）：标题下的长句（签名、SHA256、健康检查）收进标题旁 ⓘ；过时的“系统设置 → 账户”说法删掉，模块开关入口在右侧。 */}
      <PageHeader title="插件" page="plugins" actions={<>
        <a className="btn btn-ghost no-underline" href={pageHref('settings', { tab: 'modules' })}>功能模块开关</a>
        <button type="button" className="btn" disabled={refreshingSrc} onClick={() => refreshSources()}>
          <RefreshCw className={`h-3.5 w-3.5 ${refreshingSrc ? 'animate-spin' : ''}`} />
          {refreshingSrc ? '检查中…' : '检查更新'}
        </button>
      </>} />

      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}

      {/* 4 大工作区 Tab */}
      <div className="tabs-bar" role="tablist">
        <button type="button" role="tab" aria-selected={tab === 'market'} className={`tab-btn ${tab === 'market' ? 'on' : ''}`} onClick={() => setTab('market')}>
          <Blocks className="h-4 w-4" />
          插件市场
          <span className="tag tag-muted">{items.length}</span>
        </button>
        <button type="button" role="tab" aria-selected={tab === 'installed'} className={`tab-btn ${tab === 'installed' ? 'on' : ''}`} onClick={() => setTab('installed')}>
          <CheckCircle2 className="h-4 w-4" />
          已安装插件
          <span className="tag tag-ok">{installedCount}</span>
          {updatableCount > 0 && <span className="tag tag-warn">{updatableCount} 可更新</span>}
        </button>
        <button type="button" role="tab" aria-selected={tab === 'sources'} className={`tab-btn ${tab === 'sources' ? 'on' : ''}`} onClick={() => setTab('sources')}>
          <FolderGit2 className="h-4 w-4" />
          插件源管理
          <span className="tag tag-muted">{sources.length}</span>
        </button>
      </div>

      {/* Tab 1 & 2: 插件市场 / 已安装卡片网格 */}
      {(tab === 'market' || tab === 'installed') && (
        <div className="space-y-4" data-ux-block="plugin-market">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <HelpTip helpKey="plugin-market" label="插件市场" />
            <div className="seg flex-wrap">
              {CATEGORY_FILTER.map((c) => (
                <button key={c.key} type="button" className={cat === c.key ? 'on' : ''} onClick={() => setCat(c.key)}>
                  {c.label}
                </button>
              ))}
            </div>
            <div className="relative w-full sm:w-64">
              <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
              <input
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="搜索插件名称或标签…"
                aria-label="搜索插件"
                className="h-8.5 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] pr-8 pl-9 text-xs text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:outline-none"
              />
              {q && (
                <button
                  type="button"
                  onClick={() => setQ('')}
                  aria-label="清空搜索"
                  className="absolute top-1/2 right-2.5 -translate-y-1/2 text-[var(--ink-3)] hover:text-[var(--ink)]"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          </div>

          {loading ? (
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
              {[1, 2, 3, 4, 5, 6].map((i) => (
                <div key={i} className="h-48 animate-pulse rounded-xl border border-[var(--line)] bg-[var(--panel)]" />
              ))}
            </div>
          ) : filteredItems.length === 0 ? (
            items.length === 0
              ? sources.length === 0
                // v4 P16（方案 2.7）：说清为什么是 0、下一步做什么。
                ? <EmptyState className="panel" title="还没有添加插件源，所以这里是空的" hint="核心数据源已内置，不装插件也能用；添加插件源后，这里会列出它提供的插件。" action={{ label: '去添加插件源', onClick: openAddSource }} />
                : <EmptyState className="panel" title="插件源里还没有可安装的插件" hint="点右上角“检查更新”拉取并验签官方索引，或在插件源管理里添加第三方源。" action={{ label: '检查更新', onClick: () => { void refreshSources() } }} />
              : <EmptyState className="panel" title="没有匹配的插件" hint="换个关键词，或看全部分类。" action={{ label: '清除筛选', onClick: () => { setQ(''); setCat('all') } }} />
          ) : (
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
              {filteredItems.map((p) => {
                const rt = RUNTIME_BADGE[p.runtime ?? 'binary'] ?? RUNTIME_BADGE.binary
                const isBusy = busyId === p.id
                const tRes = tests[p.id]
                const sig = signatureBadge(p.signature)
                const otherVersions = (p.versions ?? []).filter((v) => v.compatible && v.version !== p.version).length > 0
                const verActs = versionActions(p)
                const stateTag = pluginStateTag(p)
                const procErr = pluginProcessError(p.process)
                const entry = pluginEntry(p)

                return (
                  <article
                    key={p.id}
                    data-ux-block="plugin-card"
                    data-plugin={p.id}
                    className={`panel flex flex-col justify-between p-5 transition-colors hover:border-[var(--line-strong)] ${
                      p.installed && !p.enabled ? 'opacity-70' : ''
                    }`}
                  >
                    <div className="space-y-3">
                      {/* 卡片头：图标 + 名称 + 状态徽章 */}
                      <div className="flex items-start justify-between gap-3">
                        <div className="flex items-center gap-3">
                          <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-[var(--line)] bg-[var(--bg-subtle)] text-[var(--accent)]">
                            {p.kind === 'crypto_source' || p.kind === 'prediction_source' ? (
                              <Coins className="h-5 w-5" />
                            ) : p.kind === 'notifier' ? (
                              <Globe className="h-5 w-5" />
                            ) : (
                              <Database className="h-5 w-5" />
                            )}
                          </span>
                          <div className="min-w-0">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <strong className="truncate text-sm font-semibold text-[var(--ink)]">{p.label}</strong>
                              <span className="mono text-[11px] text-[var(--ink-3)]">v{p.version}</span>
                            </div>
                            <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-[var(--ink-3)]">
                              <span>{p.kindLabel}</span>
                              <span>·</span>
                              <span>{p.sourceName || '官方源'}</span>
                            </div>
                          </div>
                        </div>

                        {p.installed ? (
                          <span className={`tag shrink-0 ${stateTag.cls}`} title={stateTag.title}>
                            {stateTag.text}
                          </span>
                        ) : (
                          <span className="tag tag-muted shrink-0">未安装</span>
                        )}
                      </div>

                      {/* 描述 */}
                      <p className="m-0 line-clamp-2 min-h-[36px] text-xs leading-relaxed text-[var(--ink-2)]">
                        {p.description || '符合标准协议的可插拔独立子进程插件。'}
                      </p>

                      {/* 运行时与能力标签 */}
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className={`tag ${rt.cls}`}>{rt.text}</span>
                        {sig && (
                          <span className={`tag ${sig.cls}`} title={sig.title}>
                            <ShieldCheck className="h-3 w-3" />
                            {sig.text}
                          </span>
                        )}
                        {p.recommended && <span className="tag tag-ok">官方推荐</span>}
                        {(p.tags ?? []).slice(0, 3).map((tg) => (
                          <span key={tg} className="tag tag-muted">
                            {tg}
                          </span>
                        ))}
                      </div>

                      {/* 测试结果反馈 */}
                      {tRes && !tRes.busy && (
                        <div
                          className={`rounded-lg px-3 py-1.5 text-xs ${
                            tRes.error
                              ? 'border border-[var(--bad)]/30 bg-[var(--bad)]/10 text-[var(--bad)]'
                              : 'border border-[var(--ok)]/30 bg-[var(--ok)]/10 text-[var(--ok)]'
                          }`}
                        >
                          {tRes.error ? <PlainErrorText lead="连接异常" error={tRes.error} /> : tRes.text}
                        </div>
                      )}
                      {pluginUpgradeHint(p) && <div className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-3 py-1.5 text-xs text-[var(--ink-2)]" data-ux-block="plugin-upgrade-hint">{pluginUpgradeHint(p)}</div>}
                      {p.installed && p.enabled && p.setup && (
                        <div className="flex items-start justify-between gap-2 rounded-lg border border-[var(--warn)]/30 bg-[var(--warn)]/10 px-3 py-1.5 text-xs text-[var(--ink)]" data-ux-block="plugin-setup">
                          <span className="min-w-0">{p.setup.replace(/[。.]\s*$/, '')}。没填好之前，这个插件提供的模块都不显示。</span>
                          {p.editable && (p.config ?? []).length > 0 && (
                            <button type="button" className="btn btn-ghost h-6 shrink-0 px-2 text-xs" onClick={() => setConfigModal(p)}>去填写</button>
                          )}
                        </div>
                      )}
                      {p.lastError && (
                        <div className="rounded-lg border border-[var(--warn)]/30 bg-[var(--warn)]/10 px-3 py-1.5 text-xs text-[var(--warn)]">
                          <PlainErrorText lead="上次安装或回滚没有成功" error={p.lastError} />
                        </div>
                      )}
                      {!p.installed && p.incompatible && (
                        <div className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-3 py-1.5 text-xs text-[var(--ink-2)]">
                          暂时装不了：{p.incompatible}
                        </div>
                      )}
                      {procErr && (
                        <div className="rounded-lg border border-[var(--bad)]/30 bg-[var(--bad)]/10 px-3 py-1.5 text-xs text-[var(--bad)]" data-plugin-error="">
                          <HoverTip tip={<SourceTip label="原始错误" value={procErr.raw} asOf={procErr.at ? bjDateTime(procErr.at) : undefined} />}>{procErr.text}</HoverTip>
                        </div>
                      )}
                    </div>

                    {/* v5 W10（D1）：装好的插件给一个“打开 …”主按钮，点 1 次直达它提供的页面（静态映射，见 pluginTrustModel.ts）。 */}
                    {entry && (
                      <a className="btn btn-primary mt-4 w-full justify-center no-underline" href={hashHref(entry.href)} data-plugin-entry="">
                        {entry.label}
                        <ArrowRight className="h-3.5 w-3.5" aria-hidden />
                      </a>
                    )}

                    {/* 底部操作栏 */}
                    <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-3.5">
                      {!p.installed ? (
                        <button
                          type="button"
                          className="btn btn-primary w-full justify-center"
                          disabled={isBusy || !!p.incompatible}
                          onClick={() => setInstallModal({ plugin: p, mode: 'install' })}
                        >
                          <Download className="h-3.5 w-3.5" />
                          {isBusy ? '正在安装并自检…' : `安装 v${p.latestVersion || p.version}`}
                        </button>
                      ) : (
                        <>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <button
                              type="button"
                              className="btn btn-ghost h-8 px-2.5 text-xs"
                              disabled={isBusy}
                              onClick={() => togglePluginEnabled(p)}
                              title={p.enabled ? '停用该插件' : '启用该插件'}
                            >
                              <Power className={`h-3.5 w-3.5 ${p.enabled ? 'text-[var(--ok)]' : 'text-[var(--ink-3)]'}`} />
                              {p.enabled ? '停用' : '启用'}
                            </button>

                            {p.testable && (
                              <button
                                type="button"
                                className="btn btn-ghost h-8 px-2.5 text-xs"
                                disabled={tRes?.busy || isBusy}
                                onClick={() => testPlugin(p)}
                              >
                                <Play className="h-3.5 w-3.5" />
                                {tRes?.busy ? '测试中…' : '测试'}
                              </button>
                            )}

                            {p.kind !== 'notifier' && (p.config ?? []).length > 0 && (
                              <button
                                type="button"
                                className="btn btn-ghost h-8 px-2.5 text-xs"
                                onClick={() => setConfigModal(p)}
                              >
                                <SlidersHorizontal className="h-3.5 w-3.5" />
                                配置
                              </button>
                            )}

                            {p.kind === 'notifier' && (
                              <a href="#/settings" className="btn btn-ghost h-8 px-2.5 text-xs no-underline">
                                配机器人
                              </a>
                            )}

                            {p.process && (
                              <button
                                type="button"
                                className="btn btn-ghost h-8 px-2 text-xs"
                                title="查看子进程状态与日志"
                                aria-label={`查看「${p.label}」子进程状态与日志`}
                                onClick={() => setLogModal(p)}
                              >
                                <Terminal className="h-3.5 w-3.5" aria-hidden />
                                日志
                              </button>
                            )}
                          </div>

                          <div className="flex items-center gap-1">
                            {verActs.rollback && (
                              <button
                                type="button"
                                className="btn btn-ghost h-8 px-2.5 text-xs"
                                disabled={isBusy}
                                title={`${verActs.rollback.verb}到上一个版本（同样先做健康检查再切换）`}
                                onClick={() => setInstallModal({ plugin: p, mode: 'rollback' })}
                              >
                                <History className="h-3.5 w-3.5" />
                                {verActs.rollback.verb}到 v{verActs.rollback.version}
                              </button>
                            )}
                            {p.uninstallable && otherVersions && (
                              <button
                                type="button"
                                className="btn btn-ghost h-8 px-2 text-xs"
                                disabled={isBusy}
                                title="安装指定版本"
                                aria-label={`为「${p.label}」安装指定版本`}
                                onClick={() => setInstallModal({ plugin: p, mode: 'version' })}
                              >
                                <Layers className="h-3.5 w-3.5" aria-hidden />
                                选版本
                              </button>
                            )}
                            {verActs.upgrade && (
                              <button
                                type="button"
                                className="btn btn-primary h-8 px-2.5 text-xs"
                                disabled={isBusy}
                                onClick={() => setInstallModal({ plugin: p, mode: 'install' })}
                              >
                                <ArrowUpCircle className="h-3.5 w-3.5" />
                                升级 v{verActs.upgrade}
                              </button>
                            )}
                            {p.uninstallable && (
                              <button
                                type="button"
                                className="btn btn-ghost h-8 px-2 text-xs text-[var(--ink-3)] hover:text-[var(--bad)]"
                                disabled={isBusy}
                                title="卸载插件"
                                aria-label={`卸载插件「${p.label}」`}
                                onClick={() => uninstall(p)}
                              >
                                <Trash2 className="h-3.5 w-3.5" aria-hidden />
                                卸载
                              </button>
                            )}
                          </div>
                        </>
                      )}
                    </div>
                  </article>
                )
              })}
            </div>
          )}
        </div>
      )}

      {/* Tab 4: 官方与第三方插件源仓库管理 */}
      {tab === 'sources' && (
        <div className="space-y-4">
          <section className="panel overflow-hidden" data-ux-block="plugin-sources">
            <div className="panel-head border-b border-[var(--line)]">
              <FolderGit2 className="h-4 w-4 text-[var(--accent)]" />
              <strong>已配置的插件市场源</strong>
              <HelpTip helpKey="plugin-sources" label="插件源" />
            </div>
            <div className="divide-y divide-[var(--line)]">
              {sources.length === 0 && (
                <p className="muted m-0 px-5 py-4 text-sm">还没有插件源。核心数据源都已内置；要用社区或自己写的插件，在下面填插件源地址（格式见仓库 docs/plugin-protocol.md）。</p>
              )}
              {sources.map((s) => (
                <div key={s.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
                  <div className="min-w-0 space-y-1">
                    <div className="flex items-center gap-2">
                      <strong className="text-sm font-semibold text-[var(--ink)]">{s.name}</strong>
                      {s.builtin ? <span className="tag tag-ok">官方源</span> : <span className="tag tag-muted">第三方源</span>}
                    </div>
                    <div className="truncate text-xs mono text-[var(--ink-2)]">{s.url}</div>
                    {(() => {
                      const trust = sourceTrustText(s)
                      return (
                        <div className="flex items-center gap-1.5 text-[11px]">
                          <span className={`tag ${trust.cls}`}>
                            <ShieldCheck className="h-3 w-3" />
                            {trust.text}
                          </span>
                        </div>
                      )
                    })()}
                    {s.updatedAt && (
                      <div className="text-[11px] text-[var(--ink-3)]">
                        上次同步：{bjDateTime(s.updatedAt)}
                      </div>
                    )}
                  </div>
                  <div className="flex items-center gap-2">
                    <button type="button" className="btn btn-ghost text-xs" disabled={refreshingSrc} onClick={() => refreshSources(s.id)}>
                      <RefreshCw className={`h-3.5 w-3.5 ${refreshingSrc ? 'animate-spin' : ''}`} />
                      同步更新
                    </button>
                    {!s.builtin && (
                      <button type="button" className="btn btn-ghost text-xs text-[var(--bad)]" onClick={() => removeSource(s)}>
                        <Trash2 className="h-3.5 w-3.5" />
                        移除
                      </button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          </section>

          <section className="panel overflow-hidden">
            <div className="panel-head border-b border-[var(--line)]">
              <Plus className="h-4 w-4 text-[var(--accent)]" />
              <strong>添加 HTTPS 插件源</strong>
            </div>
            {/* v5 W10（方案 6.8）：源的三项填在第一行，登录口令和“添加并拉取”单独一行，不再挤在一起。 */}
            <div className="grid grid-cols-1 gap-3.5 p-5 md:grid-cols-[200px_1fr_1fr] md:items-end">
              <label className="field">
                <span>源名称（可选）</span>
                <input value={srcName} onChange={(e) => setSrcName(e.target.value)} placeholder="如：社区量化插件源" />
              </label>
              <label className="field">
                <span>HTTPS Git 仓库地址或 registry.json URL</span>
                <input
                  ref={srcURLInput}
                  className="mono"
                  value={srcURL}
                  onChange={(e) => setSrcURL(e.target.value)}
                  placeholder="https://github.com/your-org/mt-plugins.git"
                />
              </label>
              <label className="field">
                <span>对方的 minisign 公钥（可选，填了就固定下来）</span>
                <input className="mono" value={srcPubkey} onChange={(e) => setSrcPubkey(e.target.value)} placeholder="RW… 留空则为未签名源" />
              </label>
            </div>
            <div className="flex flex-wrap items-end gap-3.5 border-t border-[var(--line)] px-5 py-4">
              <label className="field w-full sm:w-64">
                <span>重新输入登录口令</span>
                <input type="password" autoComplete="current-password" value={srcPassword} onChange={(e) => setSrcPassword(e.target.value)} />
              </label>
              <button type="button" className="btn btn-primary h-9" disabled={addingSrc || !srcURL.trim() || !srcPassword} onClick={addSource}>
                <Plus className="h-3.5 w-3.5" />
                {addingSrc ? '校验拉取中…' : '添加并拉取'}
              </button>
            </div>
          </section>
        </div>
      )}

      {installModal && (
        <InstallPluginDialog
          plugin={installModal.plugin}
          mode={installModal.mode}
          busy={busyId === installModal.plugin.id}
          onClose={() => setInstallModal(null)}
          onInstall={(password, opts) => install(installModal, password, opts)}
        />
      )}
      {configModal && (
        <PluginConfigModal
          plugin={configModal}
          onClose={() => setConfigModal(null)}
          onSaved={() => {
            setConfigModal(null)
            load()
          }}
        />
      )}

      {/* 插件进程运行状态与日志弹窗 */}
      {logModal && logModal.process && (
        <Modal title={`${logModal.label} · 独立进程诊断`} closeLabel="关闭进程诊断" size="lg" onClose={() => setLogModal(null)}>
          <div className="space-y-2 text-xs text-[var(--ink-2)]">
            <div>
              运行状态：
              <strong className="ml-1 text-[var(--ink)]">
                {logModal.process.running ? `运行中 (PID ${logModal.process.pid})` : '按需唤醒待命（首次请求时自动拉起）'}
              </strong>
            </div>
            <div className="break-all">
              安装目录：<code className="mono text-[11px]">{logModal.process.dir}</code>
            </div>
            <div>
              近 10 分钟拉起次数：<span className="mono">{logModal.process.starts}</span>
            </div>
            {logModal.process.stderr.length > 0 ? (
              <pre className="log mt-2 max-h-60 overflow-auto">{logModal.process.stderr.join('\n')}</pre>
            ) : (
              <div className="rounded-lg bg-[var(--bg-subtle)] p-3 text-[var(--ink-3)]">暂无标准错误日志输出。</div>
            )}
          </div>
        </Modal>
      )}
    </div>
  )
}

/**
 * 卡片上的错误一句：能识别的原始错误串（如 context deadline exceeded）换成白话，原文放进 L1 悬停；
 * 识别不了的（通常已是中文说明）照常写在正文里（v5 终审 P1-1：卡片正文不出现英文原始错误串）。
 */
function PlainErrorText({ lead, error }: { lead: string; error: string }) {
  const { message, detail } = plainError(error)
  if (!detail) return <>{lead}：{message}</>
  return <HoverTip tip={<SourceTip label="原始错误" value={detail} />}>{lead}：{message}</HoverTip>
}

function InstallPluginDialog({ plugin, mode, busy, onClose, onInstall }: {
  plugin: PluginInfo
  mode: InstallMode
  busy: boolean
  onClose: () => void
  onInstall: (password: string, opts: { version?: string; allowUnsigned?: boolean }) => Promise<void>
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [version, setVersion] = useState(() => (mode === 'version' ? '' : defaultVersion(plugin.versions, plugin.latestVersion)))
  const [askUnsigned, setAskUnsigned] = useState(() => mode !== 'rollback' && needsUnsignedConfirm(plugin.signature))
  const [allowUnsigned, setAllowUnsigned] = useState(false)
  const action = mode === 'rollback' ? (versionActions(plugin).rollback?.verb ?? '回滚') : mode === 'version' ? '安装指定版本' : plugin.installed ? '升级' : '安装'
  const versions = plugin.versions ?? []
  const canSubmit = !busy && !!password && (mode === 'rollback' || !askUnsigned || allowUnsigned) && (mode !== 'version' || !!version)

  useEffect(() => {
    const element = dialog.current
    element?.showModal()
    return () => element?.close()
  }, [])

  return (
    <dialog
      ref={dialog}
      aria-labelledby="plugin-install-title"
      className="m-auto w-[calc(100%-2rem)] max-w-md rounded-2xl border border-[var(--line-strong)] bg-[var(--panel)] p-5 text-[var(--ink)] shadow-2xl backdrop:bg-black/55"
      onCancel={(e) => { e.preventDefault(); if (!busy) onClose() }}
    >
      <h2 id="plugin-install-title" className="text-base font-semibold">{action}「{plugin.label}」</h2>
      <p className="mt-2 text-xs leading-relaxed text-[var(--ink-2)]">
        {mode === 'rollback'
          ? `从 v${plugin.version} 切回 v${plugin.previousVersion}。切换前会先启动 v${plugin.previousVersion} 做一次健康检查，不通过就保持现状。`
          : '新版本装到独立目录，先启动做一次健康检查，通过后才切换；不通过会留在当前版本，并在卡片上显示原因。'}
      </p>
      <form className="mt-4 space-y-3" onSubmit={async (e) => {
        e.preventDefault()
        if (!canSubmit) return
        setError('')
        const submitted = password
        setPassword('')
        try {
          await onInstall(submitted, { version: mode === 'rollback' ? undefined : version || undefined, allowUnsigned })
        } catch (e) {
          if (e instanceof ApiError && e.status === 409) setAskUnsigned(true)
          setError(e instanceof ApiError ? e.message : String(e))
        }
      }}>
        {mode !== 'rollback' && versions.length > 0 && (
          <label className="field">
            <span>版本</span>
            <select value={version} disabled={busy} onChange={(e) => setVersion(e.target.value)}>
              {mode === 'version' && <option value="">选择要安装的版本…</option>}
              {versions.map((v) => (
                <option key={v.version} value={v.version} disabled={!v.compatible || (plugin.installed && v.version === plugin.version)}>
                  {versionLabel(v, plugin.installed ? plugin.version : undefined)}
                </option>
              ))}
            </select>
          </label>
        )}
        {askUnsigned && (
          <label className="flex items-start gap-2 rounded-lg border border-[var(--warn)]/30 bg-[var(--warn)]/10 p-3 text-xs text-[var(--ink)]">
            <input type="checkbox" className="mt-0.5" checked={allowUnsigned} disabled={busy} onChange={(e) => setAllowUnsigned(e.target.checked)} />
            <span>这个插件来自未签名的插件源，无法确认安装包没有被篡改。我确认信任这个来源，仍要安装未签名插件（会写进操作记录）。</span>
          </label>
        )}
        <label className="field">
          <span>重新输入登录口令</span>
          <input type="password" autoComplete="current-password" value={password} disabled={busy} required onChange={(e) => setPassword(e.target.value)} />
        </label>
        {error && <ErrorState error={error} />}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn" disabled={busy} onClick={onClose}>取消</button>
          <button type="submit" className="btn btn-primary" disabled={!canSubmit}>{busy ? `${action}中…` : `确认${action}`}</button>
        </div>
      </form>
    </dialog>
  )
}

function PluginConfigModal({ plugin: p, onClose, onSaved }: { plugin: PluginInfo; onClose: () => void; onSaved: () => void }) {
  const [values, setValues] = useState<Record<string, string>>(() => {
    const init: Record<string, string> = {}
    for (const f of p.config ?? []) {
      if (!f.secret) init[f.key] = p.values?.[f.key] ?? ''
    }
    return init
  })
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const toast = useToast()

  const submit = async () => {
    setBusy(true)
    setErr('')
    try {
      await api.savePlugin(p.kind, p.name, { enabled: p.enabled, config: values })
      toast.success(`已保存「${p.label}」配置并热重启插件进程`)
      onSaved()
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      title={`${p.label} · 参数设置`}
      closeLabel="关闭插件参数设置"
      onClose={onClose}
      footer={<>
        <button type="button" className="btn" onClick={onClose}>
          取消
        </button>
        <button type="button" className="btn btn-primary" disabled={busy} onClick={submit}>
          {busy ? '保存中…' : '保存并立即生效'}
        </button>
      </>}
    >
      <div className="space-y-3">
        {(p.config ?? []).map((f) => (
          <label key={f.key} className="field">
            <span>
              {f.label}
              {f.required && <span className="bad-text"> *</span>}
            </span>
            {f.type === 'bool' ? (
              // 开关项：留空表示用插件默认值（写在说明里），否则存 true / false。
              <select value={values[f.key] ?? ''} onChange={(e) => setValues({ ...values, [f.key]: e.target.value })}>
                <option value="">默认（见下方说明）</option>
                <option value="true">开启</option>
                <option value="false">关闭</option>
                {!['', 'true', 'false'].includes(values[f.key] ?? '') && <option value={values[f.key]}>{values[f.key]}</option>}
              </select>
            ) : (
              <input
                type={f.secret ? 'password' : f.type === 'number' ? 'number' : 'text'}
                autoComplete="off"
                value={values[f.key] ?? ''}
                placeholder={f.secret && p.values?.[f.key] ? `已设置（${p.values[f.key]}），留空保持不变` : ''}
                onChange={(e) => setValues({ ...values, [f.key]: e.target.value })}
              />
            )}
            {f.help && <small className="muted">{f.help}</small>}
          </label>
        ))}
        {err && <ErrorState error={err} />}
      </div>
    </Modal>
  )
}
