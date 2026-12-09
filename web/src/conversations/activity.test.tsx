// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import tools from '../../../internal/agenttools/tools.json'
import en from '../i18n/locales/en.json'
import pt from '../i18n/locales/pt-BR.json'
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

test('the owner sees the actual query and can inspect the call', () => {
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
  expect(screen.getByText('Search the Library for “invoice”')).toBeTruthy()
  expect(screen.getByText(/search_docs/).textContent).toContain('"query": "invoice"')
})

test('a shared view does not reveal call inputs in labels or details', () => {
  render(<ToolLine tool={tool('search_docs', { query: 'private query' })} workspace={1} launched={false} />)
  expect(screen.getByText('Search the Library')).toBeTruthy()
  expect(document.body.textContent).not.toContain('private query')
  expect(screen.getByText('search_docs')).toBeTruthy()
})

test('unknown and partial calls use safe labels and retain available details', () => {
  const { rerender } = render(
    <ToolLine tool={tool('future_tool', { secret: 'value' })} workspace={1} launched={false} showToolInput />,
  )
  expect(screen.getByText('Agent activity')).toBeTruthy()
  expect(screen.getByText(/future_tool/).textContent).toContain('"secret": "value"')
  rerender(<ToolLine tool={tool('search_docs', { query: 5 })} workspace={1} launched={false} showToolInput />)
  expect(screen.getByText('Search the Library')).toBeTruthy()
})
