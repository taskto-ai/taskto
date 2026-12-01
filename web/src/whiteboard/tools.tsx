import type { WhiteboardShape } from '../api'
import { type Key, useT } from '../i18n'
import type { IconName } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { hueClass, type LabelHue } from '../ui/Label'

export type Tool = 'select' | 'sticky' | 'rect' | 'ellipse' | 'arrow' | 'draw' | 'text'

const TOOLS: ReadonlyArray<{ tool: Tool; icon: IconName; key: Key }> = [
  { tool: 'select', icon: 'cursor', key: 'whiteboard.tools.select' },
  { tool: 'sticky', icon: 'sticky', key: 'whiteboard.tools.sticky' },
  { tool: 'rect', icon: 'square', key: 'whiteboard.tools.rect' },
  { tool: 'ellipse', icon: 'circle', key: 'whiteboard.tools.ellipse' },
  { tool: 'arrow', icon: 'arrow', key: 'whiteboard.tools.arrow' },
  { tool: 'draw', icon: 'pen', key: 'whiteboard.tools.draw' },
  { tool: 'text', icon: 'text', key: 'whiteboard.tools.text' },
]

export const TOOL_COLORS: readonly LabelHue[] = ['amber', 'blue', 'green', 'pink', 'teal', 'violet']

export const newShapeId = (): string =>
  globalThis.crypto?.randomUUID?.() ?? `s${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`

export function Toolbar({
  tool,
  color,
  selected,
  onTool,
  onColor,
  onDelete,
  onOrder,
}: {
  tool: Tool
  color: LabelHue
  selected: string | null
  onTool: (tool: Tool) => void
  onColor: (color: LabelHue) => void
  onDelete: () => void
  onOrder: (to: 'front' | 'back') => void
}) {
  const t = useT()
  return (
    <div className="wb-tools" role="toolbar">
      {TOOLS.map(({ tool: name, icon, key }) => (
        <IconButton
          key={name}
          icon={icon}
          label={t(key)}
          size="sm"
          aria-pressed={tool === name}
          onClick={() => onTool(name)}
        />
      ))}
      <span className="wb-tools-sep" aria-hidden="true" />
      {TOOL_COLORS.map((hue) => (
        <button
          key={hue}
          type="button"
          className={`wb-swatch ${hueClass(hue)}`}
          aria-pressed={color === hue}
          aria-label={t(`whiteboard.tools.color.${hue}`)}
          onClick={() => onColor(hue)}
        >
          <span className="wb-swatch-dot" aria-hidden="true" />
        </button>
      ))}
      <span className="wb-tools-sep" aria-hidden="true" />
      <IconButton
        icon="to-front"
        label={t('whiteboard.tools.front')}
        size="sm"
        disabled={!selected}
        onClick={() => onOrder('front')}
      />
      <IconButton
        icon="to-back"
        label={t('whiteboard.tools.back')}
        size="sm"
        disabled={!selected}
        onClick={() => onOrder('back')}
      />
      <IconButton icon="trash" label={t('whiteboard.tools.delete')} size="sm" disabled={!selected} onClick={onDelete} />
    </div>
  )
}

const bounds = (points: ReadonlyArray<readonly [number, number]>) => {
  const xs = points.map(([x]) => x)
  const ys = points.map(([, y]) => y)
  const x = Math.min(...xs)
  const y = Math.min(...ys)
  return { x, y, w: Math.max(...xs) - x, h: Math.max(...ys) - y }
}

export function shapeFromDrag(
  tool: 'sticky' | 'rect' | 'ellipse' | 'arrow' | 'draw',
  color: LabelHue,
  id: string,
  from: { x: number; y: number },
  to: { x: number; y: number },
  points: ReadonlyArray<readonly [number, number]>,
): WhiteboardShape | null {
  if (tool === 'arrow' || tool === 'draw') {
    if (points.length < 2) return null
    const box = bounds(points)
    const all = points.map(([x, y]) => [x, y] as [number, number])
    return { id, type: tool, ...box, rotation: 0, color, points: all }
  }
  const x = Math.min(from.x, to.x)
  const y = Math.min(from.y, to.y)
  const w = Math.abs(to.x - from.x)
  const h = Math.abs(to.y - from.y)
  if (w < 4 && h < 4) return null
  return { id, type: tool, x, y, w, h, rotation: 0, color }
}

