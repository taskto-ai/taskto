import type { WhiteboardShape } from '../api'
import { type Key, useT } from '../i18n'
import type { IconName } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { hueClass, type LabelHue } from '../ui/Label'
import { TEXT_BASE_PX, TEXT_FONT_PX, TEXT_LINE_PX } from './shape'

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
    <fieldset className="wb-tools" aria-label={t('whiteboard.tools.label')}>
      <div className="wb-tools-group">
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
      </div>
      <div className="wb-tools-group">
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
      </div>
      <div className="wb-tools-group">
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
        <IconButton
          icon="trash"
          label={t('whiteboard.tools.delete')}
          size="sm"
          disabled={!selected}
          onClick={onDelete}
        />
      </div>
    </fieldset>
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

export function shapeTypeKey(type: string): Key | null {
  if (type === 'sticky') return 'whiteboard.tools.sticky'
  if (type === 'rect') return 'whiteboard.tools.rect'
  if (type === 'ellipse') return 'whiteboard.tools.ellipse'
  if (type === 'arrow') return 'whiteboard.tools.arrow'
  if (type === 'draw') return 'whiteboard.tools.draw'
  if (type === 'text') return 'whiteboard.tools.text'
  return null
}

const TEXT_CHAR_PX = TEXT_FONT_PX * 0.6
const TEXT_DESCENT_PX = 6

export function textBounds(shape: WhiteboardShape) {
  const ls = (shape.text ?? '').split('\n')
  let chars = 0
  for (const l of ls) chars = Math.max(chars, l.length)
  return {
    w: Math.max(chars * TEXT_CHAR_PX, 4),
    h: TEXT_BASE_PX + (ls.length - 1) * TEXT_LINE_PX + TEXT_DESCENT_PX,
  }
}

export function moveSet(shape: WhiteboardShape, dx: number, dy: number) {
  const set: Record<string, unknown> = { x: shape.x + dx, y: shape.y + dy }
  if (shape.points) set.points = shape.points.map(([px, py]) => [px + dx, py + dy])
  return set
}

const turn = (deg: number, dx: number, dy: number) => {
  const c = Math.cos((deg * Math.PI) / 180)
  const s = Math.sin((deg * Math.PI) / 180)
  return { x: dx * c - dy * s, y: dx * s + dy * c }
}

const boxToBoard = (shape: WhiteboardShape, px: number, py: number) => {
  if (!shape.rotation) return { x: shape.x + px, y: shape.y + py }
  const off = turn(shape.rotation, px - shape.w / 2, py - shape.h / 2)
  return { x: shape.x + shape.w / 2 + off.x, y: shape.y + shape.h / 2 + off.y }
}

const boardToBox = (shape: WhiteboardShape, at: { x: number; y: number }) => {
  if (!shape.rotation) return { x: at.x - shape.x, y: at.y - shape.y }
  const cx = shape.x + shape.w / 2
  const cy = shape.y + shape.h / 2
  const off = turn(-shape.rotation, at.x - cx, at.y - cy)
  return { x: cx + off.x - shape.x, y: cy + off.y - shape.y }
}

export function corners(shape: WhiteboardShape): Record<Corner, { x: number; y: number }> {
  return {
    nw: boxToBoard(shape, 0, 0),
    ne: boxToBoard(shape, shape.w, 0),
    sw: boxToBoard(shape, 0, shape.h),
    se: boxToBoard(shape, shape.w, shape.h),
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
      const cx = s.x + s.w / 2
      const cy = s.y + s.h / 2
      const off = turn(-s.rotation, at.x - cx, at.y - cy)
      const p = s.rotation ? { x: cx + off.x, y: cy + off.y } : at
      for (let j = 1; j < pts.length; j++) {
        if (distanceToSegment(p, { x: pts[j - 1][0], y: pts[j - 1][1] }, { x: pts[j][0], y: pts[j][1] }) <= tol)
          return s
      }
      if (pts.length === 1 && Math.hypot(p.x - pts[0][0], p.y - pts[0][1]) <= tol) return s
      continue
    }
    if (s.type === 'text') {
      if (!s.text) continue
      const b = textBounds(s)
      const local = boardToBox(s, at)
      if (local.x >= -tol && local.x <= b.w + tol && local.y >= -tol && local.y <= b.h + tol) return s
      continue
    }
    const local = boardToBox(s, at)
    if (s.type === 'ellipse') {
      const rx = Math.max(s.w / 2, 1)
      const ry = Math.max(s.h / 2, 1)
      const dx = (local.x - s.w / 2) / rx
      const dy = (local.y - s.h / 2) / ry
      if (dx * dx + dy * dy <= 1) return s
      continue
    }
    if (local.x >= -tol && local.x <= s.w + tol && local.y >= -tol && local.y <= s.h + tol) return s
  }
  return null
}

const OPPOSITE: Record<Corner, Corner> = { nw: 'se', ne: 'sw', sw: 'ne', se: 'nw' }

const cornerLocal = (shape: Pick<WhiteboardShape, 'w' | 'h'>, corner: Corner) =>
  corner === 'nw'
    ? { x: 0, y: 0 }
    : corner === 'ne'
      ? { x: shape.w, y: 0 }
      : corner === 'sw'
        ? { x: 0, y: shape.h }
        : { x: shape.w, y: shape.h }

export function resizeSet(
  shape: WhiteboardShape,
  corner: Corner,
  at: { x: number; y: number },
): Pick<WhiteboardShape, 'x' | 'y' | 'w' | 'h'> {
  const held = OPPOSITE[corner]
  const from = cornerLocal(shape, held)
  const local = boardToBox(shape, at)
  const x0 = Math.min(from.x, local.x)
  const y0 = Math.min(from.y, local.y)
  const w = Math.max(4, Math.abs(local.x - from.x))
  const h = Math.max(4, Math.abs(local.y - from.y))
  const heldNow = { x: from.x - x0, y: from.y - y0 }
  const off = turn(shape.rotation, heldNow.x - w / 2, heldNow.y - h / 2)
  const heldAt = corners(shape)[held]
  return {
    x: heldAt.x - w / 2 - off.x,
    y: heldAt.y - h / 2 - off.y,
    w,
    h,
  }
}
