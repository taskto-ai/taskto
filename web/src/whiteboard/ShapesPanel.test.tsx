// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { createRef } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { ShapesPanel } from './ShapesPanel'
import type { Listing, Shape, ShapeEditor } from './shapeList'

afterEach(cleanup)

const shape = (id: string, kind: Shape['kind'], text = '', more: Partial<Shape> = {}): Shape => ({
  id,
  kind,
  text,
  label: text,
  locked: false,
  canHoldText: kind !== 'line',
  ...more,
})

function open(shapes: Shape[], canWrite = true) {
  let listing: Listing = { shapes, selected: new Set() }
  const listeners = new Set<() => void>()
  const set = (next: Partial<Listing>) =>
    act(() => {
      listing = { ...listing, ...next }
      for (const listener of listeners) listener()
    })
  const editor = {
    subscribe: (listener: () => void) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    read: () => listing,
    select: vi.fn((id: string | null) => set({ selected: new Set(id ? [id] : []) })),
    move: vi.fn(),
    arrange: vi.fn(),
    remove: vi.fn((id: string) => set({ shapes: listing.shapes.filter((each) => each.id !== id) })),
    write: vi.fn(),
    unlock: vi.fn(),
    add: vi.fn((kind: Shape['kind'], text: string) => {
      set({ shapes: [...listing.shapes, shape('new', kind, text)], selected: new Set(['new']) })
      return 'new'
    }),
    undo: vi.fn(),
  } satisfies ShapeEditor
  const toggle = createRef<HTMLButtonElement>()
  render(
    <>
      <button type="button" ref={toggle}>
        toggle
      </button>
      <ShapesPanel id="shapes" editor={editor} canWrite={canWrite} toggle={toggle} />
    </>,
  )
  return { editor, set }
}

const row = (name: string) => screen.getByRole('button', { name })
const actions = (name: string) => within(screen.getByRole('group', { name: `Change ${name}` }))
const three = () => [shape('a', 'note', 'Launch plan'), shape('b', 'ellipse', 'Browser'), shape('c', 'line')]

test('every shape is a button that says its kind, its text and what it joins', () => {
  const arrow = shape('d', 'arrow', '', {
    from: { kind: 'note', text: 'Launch plan' },
    to: { kind: 'ellipse', text: '' },
  })
  open([...three(), arrow, shape('e', 'rectangle', 'Fixed', { locked: true })])
  const list = screen.getByRole('list', { name: 'Shapes, from back to front' })
  expect(
    within(list)
      .getAllByRole('button')
      .map((each) => each.textContent),
  ).toEqual([
    'Note: Launch plan',
    'Ellipse: Browser',
    'Line',
    'Arrow, from Launch plan, to Ellipse',
    'Rectangle: Fixed, locked',
  ])
})

test('choosing a shape presses it and shows what can be done with it', () => {
  const { editor } = open(three())
  fireEvent.click(row('Note: Launch plan'))
  expect(editor.select).toHaveBeenCalledWith('a')
  expect(row('Note: Launch plan').getAttribute('aria-pressed')).toBe('true')
  const { getByRole } = actions('Note: Launch plan')
  fireEvent.click(getByRole('button', { name: 'Move right' }))
  expect(editor.move).toHaveBeenLastCalledWith('a', 1, 0, true)
  fireEvent.click(getByRole('button', { name: 'Bring to the front' }))
  expect(editor.arrange).toHaveBeenLastCalledWith('a', 'front')
  fireEvent.click(getByRole('button', { name: 'Send to the back' }))
  expect(editor.arrange).toHaveBeenLastCalledWith('a', 'back')
  expect(screen.getByRole('status').textContent).toBe('Note: Launch plan is now at the back.')
})

test('the keys of the earlier canvas work on a focused shape', () => {
  const { editor } = open(three())
  const note = row('Note: Launch plan')
  note.focus()
  fireEvent.keyDown(note, { key: 'ArrowLeft' })
  expect(editor.move).toHaveBeenLastCalledWith('a', -1, 0, false)
  fireEvent.keyDown(note, { key: 'ArrowDown', shiftKey: true })
  expect(editor.move).toHaveBeenLastCalledWith('a', 0, 1, true)
  fireEvent.keyDown(note, { key: 'Escape' })
  expect(editor.select).toHaveBeenLastCalledWith(null)
  fireEvent.keyDown(note, { key: 'z', ctrlKey: true })
  expect(editor.undo).toHaveBeenLastCalledWith(false)
  fireEvent.keyDown(note, { key: 'Delete' })
  expect(editor.remove).toHaveBeenCalledWith('a')
  expect(document.activeElement).toBe(row('Ellipse: Browser'))
  expect(screen.getByRole('status').textContent).toBe('Note: Launch plan deleted.')
})

