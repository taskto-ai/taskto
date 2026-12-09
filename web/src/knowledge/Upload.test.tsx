// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { Upload } from './Upload'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2'

function upload(file: File) {
  const calls = fakeFetch({ [`PUT ${base}/docs/notes.md`]: { body: { version: 'v1' } } })
  render(<Upload base={base} onDone={() => {}} onChanged={() => {}} onCancel={() => {}} />)
  fireEvent.change(screen.getByLabelText('File'), { target: { files: [file] } })
  fireEvent.change(screen.getByLabelText('Save as'), { target: { value: 'notes.md' } })
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  return calls
}

test('a Markdown file the browser cannot read is a read error, not advice about UTF-8, and sends nothing', async () => {
  const file = new File(['# hi'], 'notes.md')
  Object.defineProperty(file, 'arrayBuffer', {
    value: () => Promise.reject(new DOMException('The requested file could not be read', 'NotReadableError')),
  })
  const calls = upload(file)
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain("notes.md couldn't be read")
  expect(alert.textContent).not.toContain('UTF-8')
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('a Markdown file whose bytes are not UTF-8 still says so, and sends nothing', async () => {
  const file = new File([new Uint8Array([0xff, 0xfe, 0xfd])], 'notes.md')
  const calls = upload(file)
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain("notes.md couldn't be read as UTF-8 text")
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toEqual([]))
})

test('a changed document is not offered as an existing-name replacement', async () => {
  fakeFetch({
    [`PUT ${base}/docs/notes.md`]: { status: 409, body: { code: 'doc_changed', params: { path: 'notes.md' } } },
  })
  render(<Upload base={base} onDone={() => {}} onChanged={() => {}} onCancel={() => {}} />)
  fireEvent.change(screen.getByLabelText('File'), { target: { files: [new File(['text'], 'notes.md')] } })
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  expect((await screen.findByRole('alert')).textContent).toContain('has changed')
  expect(screen.queryByRole('button', { name: 'Replace the existing file' })).toBeNull()
})
