import { useCallback, useEffect, useState } from 'react'
import { Download, HardDriveDownload, PackagePlus, Sparkles, Trash2 } from 'lucide-react'
import { api, ApiError, type AppConfigResp, type EngineStats, type StorageCompact } from '../api'
import { bjDateTime } from '../fmt'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { useConfirm, useToast } from '../ui/Feedback'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow } from '../ui/SettingRow'
import { Switch } from '../ui/Switch'
import { settingText } from './settingsIndex'
import { Desc } from './SettingInfo'
import { compactSummary, formatBytes } from './storageCompactText'

const COMPACT_POLL_MS = 5000

/** 普通版（SQLite）没有快照功能：说明要用哪个版本、怎么换。 */
const SNAPSHOT_NEEDS_DUCKDB = '现在运行的是普通版，快照要用 DuckDB 版。换法：先备份 data 目录，再把镜像 :latest 换成 :latest-duckdb 重建容器，第一次启动会自动转换行情库。换过去以后不能直接换回来。只想留一份行情数据的话，停止程序后复制整个 data 目录即可。'

const errText = (e: unknown) => (e instanceof ApiError ? e.message : String(e))

/**
 * 存储与备份（方案 7.10）：三个本地数据库用白话写各存什么、占多大（引擎名与文件路径放在悬停里），
 * 备份、整理空间、行情快照；清理与删除放在底部“危险操作”，都要再确认一次。
 */
