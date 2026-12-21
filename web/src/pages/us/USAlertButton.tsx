// v8-G4：美股报价头右侧的“设告警”（方案 4.8，和 A 股看盘、加密报价头同位）。
// 复用盯盘告警弹窗（PriceAlerts.SetAlertButton）：弹窗顶部是美股现价，下面是 v7-W3 的百分比预设，常驻一句“仅美股常规时段监控”。
// 美股页只在美股插件运行时显示三栏（USPage → usReady），插件没装或停用时这个按钮不会出现。
// 1366 宽以下只留铃铛图标（文字字号为 0，读屏仍读“设告警”，悬停有提示），和加密报价头同一写法；图标按钮收紧内边距并抵掉两侧各 2px 间距，
// 1280 宽时报价头（AAPL 这类三位数股价）仍是一行。实测：不加按钮时右侧余 33px，加文字按钮多出 45px，图标按钮约多出 22px。
import { SetAlertButton } from '../../PriceAlerts'

export function USAlertButton({ code, name }: { code: string; name: string }) {
  return (
    <span className="inline-flex max-[1366px]:-mx-0.5" data-ux-block="price-alert" title="设价格告警">
      <SetAlertButton target={{ kind: 'us', code, name: name || code }} className="btn btn-ghost max-[1366px]:gap-0 max-[1366px]:px-1 max-[1366px]:text-[0px]" />
    </span>
  )
}
