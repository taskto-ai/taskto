import { expect, test } from 'vitest'
import { checkFiles, filesEmpty, mergeFiles, savedVersionUrl, turnFiles } from './cliFiles'
import { transcript } from './transcript'

const entry = (details: unknown) => [
  {
    id: 1,
    kind: 'pi.assistant',
    model: [
      { role: 'assistant', content: [{ type: 'toolCall', id: 'c', name: 'cli_turn', arguments: { cli: 'claude' } }] },
      {
        role: 'toolResult',
        toolCallId: 'c',
        toolName: 'cli_turn',
        content: [{ type: 'text', text: 'Done.' }],
        details,
      },
    ],
  },
]

test('a summary is read field by field, and what is not well formed is dropped', () => {
  expect(
    checkFiles({
      unavailable: 'shared',
      changes: [
        { space: 4, path: 'Plans/q3.md', outcome: 'saved' },
        { space: 4, path: 'a.md', outcome: 'moved', to: 'b.md' },
        { space: 4, path: 'r.md', outcome: 'refused', code: 'space_read_only' },
        { space: 4, path: 'x.md', outcome: 'invented' },
        { space: 0, path: 'x.md', outcome: 'saved' },
        { space: 4, path: '', outcome: 'saved' },
        { space: 4, path: 'x.md', outcome: 'refused', code: 'Not A Code' },
        'nope',
      ],
      skipped: [
        { path: 'big.bin', reason: 'too_large' },
        { path: 'x', reason: 'NO' },
      ],
      left_out: [{ space: 4, path: 'old.zip', reason: 'over_total' }],
      more: 3,
    }),
  ).toEqual({
    unavailable: 'shared',
    changes: [
      { space: 4, path: 'Plans/q3.md', outcome: 'saved' },
      { space: 4, path: 'a.md', outcome: 'moved', to: 'b.md' },
      { space: 4, path: 'r.md', outcome: 'refused', code: 'space_read_only' },
      { space: 4, path: 'x.md', outcome: 'refused' },
    ],
    skipped: [{ path: 'big.bin', reason: 'too_large' }],
    leftOut: [{ space: 4, path: 'old.zip', reason: 'over_total' }],
    more: 3,
  })
})

test('a refused file in no space is kept without one, and any other outcome needs its space', () => {
  const loose = { path: 'penguin.svg', outcome: 'refused', code: 'outside_space' }
  expect(checkFiles({ changes: [{ ...loose, space: 0 }, loose] })?.changes).toEqual([loose, loose])
  for (const space of [-1, 1.5, '4', null]) expect(checkFiles({ changes: [{ ...loose, space }] })).toBeNull()
  for (const outcome of ['saved', 'deleted', 'moved', 'copied', 'kept', 'restored']) {
    expect(checkFiles({ changes: [{ space: 0, path: 'a.md', outcome }] })).toBeNull()
    expect(checkFiles({ changes: [{ path: 'a.md', outcome }] })).toBeNull()
  }
})

test('a summary with nothing to say is nothing', () => {
  expect(checkFiles({})).toBeNull()
  expect(checkFiles({ changes: [], skipped: [], left_out: [], more: 0 })).toBeNull()
  expect(checkFiles({ changes: [{ space: 1, path: 'a', outcome: 'invented' }], unavailable: 'No' })).toBeNull()
  expect(checkFiles(null)).toBeNull()
  expect(checkFiles([])).toBeNull()
  expect(checkFiles('files')).toBeNull()
  expect(filesEmpty({ unavailable: [], changes: [], skipped: [], leftOut: [], more: 0 })).toBe(true)
  expect(filesEmpty({ unavailable: ['failed'], changes: [], skipped: [], leftOut: [], more: 0 })).toBe(false)
})

test('an unknown unavailable code is kept, for the screen to say something general', () => {
  expect(checkFiles({ unavailable: 'from_the_future' })?.unavailable).toBe('from_the_future')
})

test('at most 200 of each list are kept', () => {
  const changes = Array.from({ length: 300 }, (_, i) => ({ space: 1, path: `f${i}`, outcome: 'saved' }))
  expect(checkFiles({ changes })?.changes).toHaveLength(200)
})

test('a path over 1024 bytes is dropped, and one up to that is whole', () => {
  const longest = 'é'.repeat(512)
  expect(only({ path: longest, ...V1 })).toMatchObject({ path: longest, ...V1 })
  const long = 'é'.repeat(513)
  expect(checkFiles({ changes: [{ space: 1, path: long, outcome: 'saved' }] })).toBeNull()
})

