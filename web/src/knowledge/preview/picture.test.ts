import { afterEach, expect, test, vi } from 'vitest'
import { MAX_ANIMATION_PIXELS, MAX_FRAMES } from './animation'
import { gifFrames } from './gif'
import { readPicture } from './picture'
import { rasterType } from './raster'

const text = (value: string) => Array.from(value, (c) => c.charCodeAt(0))
const little = (value: number, size: number) => Array.from({ length: size }, (_, at) => (value >>> (8 * at)) & 255)
const file = (bytes: number[]) => new Uint8Array(bytes).buffer
const repeat = (count: number, bytes: number[]) => Array.from({ length: count }, () => bytes).flat()

afterEach(() => vi.unstubAllGlobals())

const CONTROL = [0x21, 0xf9, 4, 0, 10, 0, 0, 0]
const LOOP = [0x21, 0xff, 11, ...text('NETSCAPE2.0'), 3, 1, 0, 0, 0]
const COLOURS = [255, 0, 0, 0, 0, 255]

function gifFrame(width: number, height: number, { x = 0, y = 0, own = false, codeSize = 2 } = {}): number[] {
  const place = [x, y, width, height].flatMap((n) => little(n, 2))
  return [0x2c, ...place, own ? 0x80 : 0, ...(own ? COLOURS : []), codeSize, 2, 0x44, 1, 0]
}

function gif(width: number, height: number, blocks: number[], colours = COLOURS): ArrayBuffer {
  const head = [...text('GIF89a'), ...little(width, 2), ...little(height, 2), colours.length ? 0x80 : 0, 0, 0]
  return file([...head, ...colours, ...blocks, 0x3b])
}

const animatedGIF = (width: number, height: number, frames: number) =>
  gif(width, height, [...LOOP, ...repeat(frames, [...CONTROL, ...gifFrame(1, 1)])])

const chunk = (kind: string, body: number[]) => [
  ...text(kind),
  ...little(body.length, 4),
  ...body,
  ...(body.length % 2 ? [0] : []),
]
const riff = (...chunks: number[][]) => {
  const body = [...text('WEBP'), ...chunks.flat()]
  return file([...text('RIFF'), ...little(body.length, 4), ...body])
}
const canvas = (width: number, height: number, animated = false) =>
  chunk('VP8X', [animated ? 2 : 0, 0, 0, 0, ...little(width - 1, 3), ...little(height - 1, 3)])
const lossless = (width: number, height: number) =>
  chunk('VP8L', [0x2f, ...little((width - 1) | ((height - 1) << 14), 4), 0])
const lossy = (width: number, height: number, { tag = 0x10 | (2 << 5), data = [0, 0] } = {}) =>
  chunk('VP8 ', [...little(tag, 3), 0x9d, 1, 0x2a, ...little(width, 2), ...little(height, 2), ...data])
const ANIM = chunk('ANIM', [0, 0, 0, 0, 0, 0])
const webpFrame = (width: number, height: number, picture = lossless(width, height), x = 0) =>
  chunk('ANMF', [
    ...little(x / 2, 3),
    0,
    0,
    0,
    ...little(width - 1, 3),
    ...little(height - 1, 3),
    100,
    0,
    0,
    0,
    ...picture,
  ])
const ALPHA = chunk('ALPH', [0, 1])
const inFrame = (picture: number[]) => riff(canvas(20, 10, true), ANIM, webpFrame(20, 10, picture))
const animatedWebP = (width: number, height: number, frames: number) =>
  riff(canvas(width, height, true), ANIM, ...Array.from({ length: frames }, () => webpFrame(1, 1)))

const KINDS = [
  { type: 'image/gif', still: gif(20, 10, gifFrame(20, 10)), animated: animatedGIF },
  { type: 'image/webp', still: riff(lossy(20, 10)), animated: animatedWebP },
]

