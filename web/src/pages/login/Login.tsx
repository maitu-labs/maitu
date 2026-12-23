import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Eye, EyeOff, Gauge, KeyRound, Lock, Moon, ShieldCheck, Sun } from 'lucide-react'
import { api, ApiError } from '../../api'
import { loginInQueue, loginWaitText, MIN_PASSWORD_CHARS, passwordTooShort, secondsLeft } from '../../loginWait'
import { safeHref } from '../../ui/markdownModel'
import { FORGOT_PASSWORD_HREF } from '../../sourceLink'
import { useTheme } from '../../theme'

export default function Login({ needsSetup = false, onDone }: { needsSetup?: boolean; onDone: () => void }) {
  const [password, setPassword] = useState('')
  const [confirmPwd, setConfirmPwd] = useState('')
  const [setupToken, setSetupToken] = useState('')
  const [tokenRequired, setTokenRequired] = useState(needsSetup)
  const [showPwd, setShowPwd] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // 被限制时的截止时刻（毫秒）与剩余秒数：倒计时期间不能提交，提示里的秒数跟着走。
  const [waitUntil, setWaitUntil] = useState(0)
  const [waitLeft, setWaitLeft] = useState(0)
  const [queued, setQueued] = useState(false)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  const { theme, toggleTheme } = useTheme()

  // 本机回环直连可免令牌；其余来源（含 Docker、反向代理）必须填写数据目录下 setup-token 文件中的初始化令牌（令牌不写入日志）。
  useEffect(() => {
    if (!needsSetup) return
    let alive = true
    api.authStatus().then(
      (s) => { if (alive) setTokenRequired(s.setupTokenRequired !== false) },
      () => {},
    )
    return () => { alive = false }
  }, [needsSetup])

  useEffect(() => {
    if (waitLeft <= 0) return
    // 略多于 1 秒：保证每次剩余秒数都变小，效果会再次触发，直到归零。
    const timer = window.setTimeout(() => setWaitLeft(secondsLeft(waitUntil, Date.now())), 1020)
    return () => window.clearTimeout(timer)
  }, [waitUntil, waitLeft])

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (waitLeft > 0) return
    if (new TextEncoder().encode(password.trim()).length > 72) {
      setError('口令不能超过 72 字节（约 24 个汉字）')
      return
    }
    if (needsSetup) {
      if (tokenRequired && !setupToken.trim()) {
        setError('请填写初始化令牌')
        return
      }
      if (passwordTooShort(password)) {
        setError(`口令至少 ${MIN_PASSWORD_CHARS} 位`)
        return
      }
      if (password !== confirmPwd) {
        setError('两次输入的口令不一致')
        return
      }
    }
    setBusy(true)
    setError('')
    // 服务端一次最多让请求等 15 秒，等得久就先告诉用户在排队。
    const queueHint = needsSetup ? 0 : window.setTimeout(() => setQueued(true), 3000)
    try {
      if (needsSetup) {
        await api.authSetup(password, setupToken.trim())
      } else {
        await loginInQueue(() => api.login(password), {
          onQueued: () => setQueued(true),
          sleep: (ms) => new Promise((resolve) => { window.setTimeout(resolve, ms) }),
          active: () => mounted.current,
        })
      }
      onDone()
    } catch (err) {
      setError(err instanceof Error ? err.message : needsSetup ? '初始化失败' : '登录失败')
      const wait = err instanceof ApiError ? err.retryAfterSec : 0
      setWaitLeft(wait)
      setWaitUntil(Date.now() + wait * 1000)
      // 429 时口令没有被校验过，留着，等倒计时结束直接再点一次。
      if (!needsSetup && !(err instanceof ApiError && err.status === 429)) setPassword('')
    } finally {
      window.clearTimeout(queueHint)
      setBusy(false)
      setQueued(false)
    }
  }

  return (
    <div className="relative flex min-h-screen items-center justify-center overflow-hidden bg-[var(--bg)] px-4">
      <div
        className="pointer-events-none absolute -top-32 left-1/2 h-96 w-[38rem] -translate-x-1/2 rounded-full opacity-25 blur-3xl"
        style={{ background: 'radial-gradient(circle, var(--accent) 0%, transparent 70%)' }}
        aria-hidden
      />

      <button
        type="button"
        onClick={toggleTheme}
        title={theme === 'dark' ? '切换浅色模式' : '切换暗色模式'}
        aria-label={theme === 'dark' ? '切换浅色模式' : '切换暗色模式'}
        className="fixed top-5 right-5 flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] text-[var(--ink-2)] transition-colors hover:text-[var(--ink)]"
      >
        {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
      </button>

      <form
        className="relative z-10 flex w-full max-w-sm flex-col gap-5 rounded-2xl border border-[var(--line-strong)] bg-[var(--panel)] p-7 shadow-[var(--shadow-md)]"
        onSubmit={submit}
      >
        <div className="flex flex-col items-center gap-3 text-center">
          <span
            className="flex h-11 w-11 items-center justify-center rounded-xl shadow-md"
            style={{ background: 'linear-gradient(135deg, var(--t-cold-2) 0%, var(--accent) 52%, var(--t-hot-2) 100%)' }}
          >
            {needsSetup ? <ShieldCheck className="h-6 w-6 text-white" /> : <Gauge className="h-6 w-6 text-white" />}
          </span>
          <div>
            <h1 className="m-0 text-lg font-semibold tracking-tight text-[var(--ink)]">
              {needsSetup ? '脉图投研 · 设置登录口令' : '脉图投研 · Market Terminal'}
            </h1>
            <p className="mt-1 text-xs text-[var(--ink-2)]">
              {needsSetup ? (tokenRequired ? '第一次使用，请设置登录口令。先填初始化令牌：它在数据目录下的 setup-token 文件里，Docker 部署在宿主机上看挂载目录中的 data/setup-token' : '第一次使用，请设置登录口令') : '本地多市场量化投研、选股回测与模拟交易终端'}
            </p>
          </div>
        </div>

        {needsSetup && tokenRequired && (
          <label className="field">
            <span className="flex items-center gap-1.5 text-xs font-medium text-[var(--ink-2)]">
              <KeyRound className="h-3.5 w-3.5" />
              初始化令牌
            </span>
            <input
              type="text"
              name="setupToken"
              autoComplete="off"
              spellCheck={false}
              placeholder="粘贴 setup-token 文件中的令牌"
              value={setupToken}
              onChange={(e) => setSetupToken(e.target.value)}
              className="mono w-full"
            />
          </label>
        )}

        <label className="field">
          <span className="flex items-center gap-1.5 text-xs font-medium text-[var(--ink-2)]">
            <Lock className="h-3.5 w-3.5" />
            {needsSetup ? `登录口令（至少 ${MIN_PASSWORD_CHARS} 位）` : '登录口令'}
          </span>
          <div className="relative">
            <input
              type={showPwd ? 'text' : 'password'}
              name="password"
              autoComplete={needsSetup ? 'new-password' : 'current-password'}
              autoFocus
              placeholder={needsSetup ? `输入至少 ${MIN_PASSWORD_CHARS} 位口令` : '输入登录口令'}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full pr-10"
            />
            <button
              type="button"
              onClick={() => setShowPwd((v) => !v)}
              className="absolute top-1/2 right-2.5 -translate-y-1/2 text-[var(--ink-3)] hover:text-[var(--ink)]"
              aria-label="显示口令"
              aria-pressed={showPwd}
            >
              {showPwd ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
            </button>
          </div>
        </label>

        {needsSetup && (
          <label className="field">
            <span className="text-xs font-medium text-[var(--ink-2)]">再输一次登录口令</span>
            <input
              type={showPwd ? 'text' : 'password'}
              name="confirmPassword"
              autoComplete="new-password"
              placeholder="和上面一样"
              value={confirmPwd}
              onChange={(e) => setConfirmPwd(e.target.value)}
              className="w-full"
            />
          </label>
        )}

        {error && (
          <div className="error" role="alert">
            {loginWaitText(error, waitLeft)}
          </div>
        )}

        {queued && (
          <div className="text-xs text-[var(--ink-2)]" role="status">
            登录请求较多，已自动排队，轮到后会直接登录，请不要关闭页面。登录成功后，这台设备下次不用再排。
          </div>
        )}

        <button className="btn btn-primary h-10 w-full text-sm" disabled={busy || waitLeft > 0 || password === ''}>
          {queued ? '排队中…' : busy ? '处理中…' : waitLeft > 0 ? `${waitLeft} 秒后可再试` : needsSetup ? '设好并进入' : '进入终端'}
        </button>

        {!needsSetup && (
          <a className="text-center text-xs text-[var(--ink-2)] underline-offset-2 hover:underline" href={safeHref(FORGOT_PASSWORD_HREF)} target="_blank" rel="noopener noreferrer">
            忘了口令？看重设步骤
          </a>
        )}
      </form>
    </div>
  )
}
