const MAX_PIXELS = 16_000_000
const MAX_DIMENSION = 8192

export function drawableSize(width: number, height: number): boolean {
  return width > 0 && height > 0 && width <= MAX_DIMENSION && height <= MAX_DIMENSION && width * height <= MAX_PIXELS
}

function safePNG(bytes: ArrayBuffer): boolean {
  const b = new Uint8Array(bytes)
  const signature = [137, 80, 78, 71, 13, 10, 26, 10]
  if (b.length < 33 || !signature.every((v, i) => b[i] === v)) return false
  const view = new DataView(bytes)
  let offset = 8
  let first = true
  let data = false
  while (offset + 12 <= b.length) {
    const length = view.getUint32(offset)
    if (length > b.length - offset - 12) return false
    const type = String.fromCharCode(...b.subarray(offset + 4, offset + 8))
    if (first) {
      if (type !== 'IHDR' || length !== 13) return false
      const width = view.getUint32(offset + 8)
      const height = view.getUint32(offset + 12)
      if (!drawableSize(width, height)) return false
      first = false
    } else if (type === 'IHDR' || type === 'acTL' || type === 'fcTL' || type === 'fdAT') return false
    if (type === 'IDAT') data = true
    offset += length + 12
    if (type === 'IEND') return length === 0 && data && offset === b.length
  }
  return false
}

function safeJPEG(bytes: ArrayBuffer): boolean {
  const b = new Uint8Array(bytes)
  if (b.length < 4 || b[0] !== 0xff || b[1] !== 0xd8) return false
  let pos = 2
  let frame = false
  while (pos + 1 < b.length) {
    if (b[pos++] !== 0xff) return false
    while (b[pos] === 0xff) pos++
    const marker = b[pos++]
    if (marker === 0xd9) return false
    if (pos + 2 > b.length) return false
    const length = b[pos] * 256 + b[pos + 1]
    if (length < 2 || length > b.length - pos) return false
    if (marker === 0xc0) {
      if (frame || length < 11) return false
      const height = b[pos + 3] * 256 + b[pos + 4]
      const width = b[pos + 5] * 256 + b[pos + 6]
      if (!drawableSize(width, height)) return false
      frame = true
    } else if ((marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker)) || marker === 0xdc)
      return false
    pos += length
    if (marker === 0xda) {
      if (!frame) return false
      while (pos + 1 < b.length) {
        if (b[pos++] !== 0xff) continue
        while (b[pos] === 0xff) pos++
        const next = b[pos++]
        if (next === 0x00 || (next >= 0xd0 && next <= 0xd7)) continue
        return next === 0xd9 && pos === b.length
      }
      return false
    }
  }
  return false
}

export function rasterType(bytes: ArrayBuffer): 'image/png' | 'image/jpeg' | null {
  return safePNG(bytes) ? 'image/png' : safeJPEG(bytes) ? 'image/jpeg' : null
}