test.each(KINDS)('$type: a still and an animated picture are told apart', ({ type, still, animated }) => {
  expect(readPicture(still)).toEqual({ type, animated: false })
  expect(readPicture(animated(20, 10, 2))).toEqual({ type, animated: true })
})

test.each(KINDS)('$type: every cut of a file and anything after its end is refused', ({ still, animated }) => {
  for (const whole of [still, animated(20, 10, 2)]) {
    for (let length = 0; length < whole.byteLength; length++) expect(readPicture(whole.slice(0, length))).toBeNull()
    expect(readPicture(file([...new Uint8Array(whole), 0, 0]))).toBeNull()
  }
})

test.each(KINDS)('$type: the number of frames is bounded', ({ type, animated }) => {
  expect(readPicture(animated(20, 10, MAX_FRAMES))).toEqual({ type, animated: true })
  expect(readPicture(animated(20, 10, MAX_FRAMES + 1))).toBeNull()
})

test.each(KINDS)('$type: a frame counts as its whole canvas, however little it paints', ({ type, animated }) => {
  const fits = MAX_ANIMATION_PIXELS / (4000 * 2500)
  expect(readPicture(animated(4000, 2500, fits))).toEqual({ type, animated: true })
  expect(readPicture(animated(4000, 2500, fits + 1))).toBeNull()
})

test.each([
  ['a GIF', (width: number, height: number) => gif(width, height, gifFrame(1, 1))],
  ['a lossy WebP', (width: number, height: number) => riff(lossy(width, height))],
  ['a lossless WebP', (width: number, height: number) => riff(lossless(width, height))],
  ['an extended WebP', (width: number, height: number) => riff(canvas(width, height), lossless(width, height))],
  ['an animated WebP', (width: number, height: number) => animatedWebP(width, height, 1)],
])('%s has the size limits of a PNG', (_, sized) => {
  expect(readPicture(sized(8192, 1953))).not.toBeNull()
  expect(readPicture(sized(8193, 1))).toBeNull()
  expect(readPicture(sized(1, 8193))).toBeNull()
  expect(readPicture(sized(4001, 4000))).toBeNull()
})

test('a GIF with its own colours, comments and a text block is read to its end', () => {
  const note = [0x21, 0xfe, 3, 0x3b, 0x2c, 0x21, 0]
  const words = [0x21, 1, 12, ...repeat(12, [0]), 1, 65, 0]
  expect(readPicture(gif(4, 4, [...note, ...words, ...gifFrame(4, 4, { own: true })], []))).not.toBeNull()
})

test.each<[string, ArrayBuffer]>([
  ['has no frame', gif(4, 4, LOOP)],
  ['has no canvas', gif(0, 4, gifFrame(4, 4))],
  ['has a frame wider than its canvas', gif(4, 4, gifFrame(5, 4))],
  ['has a frame past its canvas', gif(4, 4, gifFrame(4, 4, { y: 1 }))],
  ['has an empty frame', gif(4, 4, gifFrame(0, 4))],
  ['has no colours', gif(4, 4, gifFrame(4, 4), [])],
  ['has a code size no decoder takes', gif(4, 4, gifFrame(4, 4, { codeSize: 9 }))],
  ['has a frame without data', gif(4, 4, [...gifFrame(4, 4).slice(0, -4), 0])],
  ['has an unknown block', gif(4, 4, [0x99, ...gifFrame(4, 4)])],
  ['has an unknown extension', gif(4, 4, [0x21, 0x42, 0, ...gifFrame(4, 4)])],
  ['has a control block with more data after it', gif(4, 4, [...CONTROL.slice(0, -1), 1, 0, 0, ...gifFrame(4, 4)])],
  ['has a control block without its end', gif(4, 4, [...CONTROL.slice(0, -1), 1, ...gifFrame(4, 4)])],
  ['has a control block that says five bytes', gif(4, 4, [0x21, 0xf9, 5, 0, 0, 0, 0, 0, ...gifFrame(4, 4)])],
  ['has an application block of another length', gif(4, 4, [0x21, 0xff, 3, 1, 2, 3, 0, ...gifFrame(4, 4)])],
  ['has a control block of another length', gif(4, 4, [0x21, 0xf9, 3, 0, 0, 0, 0, ...gifFrame(4, 4)])],
])('a GIF that %s is refused', (_, bytes) => {
  expect(readPicture(bytes)).toBeNull()
})