test("a turn's summaries are merged in order: the later word on a path wins, and nothing is said twice", () => {
  const first = checkFiles({
    unavailable: 'collect_failed',
    changes: [
      { space: 1, path: 'a.md', outcome: 'refused', code: 'save_failed' },
      { space: 1, path: 'b.md', outcome: 'saved' },
    ],
    skipped: [{ path: 'big.bin', reason: 'too_large' }],
    more: 1,
  })
  const second = checkFiles({
    unavailable: 'collect_failed',
    changes: [{ space: 1, path: 'a.md', outcome: 'saved' }],
    skipped: [{ path: 'big.bin', reason: 'link' }],
    left_out: [{ space: 1, path: 'z.zip', reason: 'over_count' }],
    more: 2,
  })
  if (!first || !second) throw new Error('summaries expected')
  expect(mergeFiles([first, second])).toEqual({
    unavailable: ['collect_failed'],
    changes: [
      { space: 1, path: 'b.md', outcome: 'saved' },
      { space: 1, path: 'a.md', outcome: 'saved' },
    ],
    skipped: [{ path: 'big.bin', reason: 'link' }],
    leftOut: [{ space: 1, path: 'z.zip', reason: 'over_count' }],
    more: 3,
  })
})

test('a file in no space stays refused when another file of its name is saved later in the turn', () => {
  const loose = (path: string) => ({ path, outcome: 'refused', code: 'outside_space' })
  const first = checkFiles({ changes: [loose('drafts/report.md'), loose('out/report.md')] })
  for (const outcome of ['saved', 'moved']) {
    const second = checkFiles({ changes: [{ space: 4, path: 'team/report.md', outcome, to: 'team/report.md' }] })
    if (!first || !second) throw new Error('summaries expected')
    expect(mergeFiles([first, second]).changes).toEqual([...first.changes, ...second.changes])
  }
})

test('the same path in two spaces is two files', () => {
  const merged = mergeFiles([
    {
      changes: [
        { space: 1, path: 'a.md', outcome: 'saved' },
        { space: 2, path: 'a.md', outcome: 'deleted' },
      ],
      skipped: [],
      leftOut: [],
      more: 0,
    },
  ])
  expect(merged.changes).toHaveLength(2)
})

test("the CLI turn's kept summaries become the turn's line, on its last answer, and a new question starts another", () => {
  const t = transcript({
    entries: [
      { id: 0, kind: 'pi.user', model: [{ role: 'user', content: 'first' }] },
      ...entry({
        files: [
          { changes: [{ space: 1, path: 'a.md', outcome: 'saved' }] },
          { changes: [{ space: 1, path: 'b.md', outcome: 'saved' }] },
          'nope',
          { changes: [] },
        ],
      }),
      { id: 2, kind: 'pi.user', model: [{ role: 'user', content: 'second' }] },
      { id: 3, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'plain' }] }] },
    ],
  })
  const turns = [...turnFiles(t.messages)]
  expect(turns).toHaveLength(1)
  expect(turns[0][0]).toBe(t.messages.find((m) => m.tools.length > 0)?.key)
  expect(turns[0][1].changes.map((c) => c.path)).toEqual(['a.md', 'b.md'])
})

test('a result with no well formed summary keeps nothing', () => {
  for (const details of [{ files: 'nope' }, { files: [{}] }, { files: [null, 3] }, { files: [] }, {}]) {
    const t = transcript({ entries: entry(details) })
    expect(t.messages[0].tools[0].files).toBeUndefined()
    expect(turnFiles(t.messages).size).toBe(0)
  }
})

test('only the last ten summaries of a result are kept', () => {
  const files = Array.from({ length: 12 }, (_, i) => ({ changes: [{ space: 1, path: `f${i}`, outcome: 'saved' }] }))
  const t = transcript({ entries: entry({ files }) })
  expect(t.messages[0].tools[0].files).toHaveLength(10)
  expect(t.messages[0].tools[0].files?.[0].changes[0].path).toBe('f2')
})

test('the files of a call that is not a CLI turn are not read', () => {
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          { role: 'assistant', content: [{ type: 'toolCall', id: 'c', name: 'read_doc', arguments: {} }] },
          {
            role: 'toolResult',
            toolCallId: 'c',
            toolName: 'read_doc',
            content: [],
            details: { files: [{ changes: [{ space: 1, path: 'a.md', outcome: 'saved' }] }] },
          },
        ],
      },
    ],
  })
  expect(turnFiles(t.messages).size).toBe(0)
})

