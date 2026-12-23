import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { api, type StockBoards } from '../../api'
import { useLatest } from '../../hooks/useLatest'
import { pageHref } from '../../navigationModel'
import { showConceptTotal, splitBoardTags } from '../../tdxView'

// T1：个股标题附近的行业/概念标签（GET /api/stocks/{code}/boards，数据来自通达信板块同步）。
// 主行业 1 个 + 概念最多 5 个，有没露出来的概念时末尾写「概念 N」（悬停列出全部）。标签晚到半秒：只占名称右边剩下的地方，
// 放不下的整个收起、不折行，报价头的高度不变，下面的图表不被推动。
// v7-W3：主行业标签点进云图并定位这只股票（云图已有的深链 #/cloud?code=…，在它所在的行业里闪烁）；
// 概念标签在云图里没有对应范围，保持文字。
// 切换个股只发一次请求并取消上一个未完成请求；失败或无数据静默不显示，不阻塞看盘页。
export function StockBoardTags({ code }: { code: string }) {
  const [boards, setBoards] = useState<StockBoards | null>(null)
  const latest = useLatest()
  const box = useRef<HTMLSpanElement>(null)
  // 放不下的标签折到看不见的第二行：有标签的上边低于第一个，就是有被收起的。
  const [clipped, setClipped] = useState(false)
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const measure = () => {
      const items = Array.from(el.children) as HTMLElement[]
      setClipped(items.some((x) => x.offsetTop > items[0].offsetTop + 4))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [boards])
  useEffect(() => {
    setBoards(null)
    const task = latest.start()
    api.stockBoards(code, task.signal).then(
      (r) => { if (task.current()) setBoards(r) },
      () => {},
    )
  }, [code, latest])
  if (!boards || (!boards.industry && boards.concepts.length === 0)) return null
  const names = boards.concepts.map((c) => c.name)
  const tags = splitBoardTags(names, 5)
  return (
    <>
      <span ref={box} className="board-tags">
      {boards.industry && <a className="tag tag-muted no-underline hover:underline" href={pageHref('cloud', { code })} data-jump="board-tag"
        title={`主行业 ${boards.industry.code}（通达信）· 点击在云图里看这个行业`}>{boards.industry.name}</a>}
      {tags.visible.map((name, index) => <span key={`${name}-${index}`} className="tag tag-muted">{name}</span>)}
      </span>
      {showConceptTotal(names.length, tags.visible.length, clipped) && <span className="tag tag-muted" title={names.join('、')}>概念 {names.length}</span>}
    </>
  )
}
