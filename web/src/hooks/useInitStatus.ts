import { api, type InitStatus } from '../api'
import { initPollMs } from '../initModel'
import { queryCache, useQuery } from './useQuery'

const INIT_KEY = 'init-status'

/**
 * 首次初始化的状态，给“数据不足”的提示用：正在后台补数据时写进度，不叫人再点一次。
 * 进行中或暂停时每 5 秒看一次，查询失败后降频到 15 秒，完成后停止。
 */
export function useInitStatus(initializing = false): InitStatus | undefined {
  return useInitQuery(initializing).data
}

export function useInitQuery(initializing = false) {
  const intervalMs = initPollMs(queryCache.get<InitStatus>(INIT_KEY), initializing)
  return useQuery<InitStatus>(INIT_KEY, () => api.initStatus(), { staleMs: 4_000, intervalMs })
}

/** 继续暂停的初始化，并让各处马上看到新状态。 */
export const resumeInit = () => changeInit('resume')

export async function changeInit(action: 'start' | 'pause' | 'resume'): Promise<void> {
  queryCache.set<InitStatus>(INIT_KEY, await api.initAction(action))
}