const V1 = { commit: '1'.repeat(40), version: 'a'.repeat(40) }
const V2 = { commit: '2'.repeat(40), version: 'b'.repeat(40) }

const only = (change: object) => {
  const kept = checkFiles({ changes: [{ space: 4, path: 'a.md', outcome: 'saved', ...change }] })?.changes[0]
  if (!kept) throw new Error('a change expected')
  return kept
}

test('the raw address of a saved file names its commit and version, at the name it was saved under', () => {
  const base = '/api/workspaces/1'
  const query = `?raw=true&at=${V1.commit}&version=${V1.version}`
  expect(savedVersionUrl(base, only({ path: 'Plans/é #1.md', ...V1 }))).toBe(
    `${base}/spaces/4/docs/Plans/%C3%A9%20%231.md${query}`,
  )
  for (const outcome of ['copied', 'moved'])
    expect(savedVersionUrl(base, only({ outcome, to: 'a (2).md', ...V1 }))).toBe(
      `${base}/spaces/4/docs/a%20(2).md${query}`,
    )
})

test('a file in no space never has a version or an address', () => {
  const loose = { path: 'penguin.svg', outcome: 'refused' as const, code: 'outside_space' }
  expect(checkFiles({ changes: [{ ...loose, ...V1 }] })?.changes).toEqual([loose])
  expect(checkFiles({ changes: [{ path: 'a.md', outcome: 'saved', ...V1 }] })).toBeNull()
  expect(savedVersionUrl('/api/workspaces/1', { ...loose, ...V1 })).toBeUndefined()
})

test('a change with no whole version has no address, and is still shown', () => {
  for (const change of [
    {},
    { commit: V1.commit },
    { version: V1.version },
    { ...V1, commit: 'main' },
    { ...V1, version: `${V1.version}&at=` },
    { ...V1, version: 'A'.repeat(40) },
    { ...V1, to: 'x'.repeat(1025) },
  ]) {
    const kept = only(change)
    expect(kept).toEqual({ space: 4, path: 'a.md', outcome: 'saved' })
    expect(savedVersionUrl('/api/workspaces/1', kept)).toBeUndefined()
  }
  for (const outcome of ['kept', 'deleted', 'refused', 'moved', 'copied'])
    expect(only({ outcome, ...V1 })).toEqual({ space: 4, path: 'a.md', outcome })
})

test("merging a turn's summaries keeps the last version of a path, never an earlier one", () => {
  const summary = (change: object) => ({ changes: [only(change)], skipped: [], leftOut: [], more: 0 })
  expect(mergeFiles([summary(V1), summary(V2)]).changes).toEqual([only(V2)])
  expect(mergeFiles([summary(V1), summary({})]).changes).toEqual([only({})])
})

test('a file moved or copied away keeps its version when its old name is used again', () => {
  const summary = (...changes: object[]) => ({ changes: changes.map(only), skipped: [], leftOut: [], more: 0 })
  const moved = { outcome: 'moved', to: 'b.md', ...V1 }
  const copied = { outcome: 'copied', to: 'a (2).md', ...V1 }
  expect(mergeFiles([summary(moved), summary(V2)]).changes).toEqual([only(moved), only(V2)])
  expect(mergeFiles([summary(copied), summary(V2)]).changes).toEqual([only(copied), only(V2)])
  expect(mergeFiles([summary(V2, moved)]).changes).toEqual([only(V2), only(moved)])
  expect(mergeFiles([summary(V2), summary(moved)]).changes).toEqual([only(moved)])
  expect(mergeFiles([summary(V2), summary(copied)]).changes).toEqual([only(V2), only(copied)])
  expect(mergeFiles([summary({ outcome: 'refused' }), summary(copied)]).changes).toEqual([only(copied)])
  expect(mergeFiles([summary(moved), summary({ path: 'b.md', ...V2 })]).changes).toEqual([
    only({ path: 'b.md', ...V2 }),
  ])
})

test('the version reaches the turn from the stored transcript', () => {
  const t = transcript({
    entries: entry({ files: [{ changes: [{ space: 4, path: 'a.md', outcome: 'saved', ...V1 }] }] }),
  })
  expect([...turnFiles(t.messages).values()][0].changes).toEqual([only(V1)])
})
