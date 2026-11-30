import { expect, test } from 'vitest'
import { publicToken } from './route'

test('a public page is /p/ and one token, nothing else', () => {
  expect(publicToken('/p/abc-DEF_123')).toBe('abc-DEF_123')
  expect(publicToken('/p/abc/')).toBe('abc')
  for (const path of ['/', '/p', '/p/', '/p/a/b', '/w/1/p/abc', '/pp/abc', '/api/public/p/abc', '/invite']) {
    expect(publicToken(path), path).toBeNull()
  }
})