test('a WebP with transparency, a profile and unknown chunks is read to its end', () => {
  const extras = [chunk('ICCP', [1, 2, 3]), chunk('ALPH', [0, 1])]
  expect(readPicture(riff(canvas(20, 10), ...extras, lossy(20, 10), chunk('NEW ', [1])))).not.toBeNull()
  const frame = webpFrame(20, 10, [...chunk('ALPH', [0, 1]), ...lossy(20, 10)])
  expect(readPicture(riff(canvas(20, 10, true), ANIM, frame))).toEqual({ type: 'image/webp', animated: false })
})

test.each<[string, ArrayBuffer]>([
  ['has a canvas larger than its picture', riff(canvas(21, 10), lossy(20, 10))],
  ['starts its animation twice', riff(canvas(20, 10, true), ANIM, ANIM, webpFrame(20, 10))],
  ['is still and has a frame after its picture', riff(canvas(20, 10), lossy(20, 10), webpFrame(20, 10))],
  ['is of a later lossless version', riff(chunk('VP8L', [0x2f, 19, 0x40, 2, 0x20, 0]))],
  ['has frames and no start of an animation', riff(canvas(20, 10, true), webpFrame(20, 10))],
  ['has a start of an animation of another length', riff(canvas(20, 10, true), chunk('ANIM', [0]), webpFrame(20, 10))],
  ['has a second canvas', riff(canvas(20, 10), canvas(20, 10), lossy(20, 10))],
  ['has a second canvas in its animation', riff(canvas(20, 10, true), canvas(20, 10), ANIM, webpFrame(20, 10))],
  ['has two profiles', riff(canvas(20, 10), chunk('ICCP', [1]), chunk('ICCP', [1]), lossy(20, 10))],
  ['has its profile after its picture', riff(canvas(20, 10), lossy(20, 10), chunk('ICCP', [1]))],
  [
    'has its profile after its animation starts',
    riff(canvas(20, 10, true), ANIM, chunk('ICCP', [1]), webpFrame(20, 10)),
  ],
  ['has its transparency after its picture', riff(canvas(20, 10), lossy(20, 10), ALPHA)],
  ['has a transparency beside a lossless picture', riff(canvas(20, 10), ALPHA, lossless(20, 10))],
  ['has a frame with its transparency last', inFrame([...lossy(20, 10), ...ALPHA])],
  ['has a frame with a transparency beside a lossless picture', inFrame([...ALPHA, ...lossless(20, 10)])],
  ['has a frame with two transparencies', inFrame([...ALPHA, ...ALPHA, ...lossy(20, 10)])],
  ['has a frame with a canvas', inFrame([...canvas(20, 10), ...lossless(20, 10)])],
  ['has a frame with a profile', inFrame([...chunk('ICCP', [1]), ...lossless(20, 10)])],
  ['has a canvas and no picture', riff(canvas(20, 10))],
  ['has two pictures', riff(canvas(20, 10), lossy(20, 10), lossy(20, 10))],
  ['has a second picture after a plain one', riff(lossy(20, 10), lossy(20, 10))],
  ['has two transparencies', riff(canvas(20, 10), chunk('ALPH', [0]), chunk('ALPH', [0]), lossy(20, 10))],
  ['has frames and says it is still', riff(canvas(20, 10), ANIM, webpFrame(20, 10))],
  ['says it is animated and has no frame', riff(canvas(20, 10, true), ANIM)],
  ['has frames before the animation starts', riff(canvas(20, 10, true), webpFrame(20, 10), ANIM)],
  ['has a still picture among its frames', riff(canvas(20, 10, true), ANIM, webpFrame(20, 10), lossy(20, 10))],
  ['has a frame past its canvas', riff(canvas(20, 10, true), ANIM, webpFrame(20, 10, lossless(20, 10), 2))],
  ['has a frame that lies about its size', riff(canvas(20, 10, true), ANIM, webpFrame(20, 10, lossless(8000, 2000)))],
  ['has a frame inside a frame', riff(canvas(20, 10, true), ANIM, webpFrame(20, 10, webpFrame(20, 10)))],
  ['starts with a frame that needs another', riff(lossy(20, 10, { tag: 0x11 | (2 << 5) }))],
  ['has a frame that is never shown', riff(lossy(20, 10, { tag: 2 << 5 }))],
  ['is cut inside its first partition', riff(lossy(20, 10, { data: [0] }))],
  ['has no width', riff(lossy(0, 10))],
  ['has a chunk past its end', riff([...text('VP8L'), ...little(0x7fffffff, 4), 0x2f, 0, 0, 0, 0, 0])],
  ['has chunks without end', riff(canvas(20, 10), lossy(20, 10), repeat(1 << 16, chunk('SKIP', [])))],
])('a WebP that %s is refused', (_, bytes) => {
  expect(readPicture(bytes)).toBeNull()
})

