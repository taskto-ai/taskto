import { expect, test } from 'vitest'
import type { LocalElement } from './scene'
import { describe } from './shapeList'

const scene = (...elements: Array<Record<string, unknown>>) => elements as unknown as LocalElement[]

test('each shape is listed once, with its whole text and not only the first line', () => {
  const shapes = describe(
    scene(
      { id: 'n', type: 'rectangle', backgroundColor: '#ffec99' },
      { id: 'nt', type: 'text', containerId: 'n', originalText: 'Launch\nplan', text: 'Lau\nnch\nplan' },
      { id: 'r', type: 'rectangle', backgroundColor: 'transparent' },
      { id: 'f', type: 'freedraw' },
      { id: 'w', type: 'text', containerId: null, text: 'words' },
      { id: 'm', type: 'frame', name: 'Area' },
    ),
  )
  expect(shapes.map(({ id, kind, label, canHoldText }) => [id, kind, label, canHoldText])).toEqual([
    ['n', 'note', 'Launch plan', true],
    ['r', 'rectangle', '', true],
    ['f', 'drawing', '', false],
    ['w', 'text', 'words', true],
    ['m', 'frame', 'Area', true],
  ])
  expect(shapes[0].text).toBe('Launch\nplan')
})

test('a second label of a shape is listed too, whichever comes first in the scene', () => {
  const shapes = describe(
    scene(
      { id: 'second', type: 'text', containerId: 'n', originalText: 'Bob’s' },
      { id: 'first', type: 'text', containerId: 'n', originalText: 'Ana’s' },
      {
        id: 'n',
        type: 'ellipse',
        boundElements: [
          { id: 'first', type: 'text' },
          { id: 'second', type: 'text' },
        ],
      },
    ),
  )
  expect(shapes.map((shape) => [shape.id, shape.kind, shape.label])).toEqual([
    ['second', 'text', 'Bob’s'],
    ['n', 'ellipse', 'Ana’s'],
  ])
})

test('a text whose container is gone is still listed, and what is deleted is not', () => {
  const shapes = describe(
    scene(
      { id: 'n', type: 'rectangle', isDeleted: true },
      { id: 'nt', type: 'text', containerId: 'n', originalText: 'left behind' },
    ),
  )
  expect(shapes.map((shape) => [shape.id, shape.label])).toEqual([['nt', 'left behind']])
})

test('an arrow says what it joins, by the text or else by the kind', () => {
  const [arrow] = describe(
    scene(
      { id: 'a', type: 'arrow', startBinding: { elementId: 'b' }, endBinding: { elementId: 'c' } },
      { id: 'b', type: 'ellipse' },
      { id: 'bt', type: 'text', containerId: 'b', originalText: 'Browser' },
      { id: 'c', type: 'diamond', locked: true },
    ),
  )
  expect(arrow).toMatchObject({ from: { text: 'Browser' }, to: { kind: 'diamond', text: '' }, locked: false })
})

test('a very long text is cut where it is spoken and kept whole where it is edited', () => {
  const [shape] = describe(scene({ id: 't', type: 'text', text: 'word '.repeat(200) }))
  expect(shape.label.length).toBeLessThanOrEqual(301)
  expect(shape.label.endsWith('…')).toBe(true)
  expect(shape.text).toHaveLength(1000)
})

test('an image is listed with its description as its text', () => {
  const [bare, told] = describe(
    scene(
      { id: 'a', type: 'image', fileId: 'f' },
      { id: 'b', type: 'image', fileId: 'f', customData: { alt: 'A map' } },
    ),
  )
  expect(bare).toMatchObject({ kind: 'image', text: '', canHoldText: true })
  expect(told).toMatchObject({ kind: 'image', text: 'A map', label: 'A map' })
})