export function StorageGroup({ resp, onAudit }: { resp: AppConfigResp; onAudit: () => void }) {
  const [eng, setEng] = useState<EngineStats | null>(resp.engineStats ?? null)
  const [tickBooks, setTickBooks] = useState(0)
  const [migrationBackups, setMigrationBackups] = useState<{ name: string; bytes: number }[]>([])
  const [compactState, setCompactState] = useState<StorageCompact | null>(null)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [snapLabel, setSnapLabel] = useState('')
  const [backupOpen, setBackupOpen] = useState(false)
  const [backupPw, setBackupPw] = useState('')
  const [backupSecrets, setBackupSecrets] = useState(false)
  const toast = useToast()
  const confirm = useConfirm()

  const load = useCallback(() => {
    api.storageState().then((st) => {
      setEng(st.engineStats)
      setTickBooks(st.tickStats?.books ?? 0)
      setMigrationBackups(st.migrationBackups ?? [])
      setCompactState(st.compact ?? null)
    }, () => {})
  }, [])
  useEffect(load, [load])

  const run = async (key: string, f: () => Promise<void>) => {
    setBusy(key)
    setError('')
    try {
      await f()
      onAudit()
    } catch (e) {
      setError(errText(e))
    } finally {
      setBusy('')
    }
  }

  const downloadBackup = async () => {
    if (!backupPw || busy) return
    if (backupSecrets && !(await confirm({
      title: '导出包含密钥的完整备份',
      message: '文件里会有 AI 密钥、推送机器人的 Webhook 与令牌、代理账号和登录会话，拿到文件的人都能用它们。只保存在可信的位置，确认继续？',
      confirmText: '确认导出',
      danger: true,
    }))) return
    const password = backupPw
    setBackupPw('')
    await run('backup', async () => {
      const { blob, fileName } = await api.backupMeta(password, backupSecrets)
      const a = document.createElement('a')
      a.href = URL.createObjectURL(blob)
      a.download = fileName
      a.click()
      setTimeout(() => URL.revokeObjectURL(a.href), 1000)
      toast.success(backupSecrets ? '已下载含密钥的完整备份' : '已下载备份（不含密钥）')
      setBackupOpen(false)
      setBackupSecrets(false)
    })
  }

  const compact = () => run('compact', async () => {
    const res = await api.compactStorage()
    if (res.engineStats) setEng(res.engineStats)
    setCompactState(res.compact)
  })

  // 整理转到后台后隔几秒查一次，做完或没做成都显示在按钮下面。
  const compacting = compactState?.state === 'running'
  useVisibilityPoll(load, compacting && COMPACT_POLL_MS)
  const compactLine = compactSummary(compactState)

  const exportSnapshot = () => run('export', async () => {
    const res = await api.exportParquetSnapshot(snapLabel.trim())
    setEng(res.engineStats)
    setSnapLabel('')
    toast.success(`已导出快照「${res.snapshot.name}」（${formatBytes(res.snapshot.bytes)}）`)
  })

  const importSnapshot = async (name: string) => {
    if (!(await confirm({ title: '从快照导入行情数据', message: `从快照「${name}」把历史数据合并进行情库？已有的同一天记录会跳过，不会覆盖。`, confirmText: '开始导入' }))) return
    await run(`import:${name}`, async () => {
      const res = await api.importParquetSnapshot(name)
      setEng(res.engineStats)
      const total = Object.values(res.imported).reduce((a, b) => a + b, 0)
      toast.success(`导入完成，补齐 ${total.toLocaleString('zh-CN')} 行历史记录`)
    })
  }

  const removeSnapshot = async (name: string) => {
    if (!(await confirm({ title: '删除快照', message: `删除本地快照「${name}」？删除后不能恢复。`, confirmText: '删除快照', danger: true }))) return
    await run(`del:${name}`, async () => {
      const res = await api.deleteSnapshot(name)
      setEng(res.engineStats)
      toast.success(`已删除快照「${name}」`)
    })
  }

  const pruneTick = async (keepDays: number) => {
    if (!(await confirm({
      title: keepDays <= 0 ? '清空盘口历史' : '清理盘口历史',
      message: keepDays <= 0 ? '删除盘口库里全部的 Polymarket 盘口快照？日线、估值与个人数据不受影响，删除后不能恢复。' : `删除 ${keepDays} 天以前的盘口快照？`,
      confirmText: keepDays <= 0 ? '全部清空' : '确认清理',
      danger: true,
    }))) return
    await run('prune', async () => {
      const res = await api.pruneTickHistory(keepDays)
      setEng(res.engineStats)
      setTickBooks(res.tickStats?.books ?? 0)
      toast.success(`已删除 ${res.deleted.toLocaleString('zh-CN')} 条盘口快照`)
    })
  }

  const cleanupBackups = async () => {
    const names = migrationBackups.map(({ name }) => name)
    if (!(await confirm({ title: '清理旧迁移备份', message: `删除这 ${names.length} 个文件？${names.join('、')}`, confirmText: '删除备份', danger: true }))) return
    await run('backups', async () => {
      const res = await api.cleanupMigrationBackups(names)
      if (res.deleted.length) toast.success(`已清理 ${res.deleted.length} 个备份，释放 ${formatBytes(res.bytes)}`)
      if (res.failed.length) setError(`这些文件没删掉：${res.failed.join('、')}`)
      load()
    })
  }

  const snapshots = eng?.snapshots ?? []
  const noSnapshot = eng?.snapshotSupported === false
  const overview = settingText('storage.overview')
  const backup = settingText('storage.backupMeta')
  const compactText = settingText('storage.compact')
  const snapshot = settingText('storage.snapshot')
  const prune = settingText('storage.pruneTick')
  const migration = settingText('storage.migrationBackups')
  const dbs = [
    { key: 'market', name: '行情库', bytes: eng?.duckBytes, tech: `${eng?.duckEngine || 'DuckDB'} · ${eng?.duckPath || 'data/market.duckdb'}`, desc: '全市场日线、估值、财报与分红、宽基与海外指数、加密 K 线。' },
    { key: 'tick', name: '盘口库', bytes: eng?.tickBytes, tech: `${eng?.tickEngine || 'DuckDB'} · ${eng?.tickPath || 'data/tick.duckdb'}`, desc: `Polymarket 盘口与现货的高频快照（现在 ${tickBooks.toLocaleString('zh-CN')} 条），单独存放，不拖慢选股与同步。` },
    { key: 'meta', name: '个人配置库', bytes: eng?.metaBytes, tech: `${eng?.metaEngine || 'SQLite'} · ${eng?.metaPath || resp.dbPath}`, desc: '设置、自选、策略、组合、模拟盘、笔记、资讯与操作记录，体积很小，建议定期备份。' },
  ]

  return (
    <>
      {error && <p className="error m-0" role="alert">{error}</p>}
      <SettingGroup title={overview.title} description={<Desc text={overview.desc} more={overview.more} />}>
        <div className="storage-dbs" data-setting-key="storage.overview">
          {dbs.map((db) => (
            <div key={db.key} className="storage-db" title={`存储引擎与文件：${db.tech}`}>
              <strong>{db.name}</strong>
              <span className="storage-size">{formatBytes(db.bytes)}</span>
              <p>{db.desc}</p>
            </div>
          ))}
        </div>
      </SettingGroup>

      <SettingGroup title="备份与快照">
        <SettingRow settingKey="storage.backupMeta" title={backup.title} description={<Desc text={backup.desc} more={backup.more} />}
          control={<button type="button" className="btn h-8 px-3 text-xs" aria-expanded={backupOpen} onClick={() => setBackupOpen((v) => !v)}><Download className="h-3.5 w-3.5" aria-hidden />备份…</button>}>
          {backupOpen && (
            <form className="setting-inline pt-1 text-xs" onSubmit={(e) => { e.preventDefault(); void downloadBackup() }}>
              <label className="sr-only" htmlFor="backup-pw">再输一次登录口令</label>
              <input id="backup-pw" type="password" autoComplete="current-password" className="setting-input w-48" placeholder="再输一次登录口令" value={backupPw} disabled={busy === 'backup'} onChange={(e) => setBackupPw(e.target.value)} />
              <span className="setting-inline text-[var(--ink-2)]">
                <Switch size="sm" checked={backupSecrets} disabled={busy === 'backup'} onChange={setBackupSecrets} aria-label="备份里包含密钥" />
                包含密钥（AI 密钥、机器人、代理账号）
              </span>
              <button type="submit" className="btn btn-primary h-8 px-3 text-xs" disabled={busy === 'backup' || !backupPw}>{busy === 'backup' ? '正在生成…' : '下载备份'}</button>
              <span className="basis-full text-[var(--ink-3)]">默认不含密钥，恢复后要重新填写 AI 密钥与机器人。</span>
            </form>
          )}
        </SettingRow>
        <SettingRow settingKey="storage.compact" title={compactText.title} description={<Desc text={compactText.desc} more={compactText.more} />}
          control={<button type="button" className="btn h-8 px-3 text-xs" disabled={!!busy || compacting} onClick={() => { void compact() }}><Sparkles className="h-3.5 w-3.5" aria-hidden />{busy === 'compact' || compacting ? '整理中…' : '开始整理'}</button>}>
          {compactLine && <p className={`m-0 text-xs ${compactLine.failed ? 'text-[var(--danger)]' : 'text-[var(--ink-2)]'}`} role="status" data-compact={compactState?.state}>{compactLine.text}</p>}
        </SettingRow>
        <SettingRow settingKey="storage.snapshot" title={snapshot.title} description={<Desc text={snapshot.desc} more={noSnapshot ? SNAPSHOT_NEEDS_DUCKDB : `${snapshot.more ?? ''}只含行情历史，个人数据用上面的备份；保存在 data/snapshots/（Parquet 列式压缩）。`} />}
          control={noSnapshot ? <span className="text-xs text-[var(--ink-3)]" data-snapshot="unsupported">需要 DuckDB 版</span> : <span className="setting-inline">
            <input className="setting-input w-40" placeholder="备注（英文，可不填）" aria-label="快照备注" value={snapLabel} onChange={(e) => setSnapLabel(e.target.value.replace(/[^A-Za-z0-9._-]/g, ''))} />
            <button type="button" className="btn h-8 px-3 text-xs" disabled={!!busy} onClick={() => { void exportSnapshot() }}><PackagePlus className="h-3.5 w-3.5" aria-hidden />{busy === 'export' ? '正在导出…' : '导出快照'}</button>
          </span>}>
          {snapshots.length > 0 && (
            <div className="table-scroll">
              <table className="table static text-xs">
                <thead><tr><th>快照</th><th>导出时间</th><th className="num">大小</th><th className="num">操作</th></tr></thead>
                <tbody>
                  {snapshots.map((sn) => (
                    <tr key={sn.name}>
                      <td className="mono" title={Object.entries(sn.tables ?? {}).map(([k, v]) => `${k}: ${v.toLocaleString('zh-CN')} 行`).join('\n')}>{sn.name}</td>
                      <td className="mono muted">{bjDateTime(sn.createdAt, { seconds: false })}</td>
                      <td className="num mono">{formatBytes(sn.bytes)}</td>
                      <td className="num nowrap">
                        <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={!!busy || noSnapshot} title={noSnapshot ? '导入需要 DuckDB 版' : undefined} onClick={() => { void importSnapshot(sn.name) }}><HardDriveDownload className="h-3 w-3" aria-hidden />{busy === `import:${sn.name}` ? '导入中…' : '导入'}</button>
                        <button type="button" className="btn btn-ghost h-7 px-2 text-xs text-[var(--bad)]" disabled={!!busy} aria-label={`删除快照 ${sn.name}`} title="删除快照" onClick={() => { void removeSnapshot(sn.name) }}><Trash2 className="h-3 w-3" /></button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </SettingRow>
      </SettingGroup>

      <SettingGroup title="危险操作" danger>
        <SettingRow settingKey="storage.pruneTick" title={prune.title} description={<Desc text={prune.desc} more={prune.more} />}
          control={<>
            <button type="button" className="btn btn-ghost h-8 px-2.5 text-xs" disabled={!!busy} onClick={() => { void pruneTick(30) }}>30 天前</button>
            <button type="button" className="btn btn-ghost h-8 px-2.5 text-xs" disabled={!!busy} onClick={() => { void pruneTick(7) }}>7 天前</button>
            <button type="button" className="btn h-8 border-[var(--bad)] px-2.5 text-xs text-[var(--bad)]" disabled={!!busy} onClick={() => { void pruneTick(0) }}>全部清空…</button>
          </>} />
        <SettingRow settingKey="storage.migrationBackups" title={migration.title}
          description={<Desc text={migrationBackups.length ? `现有 ${migrationBackups.length} 个，共 ${formatBytes(migrationBackups.reduce((sum, b) => sum + b.bytes, 0))}` : '现在没有旧备份'} more={`${migration.desc}；${migration.more ?? ''}`} />}
          control={<button type="button" className="btn h-8 border-[var(--bad)] px-2.5 text-xs text-[var(--bad)]" disabled={!!busy || migrationBackups.length === 0} onClick={() => { void cleanupBackups() }}>
            <Trash2 className="h-3.5 w-3.5" aria-hidden />{busy === 'backups' ? '清理中…' : '清理…'}
          </button>} />
      </SettingGroup>
    </>
  )
}
