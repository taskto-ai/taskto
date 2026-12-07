// @vitest-environment jsdom

import { afterEach, expect, test, vi } from 'vitest'
import { applyDeferredStyles } from './styles'

afterEach(() => {
  document.head.innerHTML = ''
  vi.useRealTimers()
})

function link(): HTMLLinkElement {
  const el = document.createElement('link')
  el.rel = 'stylesheet'
  el.media = 'print'
  document.head.append(el)
  return el
}

test('the deferred stylesheets apply together, when the last has loaded', async () => {
  const [a, b] = [link(), link()]
  let done = false
  const pending = applyDeferredStyles().then(() => {
    done = true
  })
  a.dispatchEvent(new Event('load'))
  await Promise.resolve()
  expect(done).toBe(false)
  expect([a.media, b.media]).toEqual(['print', 'print'])
  b.dispatchEvent(new Event('load'))
  await pending
  expect([a.media, b.media]).toEqual(['all', 'all'])
})

test('a stylesheet that fails does not hold the page back', async () => {
  const a = link()
  const pending = applyDeferredStyles()
  a.dispatchEvent(new Event('error'))
  await pending
  expect(a.media).toBe('all')
})

test('a stylesheet that settled before the script ran is not waited for', async () => {
  const failed = link()
  failed.dataset.settled = '1'
  const loadedLink = link()
  Object.defineProperty(loadedLink, 'sheet', { value: {} })
  await applyDeferredStyles(60_000)
  expect([failed.media, loadedLink.media]).toEqual(['all', 'all'])
})

test('a stylesheet that never arrives holds the page for the limit only', async () => {
  vi.useFakeTimers()
  const a = link()
  const pending = applyDeferredStyles(500)
  await vi.advanceTimersByTimeAsync(500)
  await pending
  expect(a.media).toBe('all')
})

test('a page with no deferred stylesheet, such as the development server, is ready at once', async () => {
  const el = document.createElement('link')
  el.rel = 'stylesheet'
  document.head.append(el)
  await applyDeferredStyles()
  expect(el.media).toBe('')
})
