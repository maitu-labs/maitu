/** useQuery 收到 null 时不订阅，也不在后台任务结束后重新请求。 */
export function maintenanceKeys(advanced: boolean, metrics: boolean, sources: boolean) {
  return {
    stocks: advanced ? 'maintenance:stocks' : null,
    metrics: advanced && metrics ? 'maintenance:metrics' : null,
    sources: advanced && sources ? 'maintenance:sources' : null,
  }
}
