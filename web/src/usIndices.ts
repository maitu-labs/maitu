// 与后端 job.USOvernightIndices 一致，供路由报价预览和看盘页共用。
export const US_INDICES = [
  ['SPX', '标普500'], ['NDX', '纳斯达克100'], ['DJI', '道琼斯'], ['IXIC', '纳斯达克综合'], ['SOX', '费城半导体'],
].map(([code, name]) => ({ code, name }))
