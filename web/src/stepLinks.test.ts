import { readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { expect, test } from 'vitest'
import { appPath, builderPath, builderResultPath, installedPath, runPath, templatesPath } from './apps/route'
import { boardItem, documentItem, routePath, SECTIONS } from './router'

type Form = { section: string; item?: string; names: 'space' | 'nothing' | 'private' }

const forms: Form[] = JSON.parse(
  readFileSync(resolve(__dirname, '../../internal/conversations/testdata/step_links.json'), 'utf8'),
).web

const listed = (section: string, item?: string) => forms.find((form) => form.section === section && form.item === item)

const sources = readdirSync(__dirname, { recursive: true, encoding: 'utf8' })
  .filter((name) => /\.tsx?$/.test(name) && !/\.test\.tsx?$/.test(name) && !name.startsWith('test/'))
  .map((name) => ({ name, code: readFileSync(join(__dirname, name), 'utf8') }))

test('the server knows every section a route can have', () => {
  expect([...new Set(forms.map((form) => form.section))].sort()).toEqual([...SECTIONS, 'run'].sort())
})

test('the server knows every route the web app makes with a space, an app or a conversation in it', () => {
  const [workspace, space, id, page, path] = [1, 3, 7, 'main', 'plan.md']
  const filled = (form: Form) =>
    form.section === 'run'
      ? `/w/${workspace}/run/${fill(form.item ?? '')}`
      : routePath({ workspace, section: form.section as (typeof SECTIONS)[number], item: form.item && fill(form.item) })
  const fill = (item: string) =>
    item
      .replaceAll('{space}', String(space))
      .replaceAll('{id}', String(id))
      .replaceAll('{page}', page)
      .replaceAll('{path}', path)
  const known = new Map(forms.map((form) => [filled(form), form.names]))
  const made: [string, Form['names']][] = [
    [appPath(workspace, space, id), 'space'],
    [appPath(workspace, space, id, page), 'space'],
    [runPath(workspace, space, id), 'space'],
    [runPath(workspace, space, id, page), 'space'],
    [installedPath(workspace, space, id), 'space'],
    [builderPath(workspace), 'nothing'],
    [builderPath(workspace, { kind: 'new', destination: space }), 'space'],
    [builderPath(workspace, { kind: 'edit', space, app: id }), 'space'],
    [builderPath(workspace, { kind: 'conversation', conversation: id }), 'private'],
    [builderResultPath(workspace, id), 'private'],
    [templatesPath(workspace), 'nothing'],
    [templatesPath(workspace, space), 'space'],
    [routePath({ workspace, section: 'boards', item: boardItem(space) }), 'space'],
    [routePath({ workspace, section: 'boards', item: boardItem(space, id) }), 'space'],
    [routePath({ workspace, section: 'boards', item: boardItem(space, id, id) }), 'space'],
    [routePath({ workspace, section: 'knowledge', item: documentItem(space, path) }), 'space'],
    [routePath({ workspace, section: 'knowledge', item: `folder:${documentItem(space, path)}` }), 'space'],
  ]
  for (const [route, names] of made) expect([route, known.get(route)]).toEqual([route, names])
})

const ITEMS: [string, RegExp, string | undefined][] = [
  ['knowledge', /^documentItem\(/, '{space}:{path}'],
  ['knowledge', /^`folder:\$\{documentItem\(/, 'folder:{space}:{path}'],
  ['knowledge', /^(?:space \? )?String\((?:id|space(?:\.id)?)\)(?: : undefined)?$/, '{space}'],
  ['boards', /^boardItem\(/, '{space}:{id}:{id}'],
  ['apps', /^appItem\(/, '{space}-{id}-{page}'],
  ['apps', /^`installed-\$\{space\}-\$\{app\}`$/, 'installed-{space}-{id}'],
  ['apps', /^`result-\$\{conversation\}`$/, 'result-{id}'],
  ['apps', /^destination \? `templates-in-\$\{destination\}` : 'templates'$/, 'templates-in-{space}'],
  ['conversations', /^(?:\w+(?: === undefined)? \? (?:undefined : )?)?String\([\w.]+\)(?: : undefined)?$/, '{id}'],
  ['conversations', /^routinesItem\(/, 'routines:{id}'],
  ['conversations', /^`routines:\$\{routine\}`$/, 'routines:{id}'],
  ['files', /^`source:\$\{id\}/, 'source:{id}:{path}'],
  ['files', /^documentItem\(/, '{space}:{path}'],
  ['files', /^folder === personalRoot \? undefined : `folder:\$\{folder\}`$/, 'folder:{path}'],
]

const PASSED_ON = [
  'boards/Links.tsx: conversations id',
  'apps/route.ts: apps item',
  'conversations/agentDraft.ts: conversations item',
  'conversations/AgentSetupHint.tsx: admin item',
  'conversations/ModelSetupNotice.tsx: settings item',
  'settings/StarterPackResultView.tsx: admin item',
]

function itemOf(call: string): string | undefined {
  const at = /\bitem(?::\s*|(?=\s*,?\s*\}))/.exec(call)
  if (!at) return undefined
  const rest = call.slice(at.index + at[0].length)
  if (!at[0].includes(':')) return 'item'
  let depth = 0
  for (let i = 0; i < rest.length; i++) {
    if ('({'.includes(rest[i])) depth++
    if (')}'.includes(rest[i]) && --depth < 0) return rest.slice(0, i).trim().replace(/,$/, '')
    if (rest[i] === ',' && depth === 0) return rest.slice(0, i).trim()
  }
  return rest.trim()
}

test('no code makes a kind of route that the server has not been told of', () => {
  const unknown: string[] = []
  let calls = 0
  for (const { name, code } of sources) {
    for (const at of code.matchAll(/section:\s*'(\w+)'/g)) {
      const section = at[1]
      const end = code.indexOf('})', at.index)
      const item = itemOf(code.slice(at.index, end + 1).replace(/\s+/g, ' '))
      calls++
      if (item === undefined) continue
      const said = /^'([\w-]+)'$/.exec(item)?.[1]
      const form = said
        ? (listed(section, said) ?? listed(section, '{page}'))
        : ITEMS.some(([of, shape, as]) => of === section && shape.test(item) && listed(section, as))
      if (!form && !PASSED_ON.includes(`${name}: ${section} ${item}`)) unknown.push(`${name}: ${section} ${item}`)
    }
    for (const [, section, item] of code.matchAll(/`\/w\/\$\{[^}]+\}\/(\w+)(?:\/([^`]*))?`/g)) {
      if (section === 'run' && item === ['$', '{appItem(space, app, screen)}'].join('')) continue
      if (!listed(section, item) && !(item && /^[\w-]+$/.test(item) && listed(section, '{page}')))
        unknown.push(`${name}: /w/…/${section}/${item}`)
    }
  }
  expect(calls).toBeGreaterThan(80)
  expect(unknown).toEqual([])
})
