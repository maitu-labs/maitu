import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent, type PointerEvent as ReactPointerEvent } from 'react'
import { useTheme } from '../../theme'
import { bandOf, COMPACT_FONT_MAX, headText, hitTest, layoutCloud, TILE_FONT_MAX, tileLabel, tileOf, type CloudData, type CloudHit, type CloudLayout, type Rect } from './cloudModel'

// v4 P6 云图画布（方案 7.1、2.1 修法 3）：Canvas 绘制 5,000 格，自写 squarify 布局，不注册 ECharts Treemap（ECharts 保持单分块）。
// 两层画布：底层画全部格子与文字（数据、主题、尺寸、放大、图例筛选变化时才重画）；上层只画悬停框与搜索定位的闪烁，
// 鼠标移动不重画 5,000 格。按 devicePixelRatio 缩放，高分屏文字不糊。命中测试走 cloudModel.hitTest（按层级逐级缩小）。

type Palette = { bands: string[]; inks: string[]; halt: string; haltInk: string; gap: string; focus: string }

function readPalette(): Palette {
  const css = getComputedStyle(document.documentElement)
  const v = (name: string) => css.getPropertyValue(name).trim()
  return {
    bands: [0, 1, 2, 3, 4, 5, 6].map((i) => v(`--cloud-b${i}`)),
    inks: [0, 1, 2, 3, 4, 5, 6].map((i) => v(`--cloud-i${i}`)),
    halt: v('--cloud-halt'),
    haltInk: v('--cloud-halt-ink'),
    gap: v('--cloud-gap') || v('--bg'),
    focus: v('--ink') || '#ffffff',
  }
}

const FONT = '"PingFang SC", "Microsoft YaHei", "Noto Sans CJK SC", system-ui, sans-serif'

function colorsOf(p: Palette, pct: number | null): { fill: string; ink: string } {
  const b = bandOf(pct)
  return b < 0 ? { fill: p.halt, ink: p.haltInk } : { fill: p.bands[b], ink: p.inks[b] }
}

/** 文字按实际宽度截断（标题行用；格子里的名字按 tileLabel 的估算只写全名或代码，省掉 5,000 次 measureText）。 */
function clipText(ctx: CanvasRenderingContext2D, text: string, width: number): string {
  if (ctx.measureText(text).width <= width) return text
  const chars = [...text]
  while (chars.length > 1 && ctx.measureText(`${chars.join('')}…`).width > width) chars.pop()
  return chars.length > 1 ? `${chars.join('')}…` : ''
}

export type CloudMapProps = {
  data: CloudData
  /** 放大到的一级行业（面包屑）；空为全图。 */
  zoom?: string | null
  /** 首页小图：每个二级行业最多 12 只、标题行更矮、不画“›”。 */
  compact?: boolean
  /** 图例筛选：只突出这一档（0–6），其余变淡。 */
  band?: number | null
  /** 外部指定的高亮格（固定浮窗、键盘选中）。 */
  active?: string | null
  /** 搜索定位：变化时让这只股票的格子闪 3 次。 */
  flash?: { code: string; key: number } | null
  /** 悬停目标变化（含移出为 null）；client 为鼠标在视口里的位置。 */
  onHover?: (hit: CloudHit | null, client: { x: number; y: number }) => void
  /** 鼠标在图上移动（浮窗跟随用，不触发重画）。 */
  onMove?: (client: { x: number; y: number }) => void
  onPick?: (hit: CloudHit, info: { touch: boolean; client: { x: number; y: number } }) => void
  /** 首次画完的耗时（毫秒），给性能验收用。 */
  onDrawn?: (ms: number, cells: number) => void
  className?: string
  label: string
}

