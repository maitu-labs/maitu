import { useState } from 'react'
import { Download } from 'lucide-react'
import { api, type WorkspaceGroup, type WorkspaceImportReport } from '../api'
import { settingText } from './settingsIndex'
import { useConfirm, useToast } from '../ui/Feedback'
import { FilePicker } from '../ui/FilePicker'
import { SettingRow } from '../ui/SettingRow'
import { ErrorState } from '../ui/StateViews'

const groups: { key: WorkspaceGroup; label: string }[] = [
  { key: 'strategies', label: '单标的策略' }, { key: 'rotations', label: '轮动策略' }, { key: 'params', label: '风格参数集' },
  { key: 'portfolios', label: '投资组合' }, { key: 'watchlist', label: '自选清单' }, { key: 'presets', label: '选股预设' },
  { key: 'alerts', label: '盯盘告警' }, { key: 'notes', label: '研究笔记' },
]

const reportGroups = [...groups, { key: 'thermoStrategies' as const, label: '温度计策略' }]

const MAX_BYTES = 5 * 1024 * 1024

/**
 * 投研工作区导出与合并导入（系统设置 · 账户与安全）。v4 P7：文件选择用中文的 FilePicker（不再出现浏览器原生的 “Choose File”）；
 * 导入先预览再合并，已有的同一资产跳过。恢复范围是这一次导入的选项，不是持久设置，所以仍用复选框。
 */
export default function WorkspaceTransfer({ onRestored }: { onRestored: () => void }) {
  const [file, setFile] = useState<{ name: string; size: number; data: unknown }>()
  const [selection, setSelection] = useState<WorkspaceGroup[]>([])
  const [preview, setPreview] = useState<WorkspaceImportReport>()
  const [merged, setMerged] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const toast = useToast(), confirm = useConfirm()

  const chooseFile = async ([selected]: File[]) => {
    setFile(undefined); setPreview(undefined); setMerged(false); setError('')
    if (!selected) return
    setBusy(true)
    try {
      const data: unknown = JSON.parse(await selected.text())
      if (typeof data !== 'object' || data === null || !('schemaVersion' in data) || data.schemaVersion !== 1) {
        throw new Error('这不是本系统导出的投研工作区文件（需要版本 1 的 JSON）。')
      }
      setFile({ name: selected.name, size: selected.size, data })
      setSelection(groups.map(({ key }) => key))
    } catch (e) { setError(e instanceof SyntaxError ? '文件内容不是有效的 JSON。' : e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }

  const restore = async (mode: 'preview' | 'merge') => {
    if (!file || !selection.length || busy) return
    if (mode === 'merge' && (!preview || !await confirm({ title: '合并导入投研工作区', message: `按预览的范围导入「${file.name}」，已有的同一资产会跳过。`, confirmText: '确认合并' }))) return
    setError('')
    setBusy(true)
    try {
      const result = await api.importWorkspace(mode, file.data, selection, mode === 'merge' ? preview?.confirm : undefined)
      setPreview(result)
      setMerged(mode === 'merge')
      if (mode === 'merge') { toast.success('投研工作区已合并导入'); onRestored() }
    } catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }

  const exportText = settingText('workspace.export')
  const importText = settingText('workspace.import')

  return <>
    <SettingRow settingKey="workspace.export" title={exportText.title} description={`${exportText.desc}不含账号、连接配置与密钥。`}
      control={<a href="/api/workspace/export" download="market-thermometer-workspace.json" className="btn h-8 px-3 text-xs no-underline"><Download className="h-3.5 w-3.5" aria-hidden />导出</a>} />
    <SettingRow settingKey="workspace.import" title={importText.title} description={importText.desc}
      control={<FilePicker accept="application/json,.json" maxBytes={MAX_BYTES} disabled={busy} label="选择 JSON 文件" files={file ? [{ name: file.name, size: file.size }] : null}
        onFiles={(files) => { void chooseFile(files) }} onReject={setError} />}>
      {file && <div className="grid gap-3 pt-1 text-xs">
        <fieldset className="m-0 flex min-w-0 flex-wrap gap-x-4 gap-y-2 border-0 p-0" disabled={busy}>
          <legend className="mb-2 font-medium text-[var(--ink)]">这次导入哪些</legend>
          {groups.map(({ key, label }) => <label key={key} className="flex items-center gap-1.5">
            <input type="checkbox" checked={selection.includes(key)} onChange={(e) => {
              const checked = e.target.checked
              setSelection((old) => checked ? [...old, key] : old.filter((part) => part !== key))
              setPreview(undefined)
              setMerged(false)
            }} />{label}
          </label>)}
        </fieldset>
        <div className="flex flex-wrap gap-2">
          <button type="button" className="btn h-8 px-3 text-xs" disabled={busy || !selection.length} onClick={() => { void restore('preview') }}>先预览</button>
          <button type="button" className="btn btn-primary h-8 px-3 text-xs" disabled={busy || !preview || merged} onClick={() => { void restore('merge') }}>合并导入</button>
        </div>
        {preview?.skippedBindings ? <div role="status">跳过 {preview.skippedBindings} 条模拟跟踪，设置无效、账户或策略无法唯一匹配，或已超出跟踪上限。</div> : null}
        {preview?.thermoWarnings?.length ? <details>
          <summary>温度计策略恢复说明（{preview.thermoWarnings.length}）</summary>
          <ul className="m-0 mt-2 grid gap-1 pl-4">{preview.thermoWarnings.map((warning) => <li key={warning}>{warning}</li>)}</ul>
        </details> : null}
        {preview?.incompletePresets ? <div role="status">有 {preview.incompletePresets} 个选股预设在导出时忽略了不支持的字段，请核对条件。</div> : null}
        {preview && <div className="table-scroll"><table className="table static text-xs">
          <caption className="text-left text-xs">{merged ? '合并结果' : '预览：合并后会怎样'}</caption>
          <thead><tr><th>类别</th><th className="num">{merged ? '已新增' : '将新增'}</th><th className="num">跳过</th></tr></thead>
          <tbody>{reportGroups.map(({ key, label }) => {
            const row = preview.groups[key]
            return row && <tr key={key}><th scope="row">{label}</th><td className="num mono">{row.added}</td><td className="num mono">{row.skipped}{row.unlinked ? `（${row.unlinked} 条缺少绑定的组合）` : ''}</td></tr>
          })}</tbody>
        </table></div>}
      </div>}
      {error && <ErrorState error={error} className="m-0 mt-2" />}
    </SettingRow>
  </>
}
