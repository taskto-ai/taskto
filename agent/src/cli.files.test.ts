import { describe, expect, it } from 'vitest'
import {
  type CliFiles,
  Helps,
  keptFiles,
  MAX_FILE_ENTRIES,
  MAX_FILES_SUMMARIES,
  MAX_SECRET_FINDINGS,
  result,
} from './cli.js'

const saved = (path: string) => ({ space: 3, path, outcome: 'saved' })

describe('what a CLI turn did with the working folder of files', () => {
  it('keeps a summary of ids, paths and codes and nothing else', () => {
    const kept = keptFiles({
      unavailable: 'shared',
      changes: [
        { ...saved('a.md'), to: 'b.md', code: 'doc_changed', content: 'secret-body' },
        { ...saved('c.md'), outcome: 'deleted' },
      ],
      skipped: [{ space: 3, path: 'link.md', reason: 'link', text: 'secret' }],
      left_out: [{ path: 'big.bin', reason: 'too_large' }],
      more: 4,
      note: 'secret',
    })
    expect(kept).toEqual({
      unavailable: 'shared',
      changes: [
        { ...saved('a.md'), to: 'b.md', code: 'doc_changed' },
        { ...saved('c.md'), outcome: 'deleted' },
      ],
      skipped: [{ space: 3, path: 'link.md', reason: 'link' }],
      left_out: [{ path: 'big.bin', reason: 'too_large' }],
      more: 4,
    })
    expect(JSON.stringify(kept)).not.toContain('secret')
  })

  it('drops what is not a summary, an outcome, a code or a space', () => {
    expect(keptFiles(null)).toBeUndefined()
    expect(keptFiles([])).toBeUndefined()
    expect(keptFiles({ unavailable: 'unsaved' })).toEqual({ unavailable: 'unsaved' })
    expect(keptFiles({ unavailable: 'because I said so' })).toBeUndefined()
    expect(
      keptFiles({
        changes: [
          { ...saved('a.md'), outcome: 'exploded' },
          { ...saved('b.md'), space: 1.5 },
          { ...saved('c.md'), code: 'Has Spaces' },
          { space: 3, outcome: 'saved' },
          saved('d.md'),
        ],
      }),
    ).toEqual({ changes: [saved('c.md'), saved('d.md')] })
  })

  it('keeps the commit and version of a saved file together, and only when they name exactly that file', () => {
    const ids = { commit: 'a'.repeat(40), version: '0'.repeat(40) }
    const long = `${'é'.repeat(510)}.md`
    const tooLong = `${'é'.repeat(511)}.md`
    const kept = (change: object) => keptFiles({ changes: [change] })?.changes?.[0]
    expect(kept({ ...saved('a.md'), ...ids })).toEqual({ ...saved('a.md'), ...ids })
    expect(kept({ ...saved('a.md'), outcome: 'copied', to: 'a (2).md', ...ids })).toMatchObject({
      to: 'a (2).md',
      ...ids,
    })
    for (const bad of [
      { commit: ids.commit },
      { version: ids.version },
      { ...ids, commit: 'A'.repeat(40) },
      { ...ids, version: `${ids.version}0` },
      { ...ids, version: `${ids.version}\n` },
      { ...ids, commit: 7 },
    ])
      expect(kept({ ...saved('a.md'), ...bad })).toEqual(saved('a.md'))
    expect(kept({ ...saved(long), ...ids })).toEqual({ ...saved(long), ...ids })
    expect(kept({ ...saved('a.md'), outcome: 'moved', to: long, ...ids })).toMatchObject({ to: long, ...ids })
    expect(kept({ ...saved(tooLong), ...ids })).not.toHaveProperty('version')
    expect(kept({ ...saved('a.md'), outcome: 'moved', to: tooLong, ...ids })).not.toHaveProperty('commit')
    for (const outcome of ['kept', 'deleted', 'refused', 'moved', 'copied'])
      expect(kept({ ...saved('a.md'), outcome, ...ids })).toEqual({ ...saved('a.md'), outcome })
  })

  it('keeps a refused file that is in no space, and no other outcome without one', () => {
    const loose = { path: 'penguin.svg', outcome: 'refused', code: 'outside_space' }
    expect(keptFiles({ changes: [{ ...loose, space: 0 }, loose] })).toEqual({ changes: [loose, loose] })
    const ids = { commit: 'a'.repeat(40), version: '0'.repeat(40) }
    expect(keptFiles({ changes: [{ ...loose, ...ids }] })).toEqual({ changes: [loose] })
    expect(keptFiles({ changes: [{ path: 'a.md', outcome: 'saved', ...ids }] })).toBeUndefined()
    for (const space of [-1, 1.5, '3', null]) expect(keptFiles({ changes: [{ ...loose, space }] })).toBeUndefined()
    for (const outcome of ['saved', 'deleted', 'moved', 'copied', 'kept', 'restored']) {
      expect(keptFiles({ changes: [{ path: 'a.md', outcome, space: 0 }] })).toBeUndefined()
      expect(keptFiles({ changes: [{ path: 'a.md', outcome }] })).toBeUndefined()
    }
  })

  it('keeps the kind and line of each finding, capped, and never the matched text', () => {
    const helps = new Helps()
    const finding = { kind: 'aws_access_key', line: 4 }
    helps.seeFiles({
      changes: [
        {
          ...saved('a.md'),
          secret_findings: [
            { ...finding, match: 'matched-text' },
            { kind: 'from_the_future', line: 9 },
          ],
        },
        {
          ...saved('b.md'),
          secret_findings: [{ kind: 'matched-text here', line: 1 }, { kind: 'npm_token', line: 0 }, 'matched-text'],
        },
        { ...saved('c.md'), secret_findings: 'matched-text' },
        { ...saved('d.md'), secret_findings: Array.from({ length: 9 }, (_, i) => ({ ...finding, line: i + 1 })) },
        { ...saved('e.md'), outcome: 'refused', code: 'upload_secret_found', secret_findings: [finding] },
        { ...saved('f.md'), outcome: 'deleted', secret_findings: [finding] },
      ],
    })
    const message = result('ok', '', false, undefined, [], [], undefined, helps.files())
    const changes = (message.details as { files: CliFiles[] }).files[0]?.changes ?? []
    expect(changes[0]).toEqual({ ...saved('a.md'), secret_findings: [finding, { kind: 'from_the_future', line: 9 }] })
    expect(changes[1]).toEqual(saved('b.md'))
    expect(changes[2]).toEqual(saved('c.md'))
    expect(changes[3]?.secret_findings).toHaveLength(MAX_SECRET_FINDINGS)
    expect(changes[4]?.secret_findings).toEqual([finding])
    expect(changes[5]).not.toHaveProperty('secret_findings')
    expect(JSON.stringify(message)).not.toContain('matched-text')
  })

  it('keeps the last summaries, caps each list, and omits an empty list', () => {
    const helps = new Helps()
    for (let i = 0; i < MAX_FILES_SUMMARIES + 2; i++) helps.seeFiles({ changes: [saved(`n${i}.md`)] })
    helps.seeFiles({ nothing: true })
    const kept = result('ok', '', false, undefined, [], [], undefined, helps.files()).details as { files: CliFiles[] }
    expect(kept.files).toHaveLength(MAX_FILES_SUMMARIES)
    expect(kept.files[0]?.changes).toEqual([saved('n2.md')])
    const many = keptFiles({ changes: Array.from({ length: MAX_FILE_ENTRIES + 5 }, (_, i) => saved(`f${i}.md`)) })
    expect(many?.changes).toHaveLength(MAX_FILE_ENTRIES)
    expect(result('ok', 'hi').details).not.toHaveProperty('files')
  })
})
