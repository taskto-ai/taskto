import { expect, test } from 'vitest'
import type { Space } from '../api'
import { checkFiles, mergeFiles } from './cliFiles'
import { filesOfTurns, pictureNamed, savedPictures } from './savedPictures'
import type { ChatMessage } from './transcript'

const base = '/api/workspaces/1'
const commit = 'c'.repeat(40)
const version = 'd'.repeat(40)
const saved = (path: string, more: object = {}) => ({ space: 1, path, outcome: 'saved', commit, version, ...more })

const files = (changes: unknown[], more: object = {}) => {
  const summary = checkFiles({ changes, ...more })
  if (!summary) throw new Error('a summary was expected')
  return mergeFiles([summary])
}

const space = (id: number, kind: Space['kind'], name: string): Space => ({
  id,
  workspace_id: 1,
  kind,
  name,
  archived_at: null,
  access: 'write',
})
const spaces = new Map([
  [1, space(1, 'private', 'ana')],
  [4, space(4, 'shared', 'Plans')],
])

const named = (href: string, changes: unknown[], more?: object) =>
  pictureNamed(href, files(changes, more), base, spaces)?.path

test('SVG, PNG and JPEG files with a saved version are pictures, and nothing else is', () => {
  const found = savedPictures(
    files([
      saved('art/penguin.svg'),
      saved('a.PNG'),
      saved('b.jpeg', { outcome: 'copied', to: 'b (2).jpeg' }),
      saved('notes.md'),
      saved('page.html'),
      { space: 1, path: 'a-reader-sees-no-version.svg', outcome: 'saved' },
      { space: 1, path: 'refused.svg', outcome: 'refused', code: 'save_failed' },
      { space: 1, path: 'gone.svg', outcome: 'deleted' },
    ]),
    base,
  )
  expect(found.map((p) => p.path)).toEqual(['art/penguin.svg', 'a.PNG', 'b (2).jpeg'])
  expect(found[0]).toMatchObject({
    name: 'penguin.svg',
    saved: `${base}/spaces/1/docs/art/penguin.svg?raw=true&at=${commit}&version=${version}`,
    current: `${base}/spaces/1/docs/art/penguin.svg?raw=true&version=${version}`,
  })
})

test('an image is matched by its name, its path or its place in the agent’s folder, exactly', () => {
  const one = [saved('art/my penguin.svg'), saved('plan.png', { space: 4 })]
  for (const href of [
    'my penguin.svg',
    'my%20penguin.svg',
    './my%20penguin.svg',
    'art/my penguin.svg',
    'files/My files/art/my penguin.svg',
    './files/My%20files/art/my%20penguin.svg',
  ])
    expect(named(href, one), href).toBe('art/my penguin.svg')
  expect(named('files/Plans/plan.png', one)).toBe('plan.png')
  for (const href of [
    'penguin.svg',
    'My penguin.svg',
    'other/my penguin.svg',
    'files/Plans/art/my penguin.svg',
    'files/ana/art/my penguin.svg',
    'my penguin.svg?x=1',
    'https://example.com/plan.png',
    '//example.com/plan.png',
    '%E0%A4%A',
    '',
  ])
    expect(named(href, one), href).toBeUndefined()
})

test('a name that fits two files matches none, whatever became of the other', () => {
  const [a, b] = [saved('a/x.svg'), saved('b/x.svg')]
  expect(named('x.svg', [a, b])).toBeUndefined()
  expect(named('b/x.svg', [a, b])).toBe('b/x.svg')
  expect(named('x.svg', [a, { space: 4, path: 'x.svg', outcome: 'refused', code: 'save_failed' }])).toBeUndefined()
  expect(named('x.svg', [a], { skipped: [{ path: 'Plans/x.svg', reason: 'too_large' }] })).toBeUndefined()
  expect(named('x.svg', [a], { more: 1 })).toBeUndefined()
})

test('a file saved beside another answers to the name the agent wrote, and a moved one only to its new name', () => {
  expect(named('x.svg', [saved('x.svg', { outcome: 'copied', to: 'x (2).svg' })])).toBe('x (2).svg')
  const moved = [saved('old.svg', { outcome: 'moved', to: 'new.svg' })]
  expect(named('old.svg', moved)).toBeUndefined()
  expect(named('new.svg', moved)).toBe('new.svg')
})

test('every reply of a turn knows the turn’s files, and no other turn’s', () => {
  const message = (key: string, role: ChatMessage['role']): ChatMessage => ({ key, role, text: '', tools: [] })
  const own = files([saved('a.svg')])
  const of = filesOfTurns(
    [
      message('u1', 'user'),
      message('a1', 'assistant'),
      message('u2', 'user'),
      message('a2', 'assistant'),
      message('a3', 'assistant'),
      message('u3', 'user'),
      message('a4', 'assistant'),
    ],
    new Map([['a3', own]]),
  )
  expect([...of.keys()].sort()).toEqual(['a2', 'a3'])
})
