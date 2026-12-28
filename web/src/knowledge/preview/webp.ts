import { drawableFrames, MAX_FRAMES } from './animation'
import { drawableSize } from './raster'

const ANIMATED = 0x02
const FRAME_HEADER = 16
const MAX_CHUNKS = 1 << 16
const SIGNS = new Map(Object.entries({ VP8X: 'X', ICCP: 'I', ANIM: 'N', ANMF: 'F', ALPH: 'A', 'VP8 ': 'V', VP8L: 'L' }))
const STILL = /^I?(?:A?V|L)$/
const ANIMATION = /^I?NF+$/
const FRAME = /^(?:A?V|L)$/

interface Chunk {
  kind: string
  body: Uint8Array
}

type Size = [width: number, height: number]

export function webpFrames(bytes: ArrayBuffer): number | null {
  const b = new Uint8Array(bytes)
  if (b.length < 20 || kindAt(b, 0) !== 'RIFF' || kindAt(b, 8) !== 'WEBP' || uint32(b, 4) !== b.length - 8) return null
  const chunks = readChunks(b.subarray(12))
  if (!chunks?.length) return null
  const [first, ...rest] = chunks
  if (first.kind !== 'VP8X') {
    const size = bitstreamSize(first)
    return size && !rest.length && drawableSize(...size) ? 1 : null
  }
  if (first.body.length !== 10) return null
  const canvas: Size = [uint24(first.body, 4) + 1, uint24(first.body, 7) + 1]
  if (!drawableSize(...canvas)) return null
  if (!(first.body[0] & ANIMATED)) return holdsPicture(rest, STILL, canvas) ? 1 : null
  const frames = countFrames(rest, canvas)
  return frames && drawableFrames(...canvas, frames) ? frames : null
}

function countFrames(chunks: Chunk[], canvas: Size): number | null {
  if (!ANIMATION.test(layout(chunks))) return null
  let frames = 0
  for (const { kind, body } of chunks) {
    if (kind === 'ANIM' && body.length !== 6) return null
    if (kind === 'ANMF' && (++frames > MAX_FRAMES || !validFrame(body, canvas))) return null
  }
  return frames
}

function validFrame(body: Uint8Array, [width, height]: Size): boolean {
  if (body.length < FRAME_HEADER) return false
  const size: Size = [uint24(body, 6) + 1, uint24(body, 9) + 1]
  if (2 * uint24(body, 0) + size[0] > width || 2 * uint24(body, 3) + size[1] > height) return false
  const chunks = readChunks(body.subarray(FRAME_HEADER))
  return chunks !== null && holdsPicture(chunks, FRAME, size)
}

function holdsPicture(chunks: Chunk[], order: RegExp, [width, height]: Size): boolean {
  if (!order.test(layout(chunks))) return false
  const picture = chunks.find(({ kind }) => kind === 'VP8 ' || kind === 'VP8L')
  const size = picture && bitstreamSize(picture)
  return size?.[0] === width && size[1] === height
}

function layout(chunks: Chunk[]): string {
  return chunks.map(({ kind }) => SIGNS.get(kind) ?? '').join('')
}

function bitstreamSize({ kind, body }: Chunk): Size | null {
  if (kind === 'VP8 ') {
    if (body.length < 10 || body[3] !== 0x9d || body[4] !== 0x01 || body[5] !== 0x2a) return null
    const tag = uint24(body, 0)
    const shownKeyFrame = (tag & 0x11) === 0x10
    if (!shownKeyFrame || tag >>> 5 > body.length - 10) return null
    return [(body[6] | (body[7] << 8)) & 0x3fff, (body[8] | (body[9] << 8)) & 0x3fff]
  }
  if (kind !== 'VP8L' || body.length < 5 || body[0] !== 0x2f) return null
  const bits = uint32(body, 1)
  return bits >>> 29 ? null : [(bits & 0x3fff) + 1, ((bits >>> 14) & 0x3fff) + 1]
}

function readChunks(b: Uint8Array): Chunk[] | null {
  const chunks: Chunk[] = []
  let pos = 0
  while (pos < b.length) {
    if (pos + 8 > b.length || chunks.length === MAX_CHUNKS) return null
    const size = uint32(b, pos + 4)
    const end = pos + 8 + size
    if (end + (size & 1) > b.length) return null
    chunks.push({ kind: kindAt(b, pos), body: b.subarray(pos + 8, end) })
    pos = end + (size & 1)
  }
  return chunks
}

function kindAt(b: Uint8Array, at: number): string {
  return String.fromCharCode(...b.subarray(at, at + 4))
}

function uint24(b: Uint8Array, at: number): number {
  return b[at] | (b[at + 1] << 8) | (b[at + 2] << 16)
}

function uint32(b: Uint8Array, at: number): number {
  return (uint24(b, at) | (b[at + 3] << 24)) >>> 0
}
