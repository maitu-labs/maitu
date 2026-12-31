import { HoverTip } from '../ui/Term'
import { WATCH_SEARCH_LABEL, stripShowsWatchSearch } from './onboardingModel'
import { useOnboarding, WATCH_SEARCH_EVENT } from './useOnboarding'

export function WatchSearch({ ready, onClose, muted }: { ready: boolean; onClose?: () => void; muted?: boolean }) {
  if (!ready) return <HoverTip tip="证券清单和名称就绪后即可搜索。可在首页初始化进度里查看。">等待证券名录</HoverTip>
  return <button type="button" className={`btn ${muted ? 'btn-ghost' : 'btn-primary'}`} onClick={() => {
    onClose?.()
    window.dispatchEvent(new Event(WATCH_SEARCH_EVENT))
  }}>{WATCH_SEARCH_LABEL}</button>
}

export function EmptyWatchSearch() {
  const { data, error } = useOnboarding(true)
  if (!data && !error) return null
  if (stripShowsWatchSearch(data)) return <p className="today-empty" data-empty="">加自选后，在这里看行情和异动。</p>
  return <div className="p-3 text-xs" data-empty="">
    {data ? <WatchSearch ready={data.facts.searchReady} /> : '上手清单暂不可用，可从顶栏搜索股票。'}
  </div>
}
