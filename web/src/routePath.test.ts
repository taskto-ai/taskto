// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { readLayout, single } from './desk/layout'
import { isRoutePath, PAGES } from './routePath'
import { inAppPath, SECTIONS } from './router'

const table = JSON.parse(
  readFileSync(resolve(process.cwd(), '../internal/desk/testdata/route_paths.json'), 'utf8'),
) as { workspace: number; cases: { path: string; valid: boolean }[] }

const prefix = '/w/12/apps/'
const cases = [
  ...table.cases,
  { path: prefix + 'a'.repeat(512 - prefix.length), valid: true },
  { path: prefix + 'a'.repeat(513 - prefix.length), valid: false },
  { path: `${prefix}${'é'.repeat(250)}`, valid: true },
  { path: `${prefix}${'é'.repeat(251)}`, valid: false },
]

test('the route path check gives the server desk check its answer for every path of the shared table', () => {
  expect(table.cases.length).toBeGreaterThan(40)
  for (const c of cases) {
    expect([c.path, isRoutePath(c.path, table.workspace)]).toEqual([c.path, c.valid])
  }
})

test('the shared table has an accepted and a refused item path for every route', () => {
  for (const page of PAGES) {
    const items = table.cases.filter((c) => c.path.startsWith(`/w/12/${page}/`))
    expect([page, items.some((c) => c.valid)]).toEqual([page, true])
    expect([page, items.some((c) => !c.valid)]).toEqual([page, true])
  }
})

test('a path of any workspace needs the workspace in canonical form', () => {
  expect(isRoutePath('/w/1/apps')).toBe(true)
  expect(isRoutePath('/w/01/apps')).toBe(false)
  expect(isRoutePath('/w/1/apps', 2)).toBe(false)
})

test('a chat link that the server would refuse in a layout is no in-app path', () => {
  expect(inAppPath('/w/1/apps/a%2Fb', 1)).toBeNull()
  expect(inAppPath('/w/01/apps', 1)).toBeNull()
  for (const c of cases) {
    if (new URL(c.path, window.location.origin).pathname !== c.path) continue
    expect([c.path, inAppPath(c.path, table.workspace) !== null]).toEqual([c.path, c.valid])
  }
})

test('a saved layout with a path the server refuses is no layout', () => {
  for (const c of cases) {
    const layout = single(c.path)
    expect([c.path, readLayout(layout, table.workspace) !== null]).toEqual([c.path, c.valid])
  }
})

test('the sections of the route path check are the router sections', () => {
  for (const section of SECTIONS) {
    expect(isRoutePath(`/w/1/${section}`)).toBe(true)
  }
  expect(SECTIONS).toHaveLength(10)
})
