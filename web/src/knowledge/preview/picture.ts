import { gifFrames } from './gif'
import { rasterType } from './raster'
import { webpFrames } from './webp'

export interface Picture {
  type: 'image/png' | 'image/jpeg' | 'image/gif' | 'image/webp'
  animated: boolean
}

export function readPicture(bytes: ArrayBuffer): Picture | null {
  const still = rasterType(bytes)
  if (still) return { type: still, animated: false }
  const gif = gifFrames(bytes)
  if (gif) return { type: 'image/gif', animated: gif > 1 }
  const webp = webpFrames(bytes)
  return webp ? { type: 'image/webp', animated: webp > 1 } : null
}

export async function firstFrame(picture: Blob): Promise<Blob | null> {
  const frame = await createImageBitmap(picture)
  const canvas = document.createElement('canvas')
  try {
    canvas.width = frame.width
    canvas.height = frame.height
    const context = canvas.getContext('2d')
    if (!context) return null
    context.drawImage(frame, 0, 0)
  } finally {
    frame.close()
  }
  return new Promise((resolve) => canvas.toBlob(resolve))
}
