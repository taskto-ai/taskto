import { ApiError } from '../api'
import { isSvg } from '../knowledge/docs'
import { MAX_PREVIEW_BYTES, readPreviewBytes } from '../knowledge/preview/bytes'
import { rasterType } from '../knowledge/preview/raster'
import { drawableSvg, MAX_SVG_BYTES } from '../svg/drawableSvg'

const CHECKED_RASTER = /\.(png|jpe?g)$/i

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

export async function checkedPicture(name: string, bytes: ArrayBuffer, still: boolean): Promise<string | Blob | null> {
  if (isSvg(name)) return drawableSvg(bytes, MAX_SVG_BYTES, still)?.src ?? null
  const type = rasterType(bytes)
  return type && new Blob([bytes], { type })
}
