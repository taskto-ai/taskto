// @vitest-environment jsdom
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

type File = { name: string; type: string; data: string }

const file = (name: string, type: string, body: string): File => ({ name, type, data: btoa(body) })

const blobs: Blob[] = []

beforeEach(() => {
  blobs.length = 0
  URL.createObjectURL = vi.fn((blob: Blob) => `blob:${blobs.push(blob)}`)
})

afterEach(() => {
  document.documentElement.replaceChildren(document.createElement('head'), document.createElement('body'))
})

const readBlob = (blob: Blob) =>
  new Promise<string>((resolve) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.readAsText(blob)
  })

const run = async (files: File[]) => {
  vi.resetModules()
  const data = document.createElement('script')
  data.type = 'application/json'
  data.id = 'files'
  data.textContent = JSON.stringify(files)
  document.body.append(data)
  await import('./site.js')
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0))

test('classic scripts run in document order, each external one before the next script', async () => {
  await run([
    file(
      'index.html',
      'text/html',
      '<script src="main.js"></script><script>document.title += "first;"</script><script src="late.js"></script><script>document.title += "second;"</script>',
    ),
    file('main.js', 'text/javascript', 'main()'),
    file('late.js', 'text/javascript', 'late()'),
  ])
  await flush()
  const originals = [...document.querySelectorAll('script')]
  expect(originals).toHaveLength(4)
  const [, first, late, second] = originals
  const current = () => [...document.querySelectorAll('script')]
  expect(current()[0].getAttribute('src')).toMatch(/^blob:/)
  expect([first, late, second].map((node) => node.isConnected)).toEqual([true, true, true])

  current()[0].dispatchEvent(new Event('load'))
  await flush()
  expect([first, late, second].map((node) => node.isConnected)).toEqual([false, false, true])

  current()[2].dispatchEvent(new Event('error'))
  await flush()
  expect(second.isConnected).toBe(false)
  expect(current().map((node) => node.textContent)).toEqual([
    '',
    'document.title += "first;"',
    '',
    'document.title += "second;"',
  ])
  expect(document.title).toBe('first;second;')
})

test('a quoted @import of a file of the site is rewritten like url()', async () => {
  await run([
    file('index.html', 'text/html', '<link rel="stylesheet" href="style.css">'),
    file(
      'style.css',
      'text/css',
      '@import "colors.css"; @import \'more.css\'; @import url(plain.css); body{background:url(img.png)}',
    ),
    file('colors.css', 'text/css', 'a{color:red}'),
    file('more.css', 'text/css', 'b{color:blue}'),
    file('plain.css', 'text/css', 'i{color:green}'),
    file('img.png', 'image/png', 'png'),
  ])
  const texts = await Promise.all(blobs.map(readBlob))
  const style = texts.find((text) => text.includes('background'))
  expect(style).toMatch(
    /^@import "blob:\d+"; @import "blob:\d+"; @import url\("blob:\d+"\); body\{background:url\("blob:\d+"\)\}$/,
  )
  expect(style).not.toContain('.css')
})
