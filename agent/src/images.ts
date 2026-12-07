export const MAX_IMAGES = 5
export const MAX_IMAGE_BYTES = 5 << 20
export const MAX_IMAGES_TOTAL_BYTES = 15 << 20
export const MAX_SUBMIT_BODY = 24 << 20

export type InputImage = { mime: string; data: string }

export class ImagesError extends Error {}

const SIGNATURES: Record<string, (bytes: Buffer) => boolean> = {
  'image/png': (b) => b.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])),
  'image/jpeg': (b) => b.length >= 3 && b[0] === 0xff && b[1] === 0xd8 && b[2] === 0xff,
  'image/gif': (b) => ['GIF87a', 'GIF89a'].includes(b.subarray(0, 6).toString('latin1')),
  'image/webp': (b) =>
    b.length >= 12 && b.subarray(0, 4).toString('latin1') === 'RIFF' && b.subarray(8, 12).toString('latin1') === 'WEBP',
}

const BASE64 = /^[A-Za-z0-9+/]*={0,2}$/

export function parseImages(value: unknown): InputImage[] {
  if (value === undefined) return []
  if (!Array.isArray(value) || value.length > MAX_IMAGES) {
    throw new ImagesError(`images must be a list of up to ${MAX_IMAGES}`)
  }
  let total = 0
  return value.map((item, i) => {
    const image = item as Partial<InputImage> | null
    if (
      typeof image !== 'object' ||
      image === null ||
      typeof image.mime !== 'string' ||
      typeof image.data !== 'string'
    ) {
      throw new ImagesError(`images[${i}] must be { mime, data }`)
    }
    const check = SIGNATURES[image.mime]
    if (!check) throw new ImagesError(`images[${i}].mime must be image/png, image/jpeg, image/gif or image/webp`)
    if (image.data.length > Math.ceil((MAX_IMAGE_BYTES * 4) / 3) + 4 || !BASE64.test(image.data)) {
      throw new ImagesError(`images[${i}].data must be base64 of up to ${MAX_IMAGE_BYTES >> 20} MiB`)
    }
    const bytes = Buffer.from(image.data, 'base64')
    if (bytes.length === 0 || bytes.length > MAX_IMAGE_BYTES || !check(bytes)) {
      throw new ImagesError(`images[${i}].data is not a ${image.mime} of up to ${MAX_IMAGE_BYTES >> 20} MiB`)
    }
    total += bytes.length
    if (total > MAX_IMAGES_TOTAL_BYTES) {
      throw new ImagesError(`images together must be up to ${MAX_IMAGES_TOTAL_BYTES >> 20} MiB`)
    }
    return { mime: image.mime, data: image.data }
  })
}

export function userContent(text: string, images: InputImage[]) {
  if (images.length === 0) return text
  return [
    { type: 'text' as const, text },
    ...images.map((image) => ({ type: 'image' as const, data: image.data, mimeType: image.mime })),
  ]
}

function withoutData(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(withoutData)
  if (typeof value !== 'object' || value === null) return value
  const entries = Object.entries(value as Record<string, unknown>)
  const image = (value as { type?: unknown }).type === 'image'
  return Object.fromEntries(entries.map(([key, v]) => [key, image && key === 'data' ? '' : withoutData(v)]))
}

export function withoutImageData(json: string): string {
  if (!json.includes('"image"')) return json
  return JSON.stringify(withoutData(JSON.parse(json)))
}
