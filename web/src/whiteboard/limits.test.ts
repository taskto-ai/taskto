import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { drawableFill, fillOf, MAX_FILL, piecesOf, STROKE_POINTS } from './limits'
import type { LocalElement, Props } from './scene'

type Sample = { name: string; drawn: boolean; element: Props & { scribble?: [number, number] } }
const samples: Sample[] = JSON.parse(readFileSync('../internal/whiteboard/scene/testdata/fills.json', 'utf8'))

const scribble = ([n, size]: [number, number]) =>
  Array.from({ length: n }, (_, i) => (i ? [((i - 1) * 7919) % size, ((i - 1) * 104729) % size] : [0, 0]))

test.each(samples)('$name costs here what it costs on the server', ({ drawn, element }) => {
  const shape = { ...element, ...(element.scribble ? { points: scribble(element.scribble) } : {}) }
  expect(fillOf(shape) <= MAX_FILL).toBe(drawn)
  const cheaper = drawableFill(shape)
  if (drawn) expect(cheaper).toBeNull()
  else expect(fillOf({ ...shape, ...cheaper })).toBeLessThanOrEqual(MAX_FILL)
})

const stroke = (n: number, more: Props = {}) =>
  ({
    id: 'stroke',
    type: 'freedraw',
    x: 10,
    y: 20,
    angle: 0,
    groupIds: ['g'],
    points: Array.from({ length: n }, (_, i) => [i, (i * i) % 97]),
    pressures: Array.from({ length: n }, (_, i) => i),
    ...more,
  }) as unknown as LocalElement

test.each([0, 1.2])(
  'a stroke too long for one element is split and every point stays where it was (turned %f)',
  (angle) => {
    const whole = stroke(STROKE_POINTS * 2 + 500, { angle })
    const split = piecesOf(whole)
    if (!split) throw new Error('not split')
    const pieces = [split.first, ...split.rest] as Array<Record<string, never> & { points: number[][] }>
    expect(pieces).toHaveLength(3)
    const placed = (at: Props, points: number[][]) => {
      const xs = points.map(([x]) => x)
      const ys = points.map(([, y]) => y)
      const cx = (Math.min(...xs) + Math.max(...xs)) / 2
      const cy = (Math.min(...ys) + Math.max(...ys)) / 2
      const turn = ([x, y]: number[]) => [
        Number(at.x) + cx + (x - cx) * Math.cos(angle) - (y - cy) * Math.sin(angle),
        Number(at.y) + cy + (x - cx) * Math.sin(angle) + (y - cy) * Math.cos(angle),
      ]
      return points.map(turn)
    }
    const sample = (points: number[][]) => points.filter((_, i) => i % 499 === 0)
    const before = placed(whole as unknown as Props, (whole as unknown as { points: number[][] }).points)
    const after = pieces.flatMap((piece, i) => placed(piece, piece.points).slice(i ? 1 : 0))
    expect(after).toHaveLength(before.length)
    for (const [i, [x, y]] of sample(after).entries()) {
      expect(x).toBeCloseTo(sample(before)[i][0], 5)
      expect(y).toBeCloseTo(sample(before)[i][1], 5)
    }
    expect(new Set(pieces.map((piece) => JSON.stringify(piece.groupIds))).size).toBe(1)
    expect(pieces.flatMap((piece, i) => (piece.pressures as number[]).slice(i ? 1 : 0))).toHaveLength(before.length)
  },
)

test('a stroke that fits is left whole', () => {
  expect(piecesOf(stroke(STROKE_POINTS))).toBeNull()
})
