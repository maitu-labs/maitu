// 方案 M1 / U2：看盘页的美股（us 类别）入口。v5 W4 起美股是一级页面 #/us（pages/us/），这里只保留导出名给 A 股看盘页用：
// 旧地址 #/watch?kind=us&code=… 一般已由 navigationModel.resolveHash 改写到 #/us；万一落在看盘页，也渲染同一个美股三栏。
import { USView } from '../us/USPage'

export function USSecurityPage({ code }: { code: string }) {
  return <USView code={code} />
}