export type Corner = 'nw' | 'ne' | 'sw' | 'se'
export const HANDLE_PX = 10

const RESIZABLE = new Set(['sticky', 'rect', 'ellipse', 'text'])

export const canResize = (shape: WhiteboardShape) => RESIZABLE.has(shape.type)

export function corners(shape: WhiteboardShape): Record<Corner, { x: number; y: number }> {
  return {
    nw: { x: shape.x, y: shape.y },
    ne: { x: shape.x + shape.w, y: shape.y },
    sw: { x: shape.x, y: shape.y + shape.h },
    se: { x: shape.x + shape.w, y: shape.y + shape.h },
  }
}

export function hitCorner(shape: WhiteboardShape, at: { x: number; y: number }, scale: number): Corner | null {
  if (!canResize(shape)) return null
  const tol = HANDLE_PX / scale / 2
  for (const [corner, c] of Object.entries(corners(shape)) as Array<[Corner, { x: number; y: number }]>) {
    if (Math.abs(at.x - c.x) <= tol && Math.abs(at.y - c.y) <= tol) return corner
  }
  return null
}

const distanceToSegment = (p: { x: number; y: number }, a: { x: number; y: number }, b: { x: number; y: number }) => {
  const dx = b.x - a.x
  const dy = b.y - a.y
  const len = dx * dx + dy * dy
  if (len < 1e-9) return Math.hypot(p.x - a.x, p.y - a.y)
  const t = Math.min(1, Math.max(0, ((p.x - a.x) * dx + (p.y - a.y) * dy) / len))
  return Math.hypot(p.x - (a.x + t * dx), p.y - (a.y + t * dy))
}

export function hitShape(shapes: readonly WhiteboardShape[], at: { x: number; y: number }, scale: number) {
  const tol = HANDLE_PX / scale / 2
  for (let i = shapes.length - 1; i >= 0; i--) {
    const s = shapes[i]
    if (s.type === 'arrow' || s.type === 'draw') {
      const pts = s.points ?? []
      for (let j = 1; j < pts.length; j++) {
        if (distanceToSegment(at, { x: pts[j - 1][0], y: pts[j - 1][1] }, { x: pts[j][0], y: pts[j][1] }) <= tol)
          return s
      }
      if (pts.length === 1 && Math.hypot(at.x - pts[0][0], at.y - pts[0][1]) <= tol) return s
      continue
    }
    if (s.type === 'text' && !s.text) continue
    if (s.type === 'ellipse') {
      const rx = Math.max(s.w / 2, 1)
      const ry = Math.max(s.h / 2, 1)
      const dx = (at.x - (s.x + s.w / 2)) / rx
      const dy = (at.y - (s.y + s.h / 2)) / ry
      if (dx * dx + dy * dy <= 1) return s
      continue
    }
    if (at.x >= s.x - tol && at.x <= s.x + s.w + tol && at.y >= s.y - tol && at.y <= s.y + s.h + tol) return s
  }
  return null
}

export function resizeSet(
  shape: WhiteboardShape,
  corner: Corner,
  at: { x: number; y: number },
): Pick<WhiteboardShape, 'x' | 'y' | 'w' | 'h'> {
  const c = corners(shape)
  const fixed = {
    x: corner === 'nw' || corner === 'sw' ? c.se.x : c.sw.x,
    y: corner === 'nw' || corner === 'ne' ? c.se.y : c.ne.y,
  }
  return {
    x: Math.min(fixed.x, at.x),
    y: Math.min(fixed.y, at.y),
    w: Math.max(4, Math.abs(at.x - fixed.x)),
    h: Math.max(4, Math.abs(at.y - fixed.y)),
  }
}