test('metadata and unknown chunks may be anywhere after the canvas', () => {
  const notes = [chunk('EXIF', [1, 2]), chunk('XMP ', [1]), chunk('NEW ', [1])].flat()
  const profile = chunk('ICCP', [1, 2, 3])
  const frame = webpFrame(20, 10, [...ALPHA, ...lossy(20, 10), ...notes])
  expect(readPicture(riff(canvas(20, 10), notes, profile, notes, ALPHA, lossy(20, 10), notes))).not.toBeNull()
  expect(readPicture(riff(canvas(20, 10, true), profile, notes, ANIM, frame, notes, frame, notes))).toEqual({
    type: 'image/webp',
    animated: true,
  })
})

test('no cut of a GIF makes the check read past its end', () => {
  const note = [0x21, 0xfe, 3, 1, 2, 3, 0]
  const whole = gif(4, 4, [
    ...LOOP,
    ...note,
    ...CONTROL,
    ...gifFrame(4, 4),
    ...CONTROL,
    ...gifFrame(4, 4, { own: true }),
  ])
  const past: string[] = []
  const Bytes = Uint8Array
  vi.stubGlobal('Uint8Array', function watched(bytes: ArrayBuffer) {
    return new Proxy(new Bytes(bytes), {
      get(target, key) {
        if (typeof key === 'string' && Number(key) >= target.length) past.push(`${key} of ${target.length}`)
        const value = Reflect.get(target, key, target)
        return typeof value === 'function' ? value.bind(target) : value
      },
    })
  })
  expect(gifFrames(whole)).toBe(2)
  for (let length = 0; length < whole.byteLength; length++) expect(gifFrames(whole.slice(0, length))).toBeNull()
  expect(past).toEqual([])
})

test('an AVIF, a video and text are not pictures that can be checked', () => {
  const box = (kind: string, body: number[]) => [0, 0, 0, body.length + 8, ...text(kind), ...body]
  for (const brand of ['avif', 'avis', 'isom'])
    expect(readPicture(file([...box('ftyp', [...text(brand), 0, 0, 0, 0]), ...box('mdat', [1, 2, 3])]))).toBeNull()
  expect(readPicture(file(text('GIF89a, said the text')))).toBeNull()
})

test('the check an SVG uses for the pictures inside it still takes PNG and JPEG only', () => {
  for (const { still, animated } of KINDS) {
    expect(rasterType(still)).toBeNull()
    expect(rasterType(animated(20, 10, 2))).toBeNull()
  }
})
