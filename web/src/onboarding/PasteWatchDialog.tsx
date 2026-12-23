import { useState } from 'react'
import { ClipboardPaste } from 'lucide-react'
import { api } from '../api'
import type { WatchPreviewItem, WatchPreviewResp } from '../api/types'
import { useToast } from '../ui/Feedback'
import { Modal } from '../ui/Modal'
import { ErrorState } from '../ui/StateViews'
import { refreshOnboarding } from './useOnboarding'

const PLACEHOLDER = `每行一个，或用逗号、空格隔开，例如：
600519
SZ000001
300750.SZ
招商银行
1601318（通达信自选文件的写法）`

/**
 * 粘贴代码批量加自选（自选为空时的下一步）：先预览认出的证券和名称，确认后才写入。
 * 认得同花顺、东方财富导出的 SH600519 / 600519.SH，通达信 .blk 文件的 1600519，以及纯 6 位代码；
 * 只写名称也行，要和简称完全一致。只加入本地证券清单里有的股票和场内基金（指数、日期之类的 6 位数字不会被当成代码）。
 */
export default function PasteWatchDialog({ onClose, onAdded }: { onClose: () => void; /** 加入成功后回调（看盘页用它把新加的证券放进自选列表）。 */ onAdded?: (items: WatchPreviewItem[]) => void }) {
  const [text, setText] = useState('')
  const [preview, setPreview] = useState<WatchPreviewResp | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const toast = useToast()
  const fresh = preview?.items.filter((item) => !item.watched) ?? []

  const recognize = async () => {
    setBusy(true)
    setError(null)
    try {
      setPreview(await api.watchPreview(text))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  const add = async () => {
    if (!fresh.length) return
    setBusy(true)
    setError(null)
    try {
      const res = await api.watchStocks(fresh.map(({ kind, code }) => ({ kind, code })))
      toast.success(`已加入 ${res.added} 只自选`)
      refreshOnboarding()
      onAdded?.(fresh)
      onClose()
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }

  return (
    <Modal size="lg" icon={<ClipboardPaste className="h-4 w-4" aria-hidden />} title="粘贴代码批量加自选"
      description="从同花顺、通达信或东方财富导出自选后，把代码整段粘贴进来；先预览，确认后才加入。"
      onClose={onClose}
      footer={<div className="flex w-full flex-wrap items-center justify-end gap-2">
        <button type="button" className="btn btn-ghost" onClick={onClose}>取消</button>
        {preview
          ? <button type="button" className="btn btn-primary" disabled={busy || fresh.length === 0} onClick={add}>{fresh.length ? `加入 ${fresh.length} 只` : '没有可加入的证券'}</button>
          : <button type="button" className="btn btn-primary" disabled={busy || !text.trim()} onClick={recognize}>{busy ? '正在识别…' : '识别代码'}</button>}
      </div>}>
      <div className="onb-paste grid gap-3">
        <label className="grid gap-1 text-xs text-[var(--ink-2)]">
          代码或名称
          <textarea value={text} placeholder={PLACEHOLDER} spellCheck={false} onChange={(event) => { setText(event.target.value); setPreview(null) }} />
        </label>
        {error != null && <ErrorState title="识别失败" error={error} className="m-0" />}
        {preview && (
          <div className="grid gap-2 text-xs">
            <div className="text-[var(--ink-2)]">
              认出 {preview.items.length} 只{preview.items.length > fresh.length ? `（其中 ${preview.items.length - fresh.length} 只已在自选）` : ''}
              {preview.truncated ? '，一次最多加入 100 只，其余请分批粘贴' : ''}
            </div>
            {preview.items.length > 0 && (
              <ul aria-label="将加入的证券">
                {preview.items.map((item) => (
                  <li key={`${item.kind}:${item.code}`}>
                    <span className="mono">{item.code}</span>
                    <span className="min-w-0 flex-1 truncate">{item.name || '（名称待同步）'}</span>
                    {item.kind === 'fund' && <span className="tag">场内基金</span>}
                    {item.watched && <span className="tag">已在自选</span>}
                  </li>
                ))}
              </ul>
            )}
            {preview.skipped.length > 0 && (
              <details>
                <summary className="cursor-pointer text-[var(--ink-2)]">{preview.skipped.length} 个没有加入（点开看原因）</summary>
                <ul>
                  {preview.skipped.map((skip) => (
                    <li key={skip.token}><span className="mono">{skip.token}</span><span className="text-[var(--ink-3)]">{skip.reason}</span></li>
                  ))}
                </ul>
              </details>
            )}
          </div>
        )}
      </div>
    </Modal>
  )
}