export function CloudMap({ data, zoom = null, compact = false, band = null, active = null, flash = null, onHover, onMove, onPick, onDrawn, className = '', label }: CloudMapProps) {
  const box = useRef<HTMLDivElement>(null)
  const base = useRef<HTMLCanvasElement>(null)
  const over = useRef<HTMLCanvasElement>(null)
  const [size, setSize] = useState({ w: 0, h: 0 })
  const { theme } = useTheme()
  const hoverRef = useRef<CloudHit | null>(null)
  const firstDraw = useRef(true)

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const measure = () => setSize({ w: Math.floor(el.clientWidth), h: Math.floor(el.clientHeight) })
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const layout: CloudLayout = useMemo(
    () => layoutCloud(data, size.w, size.h, compact
      ? { zoom, maxPerSector: 12, groupHead: 15, sectorHead: 0, gap: 1 }
      : { zoom, groupHead: 20, sectorHead: 17, gap: 1 }),
    [data, size.w, size.h, zoom, compact],
  )

  // 底层：全部格子。
  useEffect(() => {
    const canvas = base.current
    if (!canvas || !size.w || !size.h) return
    const t0 = performance.now()
    const dpr = Math.min(window.devicePixelRatio || 1, 3)
    canvas.width = Math.round(size.w * dpr)
    canvas.height = Math.round(size.h * dpr)
    canvas.style.width = `${size.w}px`
    canvas.style.height = `${size.h}px`
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    const pal = readPalette()
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.fillStyle = pal.gap
    ctx.fillRect(0, 0, size.w, size.h)
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    const dim = (pct: number | null) => band != null && bandOf(pct) !== band
    for (const g of layout.groups) {
      const group = data.groups.find((x) => x.code === g.code)
      for (const s of g.sectors) {
        const sector = data.sectors.get(s.code)
        for (const c of s.stocks) {
          const st = data.stocks.get(c.code)
          if (!st) continue
          const { fill, ink } = colorsOf(pal, st.pct)
          ctx.globalAlpha = dim(st.pct) ? 0.16 : 1
          ctx.fillStyle = fill
          ctx.fillRect(c.x, c.y, Math.max(0, c.w - 1), Math.max(0, c.h - 1))
          if (st.approx && c.w > 6 && c.h > 6) {
            // 面积按成交额折算的格子画斜纹（方案：北交所缺估值不能悄悄消失，也不能和真实市值混为一谈）。
            ctx.save()
            ctx.beginPath()
            ctx.rect(c.x, c.y, c.w - 1, c.h - 1)
            ctx.clip()
            ctx.strokeStyle = ink
            ctx.globalAlpha *= 0.22
            ctx.lineWidth = 1
            ctx.beginPath()
            for (let d = -c.h; d < c.w; d += 6) {
              ctx.moveTo(c.x + d, c.y + c.h)
              ctx.lineTo(c.x + d + c.h, c.y)
            }
            ctx.stroke()
            ctx.restore()
          }
          // 小图字号上限低一些（仍是越大的格子字越大）；以前小图把字号 >14 的标签整个丢掉，最大的几格反而没名字。
          const lab = tileLabel(c.w - 1, c.h - 1, st.name, st.pct, st.price, { maxSize: compact ? COMPACT_FONT_MAX : TILE_FONT_MAX, code: st.code })
          if (lab) {
            ctx.fillStyle = ink
            const lh = lab.size * 1.12
            const top = c.y + (c.h - 1) / 2 - ((lab.lines.length - 1) * lh) / 2
            lab.lines.forEach((line, i) => {
              const isName = i < lab.nameLines
              ctx.font = `${isName ? 600 : 500} ${isName ? lab.size : lab.sub}px ${FONT}`
              ctx.fillText(line, c.x + (c.w - 1) / 2, top + i * lh)
            })
          }
        }
        ctx.globalAlpha = 1
        if (s.head && sector) {
          const { fill, ink } = colorsOf(pal, sector.pct)
          ctx.fillStyle = fill
          ctx.fillRect(s.head.x, s.head.y, s.head.w - 1, s.head.h - 1)
          ctx.fillStyle = ink
          ctx.textAlign = 'left'
          ctx.font = `600 12px ${FONT}`
          ctx.fillText(clipText(ctx, headText(sector, s.head.w > 150), s.head.w - 8), s.head.x + 4, s.head.y + s.head.h / 2)
          ctx.textAlign = 'center'
        }
      }
      if (g.head && group) {
        const { fill, ink } = colorsOf(pal, group.pct)
        ctx.fillStyle = fill
        ctx.fillRect(g.head.x, g.head.y, g.head.w - 1, g.head.h - 1)
        // 一级标题行压一条细底线，和二级标题分开层次。
        ctx.fillStyle = pal.gap
        ctx.fillRect(g.head.x, g.head.y + g.head.h - 1, g.head.w - 1, 1)
        ctx.fillStyle = ink
        ctx.textAlign = 'left'
        ctx.font = `600 ${compact ? 11 : 13}px ${FONT}`
        const more = !compact && !zoom ? ' ›' : ''
        ctx.fillText(clipText(ctx, headText(group, !compact && g.head.w > 170) + more, g.head.w - 8), g.head.x + 4, g.head.y + g.head.h / 2)
        ctx.textAlign = 'center'
      }
    }
    // 一级行业之间加粗分隔，看得出“行业 → 子行业”的层次。
    ctx.strokeStyle = pal.gap
    ctx.lineWidth = 2
    for (const g of layout.groups) ctx.strokeRect(g.x - 1, g.y - 1, g.w + 1, g.h + 1)
    const ms = performance.now() - t0
    if (firstDraw.current && layout.cells > 0) {
      firstDraw.current = false
      try { performance.measure('cloud-first-draw', { start: t0, end: t0 + ms }) } catch { /* 旧浏览器不支持 measure 选项 */ }
      onDrawn?.(ms, layout.cells)
    }
    box.current?.setAttribute('data-draw-ms', ms.toFixed(1))
    box.current?.setAttribute('data-cells', String(layout.cells))
  }, [layout, data, size.w, size.h, theme, band, compact, zoom, onDrawn])

  // 上层：悬停框、外部高亮、搜索闪烁。
  const paintOverlay = useCallback((flashOn = false, flashCode = '') => {
    const canvas = over.current
    if (!canvas || !size.w || !size.h) return
    const dpr = Math.min(window.devicePixelRatio || 1, 3)
    if (canvas.width !== Math.round(size.w * dpr)) {
      canvas.width = Math.round(size.w * dpr)
      canvas.height = Math.round(size.h * dpr)
      canvas.style.width = `${size.w}px`
      canvas.style.height = `${size.h}px`
    }
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.clearRect(0, 0, size.w, size.h)
    const pal = readPalette()
    const outline = (r: Rect, width: number) => {
      ctx.lineWidth = width
      ctx.strokeRect(r.x + width / 2, r.y + width / 2, Math.max(0, r.w - 1 - width), Math.max(0, r.h - 1 - width))
    }
    ctx.strokeStyle = pal.focus
    const hover = hoverRef.current
    if (hover) outline(hover.rect, 2)
    if (active && active !== (hover?.kind === 'stock' ? hover.code : '')) {
      const t = tileOf(layout, active)
      if (t) outline(t, 2)
    }
    if (flashOn && flashCode) {
      const t = tileOf(layout, flashCode)
      if (t) {
        ctx.lineWidth = 3
        ctx.strokeRect(t.x - 2, t.y - 2, t.w + 3, t.h + 3)
      }
    }
  }, [active, layout, size.w, size.h])

  useEffect(() => { paintOverlay() }, [paintOverlay])

  useEffect(() => {
    if (!flash?.code) return
    // 闪 3 次：亮、灭交替 6 拍（setTimeout 链，不用 setInterval，见 eslint 守卫）。
    let n = 0
    let timer = 0
    const tick = () => {
      paintOverlay(n < 6 && n % 2 === 0, flash.code)
      if (n++ < 6) timer = window.setTimeout(tick, 260)
    }
    tick()
    return () => window.clearTimeout(timer)
    // 只在 flash.key 变化时闪（同一只股票再搜一次也要闪）
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [flash?.key])

  const locate = (e: ReactPointerEvent<HTMLDivElement>) => {
    const rect = e.currentTarget.getBoundingClientRect()
    return { x: e.clientX - rect.left, y: e.clientY - rect.top }
  }
  const same = (a: CloudHit | null, b: CloudHit | null) => (a?.kind ?? '') === (b?.kind ?? '') && (a?.code ?? '') === (b?.code ?? '')

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.pointerType === 'touch') return
    const p = locate(e)
    const hit = hitTest(layout, p.x, p.y)
    const client = { x: e.clientX, y: e.clientY }
    if (!same(hit, hoverRef.current)) {
      hoverRef.current = hit
      paintOverlay()
      onHover?.(hit, client)
    }
    onMove?.(client)
    e.currentTarget.style.cursor = hit ? 'pointer' : 'default'
  }
  const onPointerLeave = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (hoverRef.current) {
      hoverRef.current = null
      paintOverlay()
      onHover?.(null, { x: e.clientX, y: e.clientY })
    }
  }
  const onClick = (e: ReactMouseEvent<HTMLDivElement>) => {
    const rect = e.currentTarget.getBoundingClientRect()
    const hit = hitTest(layout, e.clientX - rect.left, e.clientY - rect.top)
    const touch = (e.nativeEvent as PointerEvent).pointerType === 'touch'
    if (hit) onPick?.(hit, { touch, client: { x: e.clientX, y: e.clientY } })
  }

  return (
    <div ref={box} className={`cloud-canvas ${className}`} role="img" aria-label={label}
      onPointerMove={onPointerMove} onPointerLeave={onPointerLeave} onClick={onClick}>
      <canvas ref={base} aria-hidden />
      <canvas ref={over} aria-hidden className="cloud-canvas-over" />
    </div>
  )
}

/** 首页小图悬停的一行提示（compact 模式不出完整浮窗）。 */
export function compactHint(data: CloudData, hit: CloudHit | null): string {
  if (!hit) return ''
  if (hit.kind === 'stock') {
    const s = data.stocks.get(hit.code)
    const sector = data.sectors.get(hit.sector)
    if (!s) return ''
    return `${s.name} ${s.code} ${s.pct == null ? '停牌' : `${s.pct > 0 ? '+' : s.pct < 0 ? '−' : ''}${Math.abs(s.pct * 100).toFixed(2)}%`}${sector ? ` · ${sector.name}` : ''}`
  }
  const node = hit.kind === 'group-head' ? data.groups.find((g) => g.code === hit.code) : data.sectors.get(hit.code)
  return node ? headText(node, true) : ''
}

