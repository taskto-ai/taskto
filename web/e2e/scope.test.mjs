import { expect, test } from 'vitest'
import { scenarios } from './scope.mjs'

const all = '**/app/*.e2e.mjs'
const auth = 'M\0web/e2e/app/auth.e2e.mjs\0'

test('a PR changing only standalone scenarios runs every changed file', () => {
  expect(scenarios('pull_request', () => `${auth}A\0web/e2e/app/board-scroll-cue.e2e.mjs\0`)).toEqual([
    '**/app/auth.e2e.mjs',
    '**/app/board-scroll-cue.e2e.mjs',
  ])
})

test('only PRs with an unambiguous diff may narrow the suite', () => {
  for (const event of [undefined, 'push', 'merge_group']) expect(scenarios(event, () => auth)).toBe(all)
  expect(
    scenarios('pull_request', () => {
      throw new Error('missing parent')
    }),
  ).toBe(all)
  for (const diff of [
    '',
    auth.slice(0, -1),
    `${auth}M\0web/e2e/support.mjs\0`,
    `${auth}M\0internal/auth/auth.go\0`,
    `${auth}D\0web/e2e/app/old.e2e.mjs\0`,
    `${auth}M\0web/e2e/app/a*.e2e.mjs\0`,
    `${auth}M\0web/e2e/app/a\nb.e2e.mjs\0`,
  ])
    expect(scenarios('pull_request', () => diff)).toBe(all)
})
