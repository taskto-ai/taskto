// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { Field } from './Field'
import { FileDrop } from './FileDrop'

afterEach(cleanup)

const file = (name: string, size = 3) => new File([new Uint8Array(size)], name)
const inputOf = (button: HTMLElement) =>
  button.closest('.ui-filedrop')?.querySelector('input[type="file"]') as HTMLInputElement

test('the browser’s own file control is never shown: a button opens it', () => {
  render(<FileDrop onFiles={() => {}} />)
  const button = screen.getByRole('button', { name: 'Choose a file' })
  const input = inputOf(button)
  expect(input.hidden).toBe(true)
  expect(input.getAttribute('aria-hidden')).toBe('true')
  expect(input.tabIndex).toBe(-1)
  const opened = vi.fn()
  input.addEventListener('click', opened)
  fireEvent.click(button)
  expect(opened).toHaveBeenCalledTimes(1)
})

test('in a field the button is named by the field’s label and its own title, and described by its hint', () => {
  render(
    <Field label="Attachment" hint="Up to 10 MB">
      <FileDrop onFiles={() => {}} />
    </Field>,
  )
  const button = screen.getByRole('button', { name: 'Attachment Choose a file' })
  expect(screen.getByLabelText('Attachment')).toBe(button)
  const described = (button.getAttribute('aria-describedby') ?? '').split(' ').map((id) => document.getElementById(id))
  expect(described.map((el) => el?.textContent)).toEqual(['or drop it here', 'Up to 10 MB'])
})

test('a chosen file is passed on, the input is emptied so the same file can be chosen again, and the files are listed', () => {
  const chosen = vi.fn()
  const { rerender } = render(<FileDrop onFiles={chosen} />)
  const input = inputOf(screen.getByRole('button'))
  const plan = file('plan.pdf', 2048)
  fireEvent.change(input, { target: { files: [plan] } })
  expect(chosen).toHaveBeenCalledWith([plan])
  expect(input.value).toBe('')
  rerender(<FileDrop onFiles={chosen} files={[plan]} />)
  const list = screen.getByRole('list', { name: 'Chosen files' })
  expect(list.textContent).toContain('plan.pdf')
  expect(list.textContent).toContain('2 kB')
})

test('a drop passes every file on, single or multiple, so the caller says when there are too many', () => {
  const many = vi.fn()
  const one = vi.fn()
  render(
    <>
      <FileDrop multiple title="Many" onFiles={many} />
      <FileDrop title="One" onFiles={one} />
    </>,
  )
  const files = [file('a.txt'), file('b.txt')]
  fireEvent.drop(screen.getByRole('button', { name: 'Many' }), { dataTransfer: { files } })
  fireEvent.drop(screen.getByRole('button', { name: 'One' }), { dataTransfer: { files } })
  expect(many).toHaveBeenCalledWith(files)
  expect(one).toHaveBeenCalledWith(files)
})

test('a drag of files marks the zone until it leaves or drops, and a busy or disabled zone takes nothing', () => {
  const chosen = vi.fn()
  const { rerender, container } = render(<FileDrop onFiles={chosen} />)
  const zone = container.querySelector('.ui-filedrop') as HTMLElement
  const transfer = { types: ['Files'], dropEffect: 'none', files: [file('a.txt')] }
  fireEvent.dragOver(zone, { dataTransfer: transfer })
  expect(zone.hasAttribute('data-dragging')).toBe(true)
  fireEvent.dragLeave(zone, { dataTransfer: transfer })
  expect(zone.hasAttribute('data-dragging')).toBe(false)
  fireEvent.dragOver(zone, { dataTransfer: { ...transfer, types: ['text/plain'] } })
  expect(zone.hasAttribute('data-dragging')).toBe(false)
  for (const props of [{ loading: true }, { disabled: true }]) {
    rerender(<FileDrop onFiles={chosen} {...props} />)
    fireEvent.dragOver(zone, { dataTransfer: transfer })
    expect(zone.hasAttribute('data-dragging')).toBe(false)
    fireEvent.drop(zone, { dataTransfer: transfer })
  }
  expect(chosen).not.toHaveBeenCalled()
})

test('a zone that is not droppable leaves the drop to the place around it', () => {
  const chosen = vi.fn()
  const around = vi.fn()
  const { container } = render(<FileDrop droppable={false} onFiles={chosen} />)
  container.addEventListener('drop', around)
  fireEvent.drop(container.querySelector('.ui-filedrop') as HTMLElement, { dataTransfer: { files: [file('a.txt')] } })
  expect(chosen).not.toHaveBeenCalled()
  expect(around).toHaveBeenCalledTimes(1)
})
