// @vitest-environment jsdom
import { cleanup, render } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import type { NotificationItem } from './api'
import { useNotificationText } from './NotificationText'

afterEach(cleanup)

function Sentence({ item }: { item: NotificationItem }) {
  return <p>{useNotificationText(item).sentence}</p>
}

test.each([
  ['conversation_finished', { result: 'finished' }, 'Your agent finished in Plans'],
  ['conversation_finished', { result: 'failed' }, 'Your agent failed in Plans'],
  ['conversation_finished', { result: 'stopped' }, 'Your agent stopped in Plans'],
  ['conversation_browser', { state: 'waiting' }, 'Your agent needs you in the browser for Plans'],
  ['conversation_browser', { state: 'closed' }, 'You went on with Plans after the agent handed you the browser.'],
] as const)('%s with %o says how the turn stands', (kind, params, sentence) => {
  const item: NotificationItem = {
    id: 1,
    workspace_id: 1,
    kind,
    created_at: '2026-01-01T00:00:00.000Z',
    read: false,
    params: { title: 'Plans', ...params },
    target: { section: 'conversations', item: '4' },
  }
  const { container } = render(<Sentence item={item} />)
  expect(container.textContent).toBe(sentence)
})
