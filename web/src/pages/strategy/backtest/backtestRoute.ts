import { parsePrefill } from '../../../multiFactor'

// v5 W8（方案 5.3、6.6）：温度计实验室（lab，参数网格）和多策略母组合（combo）迁进策略回测，成为第 5、6 个工作台。
// v6-W7：旧的“策略回测”页删掉；工作台键只给 BacktestWorkbench 的 data-workbench 和高级工具页用，旧地址的跳转在 navigationModel.strategyCompat。
export type Workbench = 'thermo' | 'custom' | 'rotation' | 'multifactor' | 'lab' | 'combo'

const WORKBENCHES: readonly Workbench[] = ['thermo', 'custom', 'rotation', 'multifactor', 'lab', 'combo']

/** 地址里的 workbench 参数是不是认得的工作台（thermo 是缺省，地址里不写）。 */
export function isWorkbench(value: string | null | undefined): value is Workbench {
  return WORKBENCHES.includes(value as Workbench)
}

/** v4 P12：自定义回测的预填标的（P13 命令面板“回测这只”生成 ?target=stock:600519）。 */
export type BacktestTarget = { kind: 'stock' | 'fund'; code: string }

/** 解析 ?target=<kind>:<6 位代码>；kind 只认 stock / fund，其余或格式不对返回 undefined。 */
export function parseBacktestTarget(raw: string | null | undefined): BacktestTarget | undefined {
  const m = /^(stock|fund):(\d{6})$/.exec((raw ?? '').trim())
  return m ? { kind: m[1] as BacktestTarget['kind'], code: m[2] } : undefined
}

/** 编辑页新建策略时从地址带进来的预填（v6-W7：旧“策略回测”页的 target / universe / mf 跳到 #/strategy/edit?kind=… 后照带）。 */
export type EditPrefill = { target?: BacktestTarget; pool?: string[]; mf?: ReturnType<typeof parsePrefill> }

/**
 * #/strategy/edit?kind=rule&target=stock:600519、?kind=rotation&universe=510300,159915、?kind=multifactor&mf={…} 的预填；
 * 预填只属于对应的 kind（条件择时只认 target，轮动只认至少 2 只的标的池，多因子只认 mf），别的忽略。没有预填返回 undefined。
 */
export function parseEditPrefill(search: string, kind: string | null | undefined): EditPrefill | undefined {
  const query = new URLSearchParams(search)
  if (kind === 'rule') {
    const target = parseBacktestTarget(query.get('target'))
    return target ? { target } : undefined
  }
  if (kind === 'rotation') {
    const pool = [...new Set((query.get('universe') ?? '').split(',').filter(code => /^\d{6}$/.test(code)))].slice(0, 12)
    return pool.length > 1 ? { pool } : undefined
  }
  if (kind === 'multifactor') {
    const mf = parsePrefill(query.get('mf'))
    return mf ? { mf } : undefined
  }
  return undefined
}
