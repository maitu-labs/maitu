import { useState } from 'react'
import { api, ApiError } from '../api'
import { notifyUnauthorized } from '../api/endpoints'
import { MIN_PASSWORD_CHARS, passwordTooShort } from '../loginWait'
import { useConfirm, useToast } from '../ui/Feedback'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow } from '../ui/SettingRow'
import WorkspaceTransfer from '../WorkspaceTransfer'
import { settingText } from './settingsIndex'
import { Desc } from './SettingInfo'

/** 账户与安全：修改登录口令（显式保存）、投研工作区导出与导入。 */
export function SecurityGroup({ onAudit }: { onAudit: () => void }) {
  const [oldPw, setOldPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [leaving, setLeaving] = useState(false)
  const toast = useToast()
  const confirm = useConfirm()
  const tooShort = newPw.length > 0 && passwordTooShort(newPw)
  const mismatch = confirmPw.length > 0 && newPw !== confirmPw

  const change = async () => {
    setError('')
    if (passwordTooShort(newPw)) return setError(`新口令至少 ${MIN_PASSWORD_CHARS} 位`)
    if (newPw !== confirmPw) return setError('两次输入的新口令不一样')
    setBusy(true)
    try {
      await api.changePassword(oldPw, newPw)
      setOldPw('')
      setNewPw('')
      setConfirmPw('')
      toast.success('登录口令已修改，下次登录用新口令')
      onAudit()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const logoutAll = async () => {
    if (!(await confirm({ title: '退出所有设备', message: '所有浏览器都会退出登录，包括现在这个，之后要重新输入口令。远程 MCP 令牌不受影响。', confirmText: '全部退出', danger: true }))) return
    setLeaving(true)
    try {
      await api.logoutAll()
      notifyUnauthorized()
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : String(e))
      setLeaving(false)
    }
  }

  const pw = settingText('security.password')
  const all = settingText('security.logoutAll')
  return (
    <>
      <SettingGroup title={pw.title} description={<Desc text={pw.desc} more={pw.more} />}
        save={{
          onSave: () => { void change() },
          busy,
          disabled: !oldPw || !newPw || !confirmPw || tooShort || mismatch,
          label: '修改口令',
          reason: '改错口令会登录不上，所以要填两遍并显式确认。',
        }}>
        <div data-setting-key="security.password">
          <SettingRow title="当前口令" htmlFor="pw-old"
            control={<input id="pw-old" type="password" autoComplete="current-password" className="setting-input w-56" value={oldPw} onChange={(e) => setOldPw(e.target.value)} />} />
          <SettingRow title="新口令" description={tooShort ? <span className="bad-text">至少 {MIN_PASSWORD_CHARS} 位</span> : `至少 ${MIN_PASSWORD_CHARS} 位，不能是常见口令`} htmlFor="pw-new"
            control={<input id="pw-new" type="password" autoComplete="new-password" className="setting-input w-56" aria-invalid={tooShort || undefined} value={newPw} onChange={(e) => setNewPw(e.target.value)} />} />
          <SettingRow title="再输一次新口令" description={mismatch ? <span className="bad-text">两次输入的不一样</span> : undefined} htmlFor="pw-confirm"
            control={<input id="pw-confirm" type="password" autoComplete="new-password" className="setting-input w-56" aria-invalid={mismatch || undefined} value={confirmPw} onChange={(e) => setConfirmPw(e.target.value)} />} />
        </div>
        {error && <p className="setting-error" role="alert">{error}</p>}
      </SettingGroup>
      <SettingGroup title="登录设备">
        <div data-setting-key="security.logoutAll">
          <SettingRow title={all.title} description={<Desc text={all.desc} more={all.more} />}
            control={<button type="button" className="btn h-8 text-xs" disabled={leaving} onClick={() => void logoutAll()}>{leaving ? '正在退出…' : '全部退出'}</button>} />
        </div>
      </SettingGroup>
      <SettingGroup title="投研工作区">
        <WorkspaceTransfer onRestored={onAudit} />
      </SettingGroup>
    </>
  )
}
