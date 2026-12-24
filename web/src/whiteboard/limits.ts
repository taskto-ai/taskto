import type { LocalElement, Props } from './scene'

type Point = readonly [number, number]

export const MAX_FILL = 25_000
export const STROKE_POINTS = 20_000
const FILL_MARGIN = 0.99
const DEFAULT_STROKE = 2
const LEAST_GAP = 0.1
const SCAN_LINES = 400
const DRAWN_PIXELS = 4000
const SOLID_TURNS = 64
const BOXES = new Set(['rectangle', 'diamond', 'ellipse'])
const PATHS = new Set(['line', 'freedraw'])

function outline(points: readonly Point[]) {
  let last = points[points.length - 1]
  let [left, top] = points[0]
  let [right, bottom] = points[0]
  let length = 0
  for (const point of points) {
    const dx = point[0] - last[0]
    const dy = point[1] - last[1]
    length += Math.sqrt(dx * dx + dy * dy)
    last = point
    left = Math.min(left, point[0])
    right = Math.max(right, point[0])
    top = Math.min(top, point[1])
    bottom = Math.max(bottom, point[1])
  }
  return { length, left, top, width: right - left, height: bottom - top }
}

export function fillOf(element: Props): number {
  const { type, backgroundColor, fillStyle } = element
  if (!backgroundColor || backgroundColor === 'transparent') return 0
  const solid = !fillStyle || fillStyle === 'solid'
  let length = 0
  let longest = 0
  let detail = 1
  if (BOXES.has(String(type))) {
    if (solid) return 0
    const width = Math.abs(Number(element.width))
    const height = Math.abs(Number(element.height))
    length = 2 * (width + height)
    longest = Math.max(width, height)
    detail = Math.min(longest, DRAWN_PIXELS) / DRAWN_PIXELS
  } else if (PATHS.has(String(type))) {
    const points = element.points as readonly Point[]
    if (!points?.length) return 0
    const path = outline(points)
    if (solid) return (points.length * path.length) / Math.max(path.width + path.height, 1) / SOLID_TURNS
    length = path.length
    longest = Math.max(path.width, path.height)
  } else return 0
  const gap = Math.max(4 * Number(element.strokeWidth ?? DEFAULT_STROKE), LEAST_GAP)
  const lines = (length / gap) * (fillStyle === 'hachure' ? 1 : 2)
  return ((lines + length / SCAN_LINES) * detail * Math.min(longest, DRAWN_PIXELS)) / DRAWN_PIXELS
}

const drawable = (element: Props) => fillOf(element) <= MAX_FILL * FILL_MARGIN

export function drawableFill(element: Props): Props | null {
  if (drawable(element)) return null
  const solid = { fillStyle: 'solid' }
  return drawable({ ...element, ...solid }) ? solid : { backgroundColor: 'transparent' }
}

export const isLong = (element: LocalElement) =>
  element.type === 'freedraw' && ((element as LocalElement & Props).points as unknown[]).length > STROKE_POINTS

const pieceId = (id: string, n: number) => `${id.slice(0, 48)}-p${n}`

export function piecesOf(stroke: LocalElement): { first: Props; rest: Props[] } | null {
  const element = stroke as LocalElement & Props
  if (!isLong(stroke)) return null
  const points = element.points as readonly Point[]
  const pressures = (element.pressures ?? []) as readonly number[]
  const whole = outline(points)
  const groupIds = [...(element.groupIds as string[]), pieceId(element.id, 0)]
  const angle = Number(element.angle ?? 0)
  const pieces: Props[] = []
  for (let from = 0; from < points.length - 1; from += STROKE_POINTS - 1) {
    const [x, y] = points[from]
    const part = points.slice(from, from + STROKE_POINTS)
    const { left, top, width, height } = outline(part)
    const away = left + width / 2 - (whole.left + whole.width / 2)
    const down = top + height / 2 - (whole.top + whole.height / 2)
    pieces.push({
      points: part.map((point) => [point[0] - x, point[1] - y]),
      pressures: pressures.slice(from, from + STROKE_POINTS),
      x: Number(element.x) + x + away * (Math.cos(angle) - 1) - down * Math.sin(angle),
      y: Number(element.y) + y + away * Math.sin(angle) + down * (Math.cos(angle) - 1),
      width,
      height,
      groupIds,
    })
  }
  const [first, ...rest] = pieces
  return {
    first,
    rest: rest.map((piece, i) => ({ ...element, ...piece, id: pieceId(element.id, i + 1), index: null })),
  }
}

export const secondPiece = (id: string) => pieceId(id, 1)
