import { describe, expect, it } from 'vitest'
import { ImagesError, MAX_IMAGE_BYTES, MAX_IMAGES, parseImages, userContent, withoutImageData } from './images.js'

const PNG = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3])
const JPEG = Buffer.from([0xff, 0xd8, 0xff, 0xe0, 0, 0])
const GIF = Buffer.from('GIF89a\u0001\u0000', 'latin1')
const WEBP = Buffer.from('RIFF\u0000\u0000\u0000\u0000WEBPVP8 ', 'latin1')
const png = { mime: 'image/png', data: PNG.toString('base64') }

describe('parseImages', () => {
  it('takes none, and PNG, JPEG, GIF and WebP by their bytes', () => {
    expect(parseImages(undefined)).toEqual([])
    const all = [
      png,
      { mime: 'image/jpeg', data: JPEG.toString('base64') },
      { mime: 'image/gif', data: GIF.toString('base64') },
      { mime: 'image/webp', data: WEBP.toString('base64') },
    ]
    expect(parseImages(all)).toEqual(all)
  })

  it.each([
    ['a list that is not a list', 'x'],
    ['more than the limit', Array.from({ length: MAX_IMAGES + 1 }, () => png)],
    ['a type that is not an image the models take', [{ mime: 'image/svg+xml', data: PNG.toString('base64') }]],
    ['bytes that are not the named type', [{ mime: 'image/jpeg', data: PNG.toString('base64') }]],
    ['data that is not base64', [{ mime: 'image/png', data: '!!!' }]],
    ['no data', [{ mime: 'image/png', data: '' }]],
    ['an item that is not an object', [null]],
    [
      'one over the size limit',
      [{ mime: 'image/png', data: Buffer.concat([PNG, Buffer.alloc(MAX_IMAGE_BYTES)]).toString('base64') }],
    ],
    [
      'too much together',
      Array.from({ length: 4 }, () => ({
        mime: 'image/png',
        data: Buffer.concat([PNG, Buffer.alloc(MAX_IMAGE_BYTES - PNG.length)]).toString('base64'),
      })),
    ],
  ])('refuses %s', (_name, value) => {
    expect(() => parseImages(value)).toThrow(ImagesError)
  })
})

describe('userContent', () => {
  it('stays a string without images', () => {
    expect(userContent('hello', [])).toBe('hello')
  })

  it('is the text then an image part for each', () => {
    expect(userContent('look', [png])).toEqual([
      { type: 'text', text: 'look' },
      { type: 'image', data: png.data, mimeType: 'image/png' },
    ])
  })
})

describe('withoutImageData', () => {
  it('empties the bytes of image parts anywhere and keeps the rest', () => {
    const entry = {
      id: 3,
      content: [
        { type: 'text', text: 'hi' },
        { type: 'image', data: 'AAAA', mimeType: 'image/png' },
      ],
    }
    const out = JSON.parse(withoutImageData(JSON.stringify({ type: 'ops', ops: [['add', ['x'], entry]] })))
    expect(out.ops[0][2]).toEqual({
      id: 3,
      content: [
        { type: 'text', text: 'hi' },
        { type: 'image', data: '', mimeType: 'image/png' },
      ],
    })
  })

  it('leaves other text alone, even a field called data', () => {
    const json = JSON.stringify({ kind: 'taskto.input', data: { text: 'an "image" here' } })
    expect(withoutImageData(json)).toBe(json)
    const note = JSON.stringify({ type: 'text', data: 'keep' })
    expect(withoutImageData(`${note.slice(0, -1)},"x":"image"}`)).toContain('"data":"keep"')
  })
})
