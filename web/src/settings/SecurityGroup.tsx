import { useState } from 'react'
import { api, ApiError } from '../api'
import { useToast } from '../ui/Feedback'
import { SettingGroup } from '../ui/SettingGroup'
import { SettingRow } from '../ui/SettingRow'
import WorkspaceTransfer from '../WorkspaceTransfer'
import { settingText } from './settingsIndex'
import { Desc } from './SettingInfo'

/** 账户与安全：修改登录密码（显式保存）、投研工作区导出与导入。 */
export function SecurityGroup({ onAudit }: { onAudit: () => void }) {
  const [oldPw, setOldPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const toast = useToast()
  const tooShort = newPw.length > 0 && newPw.trim().length < 8
  const mismatch = confirmPw.length > 0 && newPw !== confirmPw

  const change = async () => {
    setError('')
    if (newPw.trim().length < 8) return setError('新密码至少 8 位')
    if (newPw !== confirmPw) return setError('两次输入的新密码不一样')
    setBusy(true)
    try {
      await api.changePassword(oldPw, newPw)
      setOldPw('')
      setNewPw('')
      setConfirmPw('')
      toast.success('登录密码已修改，下次登录用新密码')
      onAudit()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const pw = settingText('security.password')
  return (
    <>
      <SettingGroup title={pw.title} description={<Desc text={pw.desc} more={pw.more} />}
        save={{
          onSave: () => { void change() },
          busy,
          disabled: !oldPw || !newPw || !confirmPw || tooShort || mismatch,
          label: '修改密码',
          reason: '改错密码会登录不上，所以要填两遍并显式确认。',
        }}>
        <div data-setting-key="security.password">
          <SettingRow title="当前密码" htmlFor="pw-old"
            control={<input id="pw-old" type="password" autoComplete="current-password" className="setting-input w-56" value={oldPw} onChange={(e) => setOldPw(e.target.value)} />} />
          <SettingRow title="新密码" description={tooShort ? <span className="bad-text">至少 8 位</span> : '至少 8 位'} htmlFor="pw-new"
            control={<input id="pw-new" type="password" autoComplete="new-password" className="setting-input w-56" aria-invalid={tooShort || undefined} value={newPw} onChange={(e) => setNewPw(e.target.value)} />} />
          <SettingRow title="再输一次新密码" description={mismatch ? <span className="bad-text">两次输入的不一样</span> : undefined} htmlFor="pw-confirm"
            control={<input id="pw-confirm" type="password" autoComplete="new-password" className="setting-input w-56" aria-invalid={mismatch || undefined} value={confirmPw} onChange={(e) => setConfirmPw(e.target.value)} />} />
        </div>
        {error && <p className="setting-error" role="alert">{error}</p>}
      </SettingGroup>
      <SettingGroup title="投研工作区">
        <WorkspaceTransfer onRestored={onAudit} />
      </SettingGroup>
    </>
  )
}
