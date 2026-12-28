import { ApiError } from '../api'
import { isSvg } from '../knowledge/docs'
import { MAX_PREVIEW_BYTES, readPreviewBytes } from '../knowledge/preview/bytes'
import { firstFrame, readPicture } from '../knowledge/preview/picture'
import { MAX_SVG_BYTES } from '../svg/drawableSvg'
import { drawSvg } from '../svg/drawSvg'

const CHECKED_RASTER = /\.(png|jpe?g|gif|webp)$/i

export type DrawPicture = (still: boolean, signal: AbortSignal) => Promise<string | Blob | null>

export const canBePicture = (path: string) => isSvg(path) || CHECKED_RASTER.test(path)

export async function readSavedPicture(
  { name, saved, current }: { name: string; saved: string; current: string },
  signal: AbortSignal,
): Promise<ArrayBuffer | null> {
  const limit = isSvg(name) ? MAX_SVG_BYTES : MAX_PREVIEW_BYTES
  try {
    return await readPreviewBytes(saved, signal, limit)
  } catch (e) {
    if (!(e instanceof ApiError) || e.status !== 404) throw e
    return readPreviewBytes(current, signal, limit)
  }
}

export function checkedPicture(name: string, bytes: ArrayBuffer): DrawPicture | null {
  if (isSvg(name)) return async (still, signal) => (await drawSvg(bytes, { still, signal }))?.src ?? null
  const picture = readPicture(bytes)
  if (!picture) return null
  const file = new Blob([bytes], { type: picture.type })
  return async (still) => (still && picture.animated ? firstFrame(file) : file)
}
