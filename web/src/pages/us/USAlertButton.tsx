// v8-G4：美股报价头右侧的“设告警”（方案 4.8，和 A 股看盘、加密报价头同位）。
// 复用盯盘告警弹窗（PriceAlerts.SetAlertButton）：弹窗顶部是美股现价，下面是 v7-W3 的百分比预设，常驻一句“仅美股常规时段监控”。
// 美股页只在美股插件运行时显示三栏（USPage → usReady），插件没装或停用时这个按钮不会出现。
import { SetAlertButton } from '../../PriceAlerts'

export function USAlertButton({ code, name }: { code: string; name: string }) {
  return (
    <span className="inline-flex" data-ux-block="price-alert">
      <SetAlertButton target={{ kind: 'us', code, name: name || code }} className="btn btn-ghost" />
    </span>
  )
}
