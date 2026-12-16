import { describe, expect, it } from 'vitest'
import { noticeText } from './notices.js'

describe('noticeText', () => {
  const english = 'waiting for your Windows computer to reconnect'

  it('uses the language of the conversation, by its primary subtag', () => {
    expect(noticeText('node_reconnecting', 'pt-BR', english)).toBe('esperando o seu computador Windows reconectar')
    expect(noticeText('node_reconnecting', 'pt', english)).toBe('esperando o seu computador Windows reconectar')
    expect(noticeText('node_reconnecting', 'en-GB', english)).toBe(english)
  })

  it('falls back to the server text for no language, another language or an unknown code', () => {
    expect(noticeText('node_reconnecting', '', english)).toBe(english)
    expect(noticeText('node_reconnecting', 'de', english)).toBe(english)
    expect(noticeText('unknown_code', 'pt-BR', 'plain')).toBe('plain')
    expect(noticeText(undefined, 'pt-BR', 'plain')).toBe('plain')
    expect(noticeText('constructor', 'pt', 'plain')).toBe('plain')
  })
})