test('a text is edited in place, saved, and the focus goes back to its shape', () => {
  const { editor } = open(three())
  fireEvent.click(row('Ellipse: Browser'))
  fireEvent.click(actions('Ellipse: Browser').getByRole('button', { name: 'Edit text' }))
  const text = screen.getByRole('textbox', { name: 'Text' }) as HTMLTextAreaElement
  expect([document.activeElement, text.value]).toEqual([text, 'Browser'])
  fireEvent.change(text, { target: { value: 'Two\nlines' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect(editor.write).toHaveBeenCalledWith('b', 'Two\nlines')
  expect(document.activeElement).toBe(row('Ellipse: Browser'))
})

test('Escape leaves a text as it was', () => {
  const { editor } = open(three())
  fireEvent.click(row('Ellipse: Browser'))
  fireEvent.click(screen.getByRole('button', { name: 'Edit text' }))
  fireEvent.keyDown(screen.getByRole('textbox', { name: 'Text' }), { key: 'Escape' })
  expect(editor.write).not.toHaveBeenCalled()
  expect(row('Ellipse: Browser').getAttribute('aria-pressed')).toBe('true')
})

test('a shape is added by its kind and text, and gets the focus', () => {
  const { editor } = open([])
  screen.getByText('Nothing is on this whiteboard yet.')
  fireEvent.click(row('Add a shape'))
  fireEvent.change(screen.getByRole('combobox', { name: 'Kind' }), { target: { value: 'text' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  expect(editor.add).not.toHaveBeenCalled()
  screen.getByText('Write the text to add.')
  fireEvent.change(screen.getByRole('textbox', { name: 'Text' }), { target: { value: 'Friday' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  expect(editor.add).toHaveBeenCalledWith('text', 'Friday')
  expect(document.activeElement).toBe(row('Text: Friday'))
})

test('a reader can reach every shape and change none', () => {
  const { editor } = open(three(), false)
  const note = row('Note: Launch plan')
  fireEvent.click(note)
  expect(editor.select).toHaveBeenCalledWith('a')
  for (const key of ['Delete', 'Backspace', 'ArrowLeft']) fireEvent.keyDown(note, { key })
  fireEvent.keyDown(note, { key: 'z', ctrlKey: true })
  for (const change of [editor.remove, editor.move, editor.undo]) expect(change).not.toHaveBeenCalled()
  expect(screen.queryByRole('group')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add a shape' })).toBeNull()
})

test('a locked shape can only be unlocked', () => {
  const { editor } = open([shape('a', 'note', 'Fixed', { locked: true })])
  const note = row('Note: Fixed, locked')
  fireEvent.click(note)
  for (const key of ['Delete', 'ArrowLeft']) fireEvent.keyDown(note, { key })
  expect(editor.remove).not.toHaveBeenCalled()
  expect(editor.move).not.toHaveBeenCalled()
  const offered = actions('Note: Fixed, locked').getAllByRole('button')
  expect(offered.map((each) => each.textContent)).toEqual(['Unlock'])
  fireEvent.click(offered[0])
  expect(editor.unlock).toHaveBeenCalledWith('a')
})

test('the focus is not lost when someone else deletes the shape it is on', () => {
  const { set } = open(three())
  row('Ellipse: Browser').focus()
  set({ shapes: [shape('a', 'note', 'Launch plan'), shape('c', 'line')] })
  expect(document.activeElement).toBe(row('Line'))
  set({ shapes: [] })
  expect(document.activeElement).toBe(row('toggle'))
})

test('an image is announced by its description, which can be written and changed', () => {
  const { editor } = open([shape('i', 'image'), shape('j', 'image', 'A red door')])
  screen.getByRole('button', { name: 'Image: A red door' })
  fireEvent.click(screen.getByRole('button', { name: 'Image without a description' }))
  fireEvent.click(screen.getByRole('button', { name: 'Describe the image' }))
  fireEvent.change(screen.getByLabelText('Description'), { target: { value: 'A map' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect(editor.write).toHaveBeenCalledWith('i', 'A map')
})
