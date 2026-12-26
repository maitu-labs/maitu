// v5 W4：美股页右栏（方案 5.5、6.3）：核心指数 + 热门中概 + 两行交易时段条。规则不再整栏写在这里，点“规则”打开 L3 抽屉。
// 数据：实时报价（推流 us:quote:*，由页面统一订阅后传进来）优先，还没有实时报价时用 /api/us/overnight 的收盘；
// 分组的代码与首页“隔夜美股”、宿主同步用的是同一组（job.USOvernight*）。
import { Info } from 'lucide-react'
import type { USOvernight, USQuote, USSecurityStatus } from '../../api'
import { pageHref } from '../../navigationModel'
import { FlashCell } from '../../ui/FlashCell'
import { HelpTip } from '../../ui/HelpTip'
import { Panel } from '../../ui/Panel'
import { SecName } from '../../ui/SecName'
import { US_CHINA, US_INDICES, type USRef } from '../watch/usWatchModel'
import { fmtSignedPct, overnightItems, toneOf, upDownCount, usBoardMeta, usNextOpenLine, usNextSpecialLine, usRows, usRulesLine, usSessionLine, type USRow } from './usPageModel'

type Tone = (v: number | null | undefined) => string

function BoardRows({ rows, active, tone, palette }: { rows: USRow[]; active: string; tone: Tone; palette: 'cn' | 'us' }) {
  return (
    <ul className="us-board">
      {rows.map((r) => (
        <li key={r.code}>
          <a href={pageHref('us', { code: r.code })} className="us-board-row" aria-current={r.code === active ? 'true' : undefined}>
            <SecName code={r.code} name={r.name} kind="us" className="us-board-name" />
            <span className="us-board-num">
              {r.price
                ? <FlashCell value={r.value} palette={palette} className={`mono ${tone(r.pct)}`}>{r.price}</FlashCell>
                : <span className="us-wait">取价中</span>}
              {r.pct != null && <span className={`mono us-board-pct ${tone(r.pct)}`}>{fmtSignedPct(r.pct)}</span>}
            </span>
          </a>
        </li>
      ))}
    </ul>
  )
}

function Board({ title, refs, groupKey, helpKey, quotes, overnight, active, tone, palette, showCount }: {
  title: string; refs: USRef[]; groupKey: string; helpKey: string; quotes: Record<string, USQuote>; overnight: USOvernight | null
  active: string; tone: Tone; palette: 'cn' | 'us'; showCount?: boolean
}) {
  const rows = usRows(refs, quotes, overnightItems(overnight, groupKey))
  // 元信息只写一样：核心指数写时间（“美东 12-18 收盘”），热门中概写涨跌家数（时间和上一张卡相同，不重复，也免得 268px 里折行）
  const count = showCount ? upDownCount(rows) : null
  const meta = count && count.known > 0
    ? <span className="us-updown mono"><span className={tone(1)}>{count.up} 涨</span> <span className={tone(-1)}>{count.down} 跌</span></span>
    : usBoardMeta(refs.map((r) => quotes[r.code]), overnight?.show ? overnight.date : undefined)
  return (
    <Panel title={title} meta={meta} helpKey={helpKey} data-ux-block={helpKey} className="us-card">
      <BoardRows rows={rows} active={active} tone={tone} palette={palette} />
    </Panel>
  )
}

export function USRightRail({ status, quotes, overnight, active, tone, palette, onOpenRules }: {
  status: USSecurityStatus; quotes: Record<string, USQuote>; overnight: USOvernight | null; active: string
  tone: Tone; palette: 'cn' | 'us'; onOpenRules: () => void
}) {
  const session = usSessionLine(status.today)
  const reopen = usNextOpenLine(status.today, status.nextOpenDay)
  // 下一个开市日自己就提前收盘时（感恩节次日），上一行已经写了，不再重复。
  const next = reopen && status.nextOpenDay?.date === status.nextSpecialDay?.date ? '' : usNextSpecialLine(status.today, status.nextSpecialDay)
  const rules = usRulesLine(status.rules)
  return (
    <div className="us-rail">
      <Board title="核心指数" refs={US_INDICES} groupKey="index" helpKey="us-indices" quotes={quotes} overnight={overnight} active={active} tone={tone} palette={palette} />
      <Board title="热门中概" refs={US_CHINA} groupKey="china" helpKey="us-china" quotes={quotes} overnight={overnight} active={active} tone={tone} palette={palette} showCount />
      <section className="us-session" data-ux-block="us-session" aria-label="美股交易时段">
        <div className="us-session-line">
          <span className="inline-flex items-center gap-1"><strong>常规时段</strong><HelpTip helpKey="us-session" label="美股交易时段" /></span>
          {session && <span className="mono">{session}</span>}
        </div>
        {reopen && <div className="us-session-line"><span>下次开市</span><span className="mono">{reopen}</span></div>}
        {next && <div className="us-session-line"><span>接下来</span><span className="mono">{next}</span></div>}
        <div className="us-session-line">
          <span>{rules}</span>
          <button type="button" className="us-link-btn" onClick={onOpenRules} aria-haspopup="dialog">
            规则<Info size={12} aria-hidden="true" />
          </button>
        </div>
      </section>
    </div>
  )
}

/** 给测试和其他地方复用：判断一组行情是涨是跌的配色类名。 */
export function toneClass(palette: { upClass: string; downClass: string }): Tone {
  return (v) => { const t = toneOf(v); return t === 'up' ? palette.upClass : t === 'down' ? palette.downClass : '' }
}
