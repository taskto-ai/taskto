import { expect, test } from 'vitest'
import { parseDocumentItem, parseRoute } from '../router'
import type { ConversationResult, SearchResult } from '../search/Search'
import type { AgentChoice } from './agentMention'
import {
  activeMention,
  conversationToken,
  currentConversation,
  documentToken,
  mentionItems,
  withAt,
  withMention,
} from './mentionSearch'

const doc = (over: Partial<SearchResult> = {}): SearchResult => ({
  space_id: 3,
  space_name: 'Team',
  path: 'notes/plan.md',
  title: 'Quarterly plan',
  snippet: [],
  score: 1,
  match: 'text',
  version: 'v',
  commit: 'c',
  ...over,
})

const conversation = (over: Partial<ConversationResult> = {}): ConversationResult => ({
  conversation_id: 5,
  title: 'Launch notes',
  archived: false,
  updated_at: '2026-12-01T10:00:00Z',
  snippet: [],
  ...over,
})

const agent: AgentChoice = {
  ref: { provider: 'cli-codex', model_id: 'default' },
  label: 'Codex',
  menu: 'Codex',
  cli: true,
}

test('an @ opens a mention only at the start or after whitespace, up to the caret', () => {
  expect(activeMention('@', 1)).toEqual({ start: 0, end: 1, query: '' })
  expect(activeMention('see @pla', 8)).toEqual({ start: 4, end: 8, query: 'pla' })
  expect(activeMention('see\n@pla', 8)).toEqual({ start: 4, end: 8, query: 'pla' })
  expect(activeMention('mail a@b', 8)).toBeNull()
  expect(activeMention('see @pla and more', 8)).toEqual({ start: 4, end: 8, query: 'pla' })
  expect(activeMention('see @pla and more', 17)).toBeNull()
  expect(activeMention('@[x](agent:a/b)', 15)).toBeNull()
  expect(activeMention('@a b', 4)).toBeNull()
})

test('a document token is the in-app page of the document and reads back as the same space and path', () => {
  for (const path of ['notes/plan.md', 'a b/c (1).md', '100%/done [x].md', 'back\\slash.md', 'ünï/çode.md']) {
    const token = documentToken(1, doc({ path }))
    const href = /^\[[^\]\\\n]*\]\(([^()\s]+)\)$/.exec(token)?.[1]
    expect(href, token).toBeTruthy()
    const route = parseRoute(href as string)
    expect(route?.section).toBe('knowledge')
    expect(parseDocumentItem(route?.item)).toEqual({ space: 3, path })
  }
})

test('a label never breaks the Markdown link', () => {
  expect(documentToken(1, doc({ title: 'a ] b\\c\nd' }))).toMatch(/^\[a {3}b c d\]\(/)
  expect(documentToken(1, doc({ title: '', path: 'x/y.md' }))).toMatch(/^\[x\/y\.md\]\(/)
  expect(conversationToken(1, 5, '')).toBe('[#5](/w/1/conversations/5)')
  expect(conversationToken(1, 5, 'Q3 [plan]')).toBe('[Q3  plan](/w/1/conversations/5)')
  expect(conversationToken(1, 5, 'Docs https://example.test')).toBe('[Docs https: example.test](/w/1/conversations/5)')
  expect(conversationToken(1, 5, 'Docs https://example.test')).not.toContain('://')
})

test('agents are offered only for an @ at the start; the open conversation is never offered', () => {
  const base = {
    workspace: 1,
    agents: [agent],
    people: [{ id: 2, name: 'Bo' }],
    documents: [doc()],
    conversations: [conversation({ conversation_id: 7 }), conversation()],
    exclude: 7,
    untitled: 'Untitled',
  }
  const kinds = (text: string, caret: number) =>
    mentionItems({ ...base, mention: activeMention(text, caret) ?? { start: 0, end: 0, query: '' } }).map((i) => i.kind)
  expect(kinds('@', 1)).toEqual(['agent', 'person', 'document', 'conversation'])
  expect(kinds('ask @', 5)).toEqual(['person', 'document', 'conversation'])
  expect(
    mentionItems({ ...base, mention: { start: 0, end: 1, query: '' } })
      .filter((i) => i.kind === 'conversation')
      .map((i) => i.key),
  ).toEqual(['conversation:5'])
})

test('a person is found by the typed letters, case aside', () => {
  const items = mentionItems({
    workspace: 1,
    agents: [],
    people: [
      { id: 2, name: 'Beatrice' },
      { id: 3, name: 'Cy' },
    ],
    documents: [],
    conversations: [],
    mention: { start: 0, end: 3, query: 'BEA' },
    exclude: null,
    untitled: 'Untitled',
  })
  expect(items.map((i) => i.token)).toEqual(['@[Beatrice](user:2)'])
})

test('a choice replaces only the typed @query and keeps the text around it', () => {
  expect(withMention('see @pla and more', { start: 4, end: 8, query: 'pla' }, '@[Bo](user:2)')).toEqual({
    text: 'see @[Bo](user:2) and more',
    caret: 4 + '@[Bo](user:2)'.length + 1,
  })
  expect(withMention('see @pla', { start: 4, end: 8, query: 'pla' }, '@[Bo](user:2)').text).toBe('see @[Bo](user:2) ')
})

test('the @ button adds one @, with a space before it when the text before does not end in one', () => {
  expect(withAt('hello world', 6, 11)).toEqual({ text: 'hello @', caret: 7 })
  expect(withAt('hello', 5, 5)).toEqual({ text: 'hello @', caret: 7 })
  expect(withAt('', 0, 0)).toEqual({ text: '@', caret: 1 })
})

test('the open conversation is read from the conversation route', () => {
  expect(currentConversation('/api/workspaces/1/conversations/7')).toBe(7)
  expect(currentConversation('/api/workspaces/1/conversations')).toBeNull()
})

test('a whiteboard is mentioned by its name without the suffix and the link keeps its real path', () => {
  const token = documentToken(
    1,
    doc({ path: 'planning/Launch planning.whiteboard.json', title: 'Launch planning.whiteboard' }),
  )
  expect(token).toMatch(/^\[Launch planning\]\(/)
  const href = /\(([^()\s]+)\)$/.exec(token)?.[1]
  expect(parseDocumentItem(parseRoute(href as string)?.item)).toEqual({
    space: 3,
    path: 'planning/Launch planning.whiteboard.json',
  })
})
