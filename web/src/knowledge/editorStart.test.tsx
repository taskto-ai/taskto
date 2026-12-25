// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { Editor } from './Editor'

const gate = vi.hoisted(() => {
  let open = () => {}
  const opened = new Promise<void>((resolve) => {
    open = resolve
  })
  return { opened, open: () => open() }
})

vi.mock('./VisualEditor', async () => {
  await gate.opened
  return { VisualEditor: ({ value }: { value: string }) => <output aria-label="Visual surface">{value}</output> }
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const url = '/api/workspaces/1/spaces/3/docs/plan.md'
const doc = { path: 'plan.md', version: 'a'.repeat(40), size: 7, versioned: true, content: '# plan\n' }

function open() {
  const wide: (() => void)[] = []
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) {
        wide.push(() =>
          this.callback(
            [{ target, contentRect: { width: 900 } } as ResizeObserverEntry],
            this as unknown as ResizeObserver,
          ),
        )
      }
      disconnect() {}
      unobserve() {}
    },
  )
  render(<Editor url={url} doc={doc} onSaved={() => {}} onCancel={() => {}} />)
  act(() => {
    for (const measure of wide) measure()
  })
}

test('text typed while the visual editor is still loading is kept, in the same field, and saved', async () => {
  const calls = fakeFetch({ [`PUT ${url}`]: { body: { commit: 'c2', doc } } })
  open()
  const text = screen.getByLabelText('Text') as HTMLTextAreaElement
  expect(document.activeElement).toBe(text)
  fireEvent.change(text, { target: { value: 'My first words' } })

  await act(async () => {
    gate.open()
    await import('./VisualEditor')
  })

  expect(screen.getByLabelText('Text')).toBe(text)
  expect(document.activeElement).toBe(text)
  expect(text.value).toBe('My first words')
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.find((c) => c.method === 'PUT')?.body).toMatchObject({ content: 'My first words' }))
})

test('once loaded, the visual editor takes the place of the text field with nothing in between', async () => {
  gate.open()
  open()
  await screen.findByLabelText('Visual surface')
  cleanup()

  open()
  expect(screen.getByLabelText('Visual surface').textContent).toBe('# plan\n')
  expect(screen.queryByLabelText('Text')).toBeNull()
})
