// @vitest-environment jsdom

import { expect, test } from 'vitest'
import { inAppPath } from './router'

test('a path of the workspace is an in-app path, with no query or fragment', () => {
  expect(inAppPath('/w/1/knowledge/3:a.md', 1)).toBe('/w/1/knowledge/3:a.md')
  expect(inAppPath('/w/1/boards/2:4:6?x=1#top', 1)).toBe('/w/1/boards/2:4:6')
  expect(inAppPath(`${window.location.origin}/w/1/apps`, 1)).toBe('/w/1/apps')
})

test('another workspace, another origin and anything that is no page of the app are not', () => {
  expect(inAppPath('/w/2/knowledge/3:a.md', 1)).toBeNull()
  expect(inAppPath('https://evil.example/w/1/knowledge/3:a.md', 1)).toBeNull()
  expect(inAppPath('//evil.example/w/1/knowledge/3:a.md', 1)).toBeNull()
  expect(inAppPath('/\\evil.example/w/1/knowledge/3:a.md', 1)).toBeNull()
  expect(inAppPath('javascript:alert(1)', 1)).toBeNull()
  expect(inAppPath('/w/1/nowhere', 1)).toBeNull()
  expect(inAppPath('/api/workspaces/1/desks/main', 1)).toBeNull()
  expect(inAppPath('http://[bad', 1)).toBeNull()
})
