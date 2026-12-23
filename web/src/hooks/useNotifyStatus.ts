import { api } from '../api'
import { QUERY_KEYS, queryCache, useQuery } from './useQuery'

const fetchNotifyStatus = () => api.notifyStatus()

/** 推送渠道的可用情况（全站共用一份缓存）。enabled 为 false 时不请求。切回前台时过期会重取（别的标签页可能改过）。 */
export function useNotifyStatus(enabled = true) {
  return useQuery(enabled ? QUERY_KEYS.notifyStatus : null, fetchNotifyStatus, { staleMs: 15_000 }).data
}

/** 改了机器人或推送开关之后调用，让各处提示马上跟着变。 */
export function refreshNotifyStatus() {
  queryCache.invalidate(QUERY_KEYS.notifyStatus)
}
