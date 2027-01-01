// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import tools from '../../../internal/agenttools/tools.json'
import en from '../i18n/locales/en'
import { ptBR as pt } from '../test/locales'
import { ToolLine } from './ToolLine'
import { type ToolUse, transcript } from './transcript'

afterEach(cleanup)

test('every agent tool has an activity label in both languages', () => {
  for (const locale of [en, pt]) {
    for (const tool of tools) {
      expect(
        locale.conversations.tool.labels[tool.name as keyof typeof en.conversations.tool.labels],
        tool.name,
      ).toBeTruthy()
    }
  }
})

const tool = (name: string, input?: unknown): ToolUse => ({ id: '1', key: '1', name, input })

test('the owner sees the query and the full input loads on expansion', async () => {
  const view = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: '1', name: 'search_docs', arguments: { query: 'invoice' } }],
          },
        ],
      },
    ],
  })
  render(<ToolLine tool={view.messages[0].tools[0]} workspace={1} launched={false} showToolInput />)
  expect(screen.getByText('Search Files & Docs')).toBeTruthy()
  expect(screen.getByText('invoice').title).toBe('invoice')
  expect(screen.queryByText(/search_docs/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: /^Search Files & Docs, ?invoice$/ }))
  expect((await screen.findByText(/search_docs/)).textContent).toContain('"query": "invoice"')
})

test('the shared-view UI displays the call name and omits its input', async () => {
  render(<ToolLine tool={tool('search_docs', { query: 'private query' })} workspace={1} launched={false} />)
  expect(screen.getByText('Search Files & Docs')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Search Files & Docs' }))
  expect(await screen.findByText('search_docs')).toBeTruthy()
  expect(document.body.textContent).not.toContain('private query')
})

test('unknown and partial calls use safe labels and retain available details', async () => {
  const { rerender } = render(
    <ToolLine tool={tool('future_tool', { secret: 'value' })} workspace={1} launched={false} showToolInput />,
  )
  expect(screen.getByText('Agent activity')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Agent activity' }))
  expect((await screen.findByText(/future_tool/)).textContent).toContain('"secret": "value"')
  rerender(<ToolLine tool={tool('search_docs', { query: 5 })} workspace={1} launched={false} showToolInput />)
  expect(screen.getByText('Search Files & Docs')).toBeTruthy()
})
