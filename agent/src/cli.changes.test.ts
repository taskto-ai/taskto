import { describe, expect, it } from 'vitest'
import { type CliChange, Helps, MAX_CHANGES, result } from './cli.js'

const doc = (path: string, change = 'created'): CliChange => ({ kind: 'doc', change, space: 3, path })

describe('what a CLI turn changed in taskto', () => {
  it('drops a change that is not one, and keeps no extra fields', () => {
    const helps = new Helps()
    const bad = [
      { kind: 'file', change: 'edited', space: 3, path: 'a.txt' },
      { kind: 'doc', change: 'created', space: 1.5, path: 'a.md' },
      { kind: 'doc', change: 'nope', space: 3, path: 'a.md' },
      { kind: 'doc', change: 'created', space: 3 },
      { kind: 'card', change: 'created', space: 3, board: 4 },
      null,
    ]
    for (const changed of bad) helps.see({ name: 'tool', status: 'completed', changed })
    helps.see({ name: 'tool', status: 'completed' })
    helps.see({
      name: 'mcp__taskto__write_doc',
      status: 'completed',
      changed: { kind: 'doc', change: 'created', space: 3, path: 'a.md', content: 'secret-body', input: 'no' },
    })
    expect(helps.changes()).toEqual([doc('a.md')])
    const kept = result('ok', 'hi', false, undefined, [], helps.changes())
    expect(kept.details).toEqual({ transcript: 'hi', changes: [doc('a.md')] })
    expect(JSON.stringify(kept)).not.toContain('secret')
  })

  it('keeps the identity returned by an app save', () => {
    const helps = new Helps()
    const saved = { space: 1, app: 2, created_at: '2026-12-01T12:00:00.000Z' }
    helps.see({ name: 'mcp__taskto__create_app', status: 'completed', saved })
    expect(result('ok', '', false, undefined, helps.savedApps()).details).toEqual({ apps: [saved] })
  })

  it('retains ordered mutations, caps the list at 50, and omits an empty list', () => {
    const helps = new Helps()
    for (let i = 0; i < MAX_CHANGES + 1; i++) {
      helps.see({ name: 'write', status: 'completed', changed: doc(`n${i}.md`) })
    }
    helps.see({ name: 'write', status: 'completed', changed: doc('n50.md', 'edited') })
    const changes = (result('ok', '', false, undefined, [], helps.changes()).details as { changes: CliChange[] })
      .changes
    expect(changes).toHaveLength(MAX_CHANGES)
    expect(changes[0]).toEqual(doc('n2.md'))
    expect(changes.at(-2)).toEqual(doc('n50.md'))
    expect(changes.at(-1)).toEqual(doc('n50.md', 'edited'))
    const empty = result('ok', 'hi', false, { reason: 'other', message: 'look' }, [{ space: 1, app: 2 }])
    expect(empty.details).toEqual({
      transcript: 'hi',
      help: { reason: 'other', message: 'look' },
      apps: [{ space: 1, app: 2 }],
    })
    expect(empty.details).not.toHaveProperty('changes')
  })

  it('shortens a title and a path that are past the cap', () => {
    const helps = new Helps()
    helps.see({
      name: 'create_card',
      status: 'completed',
      changed: {
        kind: 'card',
        change: 'created',
        space: 3,
        board: 4,
        card: 9,
        title: '你'.repeat(250),
        path: `${'p'.repeat(600)}.md`,
      },
    })
    const [kept] = helps.changes()
    expect(kept?.title).toBe('你'.repeat(200))
    expect(kept?.path).toHaveLength(512)
  })
})
