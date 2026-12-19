// v6-W1b：多因子方案并入“策略跟踪”分段的绑定列表（SimFollow.tsx 的 SimFollowPanel），和别的策略一样绑定、出提案、立即试算，
// 不再单独一个“多因子方案调仓”面板（方案 6.5 删掉的第 19 块）。Sim.tsx 里的挂载点由 W5b 删除；删除前这里什么也不渲染。
export default function SimMultiFactorPanel(_props: { accountId: number; onPlaced: () => void }) {
  return null
}
