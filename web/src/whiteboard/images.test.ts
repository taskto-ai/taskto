// @vitest-environment jsdom

import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { errorText } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeUploads } from '../test/fakeUploads'
import { embeddedPicture, ImageUploads, MAX_IMAGE_BYTES, newImageId, pictureOf, typeOf } from './images'
import { RECONNECT_MS } from './usePresence'

const PNG = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0]
const bytes = (...of: number[]) => new Uint8Array(of)
const text = (s: string) => new TextEncoder().encode(s)
const url = (type: string, data: Uint8Array) => `data:${type};base64,${btoa(String.fromCharCode(...data))}`

beforeEach(() => {
  vi.useFakeTimers()
  beginSession(7)
})
afterEach(() => {
  vi.useRealTimers()
  resetSession()
  vi.unstubAllGlobals()
})

const settle = () => vi.advanceTimersByTimeAsync(0)

test('a picture is known by its bytes, whatever its name says', async () => {
  expect(typeOf(bytes(...PNG))).toBe('image/png')
  expect(typeOf(bytes(0xff, 0xd8, 0xff, 0xe1))).toBe('image/jpeg')
  expect(typeOf(text('GIF89a......'))).toBe('image/gif')
  expect(typeOf(text('RIFF\x01\x02\x03\x04WEBP'))).toBe('image/webp')
  for (const other of ['<svg xmlns="x">', 'GIF99a......', 'RIFF1234WAVE', '']) expect(typeOf(text(other))).toBeNull()
  vi.useRealTimers()
  await expect(pictureOf(new File(['<svg/>'], 'a.png', { type: 'image/png' }))).rejects.toMatchObject({
    code: 'whiteboard_image_type',
  })
  const made = await pictureOf(new File([bytes(...PNG)], 'a.txt', { type: 'text/plain' }))
  expect(made.type).toBe('image/png')
})

test('an image over 10 MB is refused before it is sent, with its limit', async () => {
  vi.useRealTimers()
  const big = new File([bytes(...PNG), new Uint8Array(MAX_IMAGE_BYTES)], 'big.png')
  const error = await pictureOf(big).catch((e: unknown) => e)
  expect(errorText(error)).toBe('An image can be at most 10 MB.')
})

test('pasted bytes are taken from a data URL of a picture only', () => {
  expect(embeddedPicture(url('image/png', bytes(...PNG)))?.type).toBe('image/png')
  for (const bad of [
    undefined,
    'https://images.example.org/a.png',
    'blob:https://example.org/1',
    url('image/svg+xml', bytes(...PNG)),
    url('image/png', text('<svg/>')),
    `data:image/png,${'x'}`,
    'data:image/png;base64,***',
  ])
    expect(embeddedPicture(bad)).toBeNull()
})

test('an id is 128 random bits, never twice the same', () => {
  const ids = new Set(Array.from({ length: 100 }, newImageId))
  expect(ids.size).toBe(100)
  for (const id of ids) expect(id).toMatch(/^[0-9a-f]{32}$/)
})

function start() {
  const sent = fakeUploads()
  const events = { progress: vi.fn(), saved: vi.fn(), failed: vi.fn() }
  return { sent, events, uploads: new ImageUploads('/api/images', events) }
}
const blob = (size = 100) => new Blob([new Uint8Array(size)], { type: 'image/png' })

test('an upload goes out as raw bytes for the signed-in person, says how far it is and ends as saved', async () => {
  const { sent, events, uploads } = start()
  uploads.add('a', blob(), 'a.png')
  await settle()
  expect(sent[0]).toMatchObject({ method: 'PUT', path: '/api/images/a' })
  expect(sent[0].headers).toMatchObject({ 'content-type': 'application/octet-stream', 'x-taskto-expected-user': '7' })
  sent[0].progress(40)
  expect(events.progress).toHaveBeenLastCalledWith({ count: 1, sent: 40, total: 100, waiting: false })
  expect(uploads.holds('a')).toBe(true)
  sent[0].answer(200, { size: 100 })
  await settle()
  expect(uploads.holds('a')).toBe(false)
  expect(uploads.knows('a')).toBe(true)
  expect(events.saved).toHaveBeenCalledWith('a', false)
  expect(events.progress).toHaveBeenLastCalledWith(null)
})

test('an image the server took something out of is told apart, so that its copy is fetched', async () => {
  const { sent, events, uploads } = start()
  uploads.add('a', blob(), '')
  await settle()
  sent[0].answer(200, { size: 60 })
  await settle()
  expect(events.saved).toHaveBeenCalledWith('a', true)
})

test('at most two uploads run at once', async () => {
  const { sent, uploads } = start()
  for (const id of ['a', 'b', 'c']) uploads.add(id, blob(), '')
  await settle()
  expect(sent.map(({ path }) => path)).toEqual(['/api/images/a', '/api/images/b'])
  sent[0].answer(200)
  await settle()
  expect(sent[2].path).toBe('/api/images/c')
})

test('a lost connection, a busy server and too many at once are tried again, and a refusal is not', async () => {
  const { sent, events, uploads } = start()
  uploads.add('a', blob(), 'a.png')
  await settle()
  sent[0].drop()
  await settle()
  expect(events.progress).toHaveBeenLastCalledWith({ count: 1, sent: 0, total: 100, waiting: true })
  await vi.advanceTimersByTimeAsync(RECONNECT_MS)
  sent[1].answer(503, { error: 'busy', code: 'busy_retry' })
  await vi.advanceTimersByTimeAsync(RECONNECT_MS * 2)
  sent[2].answer(429, { error: 'fast', code: 'whiteboard_images_too_quick' })
  await settle()
  window.dispatchEvent(new Event('online'))
  await settle()
  expect(events.failed).not.toHaveBeenCalled()
  sent[3].answer(507, { error: 'full', code: 'quota_workspace' })
  await settle()
  expect(events.failed).toHaveBeenCalledWith('a', { name: 'a.png', error: expect.objectContaining({ status: 507 }) })
  await vi.advanceTimersByTimeAsync(60_000)
  expect(sent).toHaveLength(4)
})

test('ending stops what is on its way and tells nothing more', async () => {
  const { sent, events, uploads } = start()
  uploads.add('a', blob(), '')
  await settle()
  uploads.end()
  await settle()
  expect(sent[0].aborted).toBe(true)
  expect(events.failed).not.toHaveBeenCalled()
  uploads.add('b', blob(), '')
  await settle()
  expect(sent).toHaveLength(1)
})
