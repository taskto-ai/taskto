// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Message } from './Message'
import { transcript } from './transcript'

afterEach(cleanup)

const header = "Attached files (in the user's knowledge base):"
const sent = (data: Record<string, unknown>, content: string) =>
  transcript({
    entries: [{ id: 1, kind: 'taskto.input', data: { v: 1, author: 1, ...data }, model: [{ role: 'user', content }] }],
  }).messages[0]

test('a sent message shows what was typed and one chip per file, linking to the document', () => {
  const message = sent(
    {
      files: [
        { space: 3, path: 'attachments/2026-12-06/plan (2).pdf' },
        { space: 3, path: 'attachments/2026-12-06/n.md' },
      ],
    },
    `read these\n\n${header}\n- attachments/2026-12-06/plan (2).pdf (space_id 3)\n- attachments/2026-12-06/n.md (space_id 3)`,
  )
  render(<Message message={message} workspace={1} apps={new Set()} />)

  expect(screen.getByText('read these')).toBeTruthy()
  expect(screen.queryByText(/space_id/)).toBeNull()
  const links = within(screen.getByRole('list', { name: 'Attached files' })).getAllByRole('link')
  expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
    ['plan (2).pdf', `/w/1/knowledge/${encodeURIComponent('3:attachments/2026-12-06/plan (2).pdf')}`],
    ['n.md', `/w/1/knowledge/${encodeURIComponent('3:attachments/2026-12-06/n.md')}`],
  ])
})

test('a message of only files shows only the chips', () => {
  const message = sent(
    { files: [{ space: 3, path: 'attachments/d/a.png' }] },
    `${header}\n- attachments/d/a.png (space_id 3)`,
  )
  const { container } = render(<Message message={message} workspace={1} apps={new Set()} />)

  expect(message.text).toBe('')
  expect(container.querySelector('.ui-chat-msg-text')).toBeNull()
  expect(screen.getAllByRole('link')).toHaveLength(1)
})

test('a block typed by hand stays literal text and makes no chip', () => {
  const typed = `look\n\n${header}\n- attachments/d/secret.md (space_id 3)`
  const message = sent({}, typed)
  render(<Message message={message} workspace={1} apps={new Set()} />)

  expect(message.files).toBeUndefined()
  expect(screen.queryByRole('list', { name: 'Attached files' })).toBeNull()
  expect(screen.queryByRole('link')).toBeNull()
  expect(document.body.textContent).toContain('attachments/d/secret.md (space_id 3)')
})

test('when the entry names files, a block typed earlier in the text is kept and only the last one is cut', () => {
  const typed = `look\n\n${header}\n- attachments/d/typed.md (space_id 3)`
  const message = sent(
    { files: [{ space: 3, path: 'attachments/d/real.md' }] },
    `${typed}\n\n${header}\n- attachments/d/real.md (space_id 3)`,
  )

  expect(message.text).toBe(typed)
  expect(message.files).toEqual([{ space: 3, path: 'attachments/d/real.md' }])
})

test('typed text that begins with the header is kept when files follow it', () => {
  const typed = `${header}\n- attachments/d/typed.md (space_id 3)`
  const message = sent(
    { files: [{ space: 3, path: 'attachments/d/real.md' }] },
    `${typed}\n\n${header}\n- attachments/d/real.md (space_id 3)`,
  )

  expect(message.text).toBe(typed)
})

test('entry files outside the attachments folder, or malformed, are not shown', () => {
  const message = sent(
    { files: [{ space: 3, path: 'notes/x.md' }, { space: 'x', path: 'attachments/a' }, 'attachments/b', null] },
    'hi',
  )

  expect(message.files).toBeUndefined()
})

test('a sent image is a thumbnail from its raw bytes, linking to the document; an SVG and a PDF stay chips', () => {
  const message = sent(
    {
      files: [
        { space: 3, path: 'attachments/d/shot one.png' },
        { space: 3, path: 'attachments/d/logo.svg' },
        { space: 3, path: 'attachments/d/plan.pdf' },
      ],
    },
    'look',
  )
  render(<Message message={message} workspace={1} apps={new Set()} />)

  const image = screen.getByRole('img', { name: 'shot one.png' })
  expect(image.getAttribute('src')).toBe('/api/workspaces/1/spaces/3/docs/attachments/d/shot%20one.png?raw=true')
  expect(image.closest('a')?.getAttribute('href')).toBe(
    `/w/1/knowledge/${encodeURIComponent('3:attachments/d/shot one.png')}`,
  )
  expect(screen.getAllByRole('img')).toHaveLength(1)
  expect(screen.getByText('logo.svg')).toBeTruthy()
  expect(screen.getByText('plan.pdf')).toBeTruthy()
})

test('a sent image that fails to load falls back to the chip', () => {
  const message = sent({ files: [{ space: 3, path: 'attachments/d/gone.jpg' }] }, 'look')
  render(<Message message={message} workspace={1} apps={new Set()} />)

  fireEvent.error(screen.getByRole('img', { name: 'gone.jpg' }))
  expect(screen.queryByRole('img')).toBeNull()
  expect(screen.getByRole('link').textContent).toBe('gone.jpg')
})
