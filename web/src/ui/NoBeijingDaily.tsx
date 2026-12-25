import { safeHref } from './markdownModel'
import { IMPORT_BARS_HREF, NO_BEIJING_DAILY } from '../dailySource'

/** “内置数据源没有北交所的历史日线，可以自己导入”，后半句链到导入说明。 */
export function NoBeijingDaily() {
  return <span>{NO_BEIJING_DAILY}，可以<a href={safeHref(IMPORT_BARS_HREF)} target="_blank" rel="noreferrer noopener" className="text-[var(--accent)] underline underline-offset-2">自己导入</a></span>
}
