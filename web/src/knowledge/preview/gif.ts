import { drawableFrames, MAX_FRAMES } from './animation'
import { drawableSize } from './raster'

const HEADER = 13
const DESCRIPTOR = 10
const IMAGE = 0x2c
const EXTENSION = 0x21
const TRAILER = 0x3b
const CONTROL = 249
const CONTROL_BLOCK = 8
const COMMENT = 254
const EXTENSION_HEADERS: Record<number, number> = { 1: 12, 255: 11 }

export function gifFrames(bytes: ArrayBuffer): number | null {
  const b = new Uint8Array(bytes)
  if (b.length < HEADER || !/^GIF8[79]a$/.test(String.fromCharCode(...b.subarray(0, 6)))) return null
  const view = new DataView(bytes)
  const width = view.getUint16(6, true)
  const height = view.getUint16(8, true)
  if (!drawableSize(width, height)) return null
  const shared = colourTable(b[10])
  let pos = HEADER + shared
  let frames = 0
  while (pos < b.length) {
    const block = b[pos]
    if (block === TRAILER) return pos === b.length - 1 && drawableFrames(width, height, frames) ? frames : null
    if (block === EXTENSION) {
      const after = afterExtension(b, pos)
      if (after === null) return null
      pos = after
      continue
    }
    if (block !== IMAGE || b.length - pos < DESCRIPTOR || ++frames > MAX_FRAMES) return null
    const across = view.getUint16(pos + 5, true)
    const down = view.getUint16(pos + 7, true)
    if (!across || !down) return null
    if (view.getUint16(pos + 1, true) + across > width || view.getUint16(pos + 3, true) + down > height) return null
    const own = colourTable(b[pos + 9])
    if (!shared && !own) return null
    pos += DESCRIPTOR + own
    if (b.length - pos < 2 || b[pos] < 2 || b[pos] > 8 || !b[pos + 1]) return null
    const after = afterData(b, pos + 1)
    if (after === null) return null
    pos = after
  }
  return null
}

function afterExtension(b: Uint8Array, pos: number): number | null {
  if (b.length - pos < 3) return null
  const label = b[pos + 1]
  const size = b[pos + 2]
  if (label === CONTROL) {
    if (b.length - pos < CONTROL_BLOCK) return null
    return size === 4 && b[pos + 7] === 0 ? pos + CONTROL_BLOCK : null
  }
  if (label !== COMMENT && EXTENSION_HEADERS[label] !== size) return null
  return afterData(b, pos + 2)
}

function colourTable(packed: number): number {
  return packed & 0x80 ? 3 << ((packed & 7) + 1) : 0
}

function afterData(b: Uint8Array, from: number): number | null {
  let pos = from
  while (b[pos]) {
    if (b.length - pos <= b[pos] + 1) return null
    pos += b[pos] + 1
  }
  return pos + 1
}
