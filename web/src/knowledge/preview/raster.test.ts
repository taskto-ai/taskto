import { expect, test } from 'vitest'
import { rasterType } from './raster'

// Minimal structural fixtures; no image is decoded in these tests.
function png(width: number, height: number, extra = ''): ArrayBuffer {
  const chunk = (type: string, payload: number[]) => [
    0,
    0,
    0,
    payload.length,
    ...Array.from(type, (c) => c.charCodeAt(0)),
    ...payload,
    0,
    0,
    0,
    0,
  ]
  const word = (n: number) => [n >>> 24, (n >>> 16) & 255, (n >>> 8) & 255, n & 255]
  return new Uint8Array([
    137,
    80,
    78,
    71,
    13,
    10,
    26,
    10,
    ...chunk('IHDR', [...word(width), ...word(height), 8, 6, 0, 0, 0]),
    ...(extra ? chunk(extra, []) : []),
    ...chunk('IDAT', [0]),
    ...chunk('IEND', []),
  ]).buffer
}

test('admits a small static PNG and refuses unbounded or animated images', () => {
  expect(rasterType(png(20, 20))).toBe('image/png')
  expect(rasterType(png(8192, 8192))).toBeNull()
  expect(rasterType(png(20, 20, 'acTL'))).toBeNull()
  expect(rasterType(new Uint8Array([1, 2, 3]).buffer)).toBeNull()
  expect(rasterType(png(20, 20).slice(0, -1))).toBeNull()
})

test('accepts a bounded baseline JPEG and rejects other JPEG frame types', () => {
  const jpeg = new Uint8Array([
    0xff, 0xd8, 0xff, 0xc0, 0, 11, 8, 0, 1, 0, 1, 1, 1, 0x11, 0, 0xff, 0xda, 0, 8, 1, 1, 0, 0, 63, 0, 0, 0xff, 0xd9,
  ])
  expect(rasterType(jpeg.buffer)).toBe('image/jpeg')
  jpeg[3] = 0xc2
  expect(rasterType(jpeg.buffer)).toBeNull()
})
