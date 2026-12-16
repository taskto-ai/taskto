import { documentTitle } from '../knowledge/docs'
import { type MentionPerson, mentionOf } from '../mentions'
import { documentItem, routePath } from '../router'
import type { ConversationResult, SearchResult } from '../search/Search'
import { type AgentChoice, agentLabel, agentToken, matchingAgents } from './agentMention'

export type MentionKind = 'agent' | 'person' | 'document' | 'conversation' | 'skill'

export type MentionItem = {
  kind: MentionKind
  key: string
  label: string
  detail?: string
  token: string
}

export type ActiveMention = { start: number; end: number; query: string }

const QUERY = /(?:^|\s)@([^\s@[\]()\\]{0,60})$/u

const SHOWN: Record<Exclude<MentionKind, 'skill'>, number> = { agent: 8, person: 6, document: 5, conversation: 5 }

export const MENTION_KINDS: readonly MentionKind[] = ['agent', 'person', 'document', 'conversation', 'skill']

export function activeMention(text: string, caret: number): ActiveMention | null {
  const m = QUERY.exec(text.slice(0, caret))
  if (!m) return null
  return { start: caret - m[1].length - 1, end: caret, query: m[1] }
}

const markdownHref = (path: string) => path.replace(/\(/g, '%28').replace(/\)/g, '%29')

export function linkToken(label: string, href: string): string {
  return `[${agentLabel(label)}](${markdownHref(href)})`
}

export function documentToken(
  workspace: number,
  result: Pick<SearchResult, 'space_id' | 'path' | 'title'>,
  version?: string,
): string {
  const label = agentLabel(documentTitle(result)) || agentLabel(result.path)
  const href = routePath({ workspace, section: 'knowledge', item: documentItem(result.space_id, result.path) })
  return linkToken(label, version ? `${href}?v=${encodeURIComponent(version)}` : href)
}

export function conversationToken(workspace: number, id: number, title: string): string {
  const href = routePath({ workspace, section: 'conversations', item: String(id) })
  const label = agentLabel(title).replace(/:\/\//g, ': ')
  return `[${label || `#${id}`}](${href})`
}

export function currentConversation(base: string): number | null {
  const m = /\/conversations\/(\d+)$/.exec(base)
  return m ? Number(m[1]) : null
}

export function mentionItems({
  workspace,
  mention,
  agents,
  people,
  documents,
  conversations,
  exclude,
  untitled,
}: {
  workspace: number
  mention: ActiveMention
  agents: AgentChoice[]
  people: MentionPerson[]
  documents: SearchResult[]
  conversations: ConversationResult[]
  exclude: number | null
  untitled: string
}): MentionItem[] {
  const query = mention.query.toLowerCase()
  const items: MentionItem[] = []
  if (mention.start === 0) {
    for (const choice of matchingAgents(agents, query).slice(0, SHOWN.agent)) {
      items.push({
        kind: 'agent',
        key: `agent:${choice.ref.provider}/${choice.ref.model_id}`,
        label: choice.menu,
        token: agentToken(choice),
      })
    }
  }
  for (const person of people.filter((p) => p.name.toLowerCase().includes(query)).slice(0, SHOWN.person)) {
    items.push({ kind: 'person', key: `person:${person.id}`, label: person.name, token: mentionOf(person) })
  }
  for (const doc of documents.slice(0, SHOWN.document)) {
    items.push({
      kind: 'document',
      key: `document:${doc.space_id}:${doc.path}`,
      label: documentTitle(doc),
      detail: `${doc.space_name} / ${doc.path}`,
      token: documentToken(workspace, doc),
    })
  }
  for (const c of conversations.filter((c) => c.conversation_id !== exclude).slice(0, SHOWN.conversation)) {
    items.push({
      kind: 'conversation',
      key: `conversation:${c.conversation_id}`,
      label: c.title || untitled,
      token: conversationToken(workspace, c.conversation_id, c.title),
    })
  }
  return items
}

export function withMention(text: string, mention: ActiveMention, token: string): { text: string; caret: number } {
  const before = text.slice(0, mention.start)
  const after = text.slice(mention.end)
  const tail = /^\s/.test(after) ? after : ` ${after}`
  return { text: `${before}${token}${tail}`, caret: before.length + token.length + 1 }
}

export function withAt(text: string, start: number, end: number): { text: string; caret: number } {
  const before = text.slice(0, start)
  const lead = before && !/\s$/.test(before) ? ' ' : ''
  return { text: `${before}${lead}@${text.slice(end)}`, caret: before.length + lead.length + 1 }
}
