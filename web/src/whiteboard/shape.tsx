import type { WhiteboardShape } from '../api'
import { hueClass, type LabelHue } from '../ui/Label'

const HEAD = 9

export const TEXT_FONT_PX = 20
export const TEXT_BASE_PX = 14
export const TEXT_LINE_PX = 18

const lines = (text: string | undefined) => (text === undefined ? [] : text.split('\n'))

const pointsOf = (shape: WhiteboardShape) => (shape.points ?? []).map(([x, y]) => `${x},${y}`).join(' ')

function arrowHead(shape: WhiteboardShape): string {
  const pts = shape.points ?? []
  if (pts.length < 2) return ''
  const [x, y] = pts[pts.length - 1]
  const [px, py] = pts[pts.length - 2]
  const dx = x - px
  const dy = y - py
  const len = Math.hypot(dx, dy)
  if (len < 0.01) return ''
  const ux = dx / len
  const uy = dy / len
  const left = `${x - ux * HEAD - uy * HEAD * 0.6},${y - uy * HEAD + ux * HEAD * 0.6}`
  const right = `${x - ux * HEAD + uy * HEAD * 0.6},${y - uy * HEAD - ux * HEAD * 0.6}`
  return `M${left} L${x},${y} L${right}`
}

function ArrowAndHead({ shape }: { shape: WhiteboardShape }) {
  return (
    <>
      <polyline className="wb-shape-stroke" points={pointsOf(shape)} />
      <path className="wb-shape-stroke" d={arrowHead(shape)} />
    </>
  )
}

export function ShapeView({ shape }: { shape: WhiteboardShape }) {
  const hue = hueClass(shape.color as LabelHue)
  const half = `${shape.w / 2} ${shape.h / 2}`
  const center = `${shape.x + shape.w / 2} ${shape.y + shape.h / 2}`
  const turn = shape.rotation ? ` rotate(${shape.rotation} ${half})` : ''
  const at = `translate(${shape.x} ${shape.y})${turn}`
  switch (shape.type) {
    case 'sticky':
      return (
        <g className={`wb-shape ${hue}`} data-shape={shape.id} transform={at}>
          <rect className="wb-shape-box" width={shape.w} height={shape.h} rx={6} />
          {lines(shape.text).map((line, i) => {
            const y = 16 + i * 16
            return (
              <text key={y} className="wb-shape-note" x={8} y={y}>
                {line}
              </text>
            )
          })}
        </g>
      )
    case 'rect':
      return (
        <g className={`wb-shape ${hue}`} data-shape={shape.id} transform={at}>
          <rect className="wb-shape-line" width={shape.w} height={shape.h} rx={3} />
        </g>
      )
    case 'ellipse':
      return (
        <g className={`wb-shape ${hue}`} data-shape={shape.id} transform={at}>
          <ellipse className="wb-shape-line" cx={shape.w / 2} cy={shape.h / 2} rx={shape.w / 2} ry={shape.h / 2} />
        </g>
      )
    case 'arrow':
      return (
        <g
          className={`wb-shape ${hue}`}
          data-shape={shape.id}
          transform={shape.rotation ? `rotate(${shape.rotation} ${center})` : undefined}
        >
          <ArrowAndHead shape={shape} />
        </g>
      )
    case 'draw':
      return (
        <g
          className={`wb-shape ${hue}`}
          data-shape={shape.id}
          transform={shape.rotation ? `rotate(${shape.rotation} ${center})` : undefined}
        >
          <polyline className="wb-shape-stroke" points={pointsOf(shape)} />
        </g>
      )
    case 'text':
      return (
        <g className={`wb-shape ${hue}`} data-shape={shape.id} transform={at}>
          {lines(shape.text).map((line, i) => {
            const y = TEXT_BASE_PX + i * TEXT_LINE_PX
            return (
              <text key={y} className="wb-shape-text" x={0} y={y}>
                {line}
              </text>
            )
          })}
        </g>
      )
  }
}
