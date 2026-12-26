import { describe, expect, it } from 'vitest'
import { noticeText } from './notices.js'

describe('noticeText', () => {
  const english = 'waiting for your Windows computer to reconnect'

  it('uses the language of the conversation, by its primary subtag', () => {
    expect(noticeText('node_reconnecting', 'pt-BR', english)).toBe('esperando o seu computador Windows reconectar')
    expect(noticeText('node_reconnecting', 'pt', english)).toBe('esperando o seu computador Windows reconectar')
    expect(noticeText('node_reconnecting', 'en-GB', english)).toBe(english)
  })

  it('translates the policy refusals of a CLI turn', () => {
    for (const code of ['agent_tool_denied', 'agent_antigravity_denied', 'budget_exceeded', 'stopped_on_computer']) {
      const portuguese = noticeText(code, 'pt-BR', 'plain')
      expect(portuguese).not.toBe('plain')
      expect(noticeText(code, 'en', 'plain')).not.toBe(portuguese)
      expect(noticeText(code, 'de', 'plain')).toBe('plain')
    }
  })

  it('falls back to the server text for no language, another language or an unknown code', () => {
    expect(noticeText('node_reconnecting', '', english)).toBe(english)
    expect(noticeText('node_reconnecting', 'de', english)).toBe(english)
    expect(noticeText('unknown_code', 'pt-BR', 'plain')).toBe('plain')
    expect(noticeText(undefined, 'pt-BR', 'plain')).toBe('plain')
    expect(noticeText('constructor', 'pt', 'plain')).toBe('plain')
  })
})
