// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { fileInput } from '../test/ui'
import { Upload } from './Upload'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2'

function upload(file: File) {
  const calls = fakeFetch({ [`PUT ${base}/docs/notes.md`]: { body: { version: 'v1' } } })
  render(<Upload base={base} onDone={() => {}} onChanged={() => {}} onCancel={() => {}} />)
  fireEvent.change(fileInput(screen.getByLabelText('File')), { target: { files: [file] } })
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
  expect(alert.textContent).toContain('notes.md couldn’t be read')
  expect(alert.textContent).not.toContain('UTF-8')
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('a Markdown file whose bytes are not UTF-8 still says so, and sends nothing', async () => {
  const file = new File([new Uint8Array([0xff, 0xfe, 0xfd])], 'notes.md')
  const calls = upload(file)
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('notes.md couldn’t be read as UTF-8 text')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toEqual([]))
})

function pick(name: string) {
  render(<Upload base={base} onDone={() => {}} onChanged={() => {}} onCancel={() => {}} />)
  fireEvent.change(fileInput(screen.getByLabelText('File')), { target: { files: [new File(['text'], name)] } })
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
}

test('a folder at the destination asks for another name and offers no replacement', async () => {
  const calls = fakeFetch({
    [`PUT ${base}/docs/reports`]: { status: 409, body: { code: 'doc_path_taken', params: { path: 'reports' } } },
  })
  render(<Upload base={base} onDone={() => {}} onChanged={() => {}} onCancel={() => {}} />)
  fireEvent.change(fileInput(screen.getByLabelText('File')), { target: { files: [new File(['bytes'], 'plan.pdf')] } })
  fireEvent.change(screen.getByLabelText('Save as'), { target: { value: 'reports' } })
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Choose another name')
  expect(screen.queryByRole('button', { name: 'Replace the existing file' })).toBeNull()
  expect(calls.filter((c) => c.method === 'GET')).toEqual([])
})

test('an existing file offers a replacement whose warning describes the button', async () => {
  fakeFetch({
    [`PUT ${base}/docs/notes.md`]: { status: 409, body: { code: 'doc_exists', params: { path: 'notes.md' } } },
  })
  pick('notes.md')
  const replace = await screen.findByRole('button', { name: 'Replace the existing file' })
  const hint = document.getElementById(replace.getAttribute('aria-describedby') ?? '')
  expect(hint?.textContent).toContain('replacing it permanently removes its current copy')
  expect(hint?.textContent).toContain('erases its older versions from History')
})

test('a document that changed during the replacement is not offered for replacement again', async () => {
  const calls = fakeFetch({
    [`GET ${base}/docs/notes.md`]: { body: { version: 'v1' } },
    [`PUT ${base}/docs/notes.md`]: (call) =>
      (call.body as { base_version?: string }).base_version
        ? { status: 409, body: { code: 'doc_changed', params: { path: 'notes.md' } } }
        : { status: 409, body: { code: 'doc_exists', params: { path: 'notes.md' } } },
  })
  pick('notes.md')
  fireEvent.click(await screen.findByRole('button', { name: 'Replace the existing file' }))
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('has changed'))
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
    { content: 'text' },
    { content: 'text', base_version: 'v1' },
  ])
  expect(screen.queryByRole('button', { name: 'Replace the existing file' })).toBeNull()
})
