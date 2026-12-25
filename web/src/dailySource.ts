// 北交所股票的日线说明：内置的几个行情源都没有北交所历史日线，实时报价照常。
// 看盘页、K 线读盘和云图悬停共用同一句，不写“正在补齐”让人空等。
import { SOURCE_REPO } from './sourceLink.ts'

/** 与后端 ds.IsBeijingShare 同一口径：现行 920 号段和仍见于历史行情的旧号段。 */
export const isBeijingShare = (code: string): boolean => /^(?:(?:43|83|87|88)\d{4}|920\d{3})$/.test(code)

export const NO_BEIJING_DAILY = '内置数据源没有北交所的历史日线'

/** 导入自备日线的格式与命令。 */
export const IMPORT_BARS_HREF = `${SOURCE_REPO}/blob/main/docs/import.md`
