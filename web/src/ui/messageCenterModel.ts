// 消息中心点外面收起的判断（v8 G7 P2-7）。纯函数，测试见 messageCenterModel.test.mjs。

/**
 * 按下这些地方时不收起消息中心：
 *   - 弹窗（告警编辑、确认框）：在里面点击不算点外面；
 *   - 右上角的轻提示（告警触发的“去看盘 / 去行情 / 去美股页”、撤销、关闭）：消息中心开着时轻提示让到它左边（shell.css），
 *     按下就收起的话，轻提示会在松开鼠标之前跳回右边约 440px，松开时已不在按钮上，浏览器不触发点击，看起来就是“点了没反应”。
 *     跳转后由 hashchange 收起，不会盖住落地页。
 */
export const KEEP_MESSAGE_CENTER_OPEN = 'dialog, [role="dialog"], [role="alertdialog"], .mt-toast-stack'

export function keepsMessageCenterOpen(target: { closest(selector: string): unknown } | null | undefined): boolean {
  return !!target?.closest(KEEP_MESSAGE_CENTER_OPEN)
}
