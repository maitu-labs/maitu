import { useEffect, useRef, useState } from 'react'
import { applyChartTheme } from './chartStyle'
import { cssVar } from './cssVar'
import type { echarts, EChartsOption } from './echarts'
import { useTheme } from './theme'

export type { EChartsOption } from './echarts'

function withTheme(option: EChartsOption): EChartsOption {
  return applyChartTheme(option, cssVar)
}

// 坐标轴用自托管的 JetBrains Mono 绘制在 canvas 上；字体晚于首帧到达时 canvas 不会自动重绘，
// 所以等字体加载完再 setOption 一次（只在字体尚未就绪时触发）。
const monoFontReady: Promise<unknown> | null = (() => {
  try {
    const fonts = typeof document === 'undefined' ? undefined : document.fonts
    if (!fonts || fonts.check('12px "JetBrains Mono"')) return null
    return fonts.load('12px "JetBrains Mono"').catch(() => undefined)
  } catch {
    return null
  }
})()

type ECharts = typeof echarts
// 图表库约 220 kB（压缩后），页面代码和文字数据不等它：组件挂载时才取，取到后留着，之后的图同步画出。
let library: ECharts | null = null
let loading: Promise<ECharts> | null = null

/** 取图表库（只取一次），失败后下一次挂载会重取。 */
function loadLibrary(): Promise<ECharts> {
  loading ??= import('./echarts').then((m) => (library = m.echarts), (error: unknown) => {
    loading = null
    throw error
  })
  return loading
}

/** 通用 ECharts 容器，尺寸跟随容器宽度。 */
export default function EChart({
  option,
  height,
  onReady,
  replaceMerge,
}: {
  option: EChartsOption
  height: number
  onReady?: (chart: echarts.ECharts, lib: ECharts) => (() => void) | void
  replaceMerge?: string[]
}) {
  const el = useRef<HTMLDivElement>(null)
  const chart = useRef<echarts.ECharts | null>(null)
  const { theme } = useTheme()
  const onReadyRef = useRef(onReady)
  onReadyRef.current = onReady
  const [fontEpoch, setFontEpoch] = useState(0)
  const [lib, setLib] = useState<ECharts | null>(() => library)
  const [failed, setFailed] = useState<unknown>(null)

  useEffect(() => {
    if (lib) return
    let alive = true
    loadLibrary().then((loaded) => { if (alive) setLib(() => loaded) }, (error: unknown) => { if (alive) setFailed(error) })
    return () => { alive = false }
  }, [lib])

  useEffect(() => {
    if (!monoFontReady) return
    let alive = true
    void monoFontReady.then(() => { if (alive) setFontEpoch(1) })
    return () => { alive = false }
  }, [])

  useEffect(() => {
    const node = el.current
    if (!node || !lib) return
    const c = lib.init(node)
    chart.current = c
    const cleanup = onReadyRef.current?.(c, lib)
    const doResize = () => {
      if (!el.current || !chart.current) return
      const w = el.current.clientWidth
      if (w > 0) chart.current.resize({ width: w, height })
    }
    const ro = new ResizeObserver(doResize)
    ro.observe(node)
    const raf1 = requestAnimationFrame(doResize)
    const timer = window.setTimeout(doResize, 120)
    return () => {
      cleanup?.()
      cancelAnimationFrame(raf1)
      window.clearTimeout(timer)
      ro.disconnect()
      c.dispose()
      chart.current = null
    }
  }, [height, lib])

  useEffect(() => {
    const c = chart.current
    if (!c) return
    c.setOption(withTheme(option), replaceMerge ? { replaceMerge } : { notMerge: true })
    const raf = requestAnimationFrame(() => {
      if (el.current && chart.current && el.current.clientWidth > 0) {
        if (Math.abs(chart.current.getWidth() - el.current.clientWidth) > 2) {
          chart.current.resize({ width: el.current.clientWidth, height })
        }
      }
    })
    return () => cancelAnimationFrame(raf)
  }, [option, height, replaceMerge, theme, fontEpoch, lib])

  if (failed) throw failed // 交给错误边界提示并重试，和页面分块取不到时一样
  return <div ref={el} className="w-full min-w-0" style={{ height, width: '100%' }} />
}
