import { CaptureUpdateAction, convertToExcalidrawElements, newElementWith } from '@excalidraw/excalidraw'
import type { ClipboardData } from '@excalidraw/excalidraw/clipboard'
import type { BinaryFileData, ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types'
import { ApiError, DisplayError } from '../api'
import { t } from '../i18n'
import {
  dataURLOf,
  embeddedPicture,
  ImageLoads,
  type ImageType,
  MAX_IMAGE_BYTES,
  newImageId,
  pictureOf,
  sizeOf,
  tooLarge,
  wrongType,
} from './images'
import { type Change, imageOf, type LocalElement } from './scene'
import type { BoardSync } from './sync'

type Point = { x: number; y: number }
type Prepared = { id: string; name: string; blob: Blob; dataURL: string; width: number; height: number }
type Skeletons = NonNullable<Parameters<typeof convertToExcalidrawElements>[0]>
type Pasted = NonNullable<ClipboardData['elements']>

const SHARE_OF_VIEW = 0.6
const GAP = 24

const fileOf = (id: string, type: string, dataURL: string): BinaryFileData => ({
  id: id as BinaryFileData['id'],
  mimeType: type as ImageType,
  dataURL: dataURL as BinaryFileData['dataURL'],
  created: Date.now(),
})

export const missingBytes = () => new DisplayError(t('whiteboard.images.missing'))
export const failureOf = (e: unknown) => (e instanceof ApiError || e instanceof DisplayError ? e : wrongType())

export type CanvasImages = {
  insert: (files: readonly File[], at: Point | null) => Promise<void>
  paste: (elements: Pasted, files: ClipboardData['files']) => { elements: Pasted; files: ClipboardData['files'] }
  follow: (elements: readonly LocalElement[]) => Change[]
  end: () => void
}

export function canvasImages(api: ExcalidrawImperativeAPI, sync: BoardSync, canWrite: () => boolean): CanvasImages {
  let ended = false
  const loads = new ImageLoads(
    sync.imagesUrl,
    ({ id, type, dataURL }) => {
      const file = fileOf(id, type, dataURL)
      const shown = api.getFiles()[id]
      if (shown) Object.assign(shown, file)
      else api.addFiles([file])
    },
    (id) => {
      if (!api.getFiles()[id]) sync.imageFailed({ name: '', error: new DisplayError(t('whiteboard.images.unread')) })
    },
  )
  sync.onCleaned = (id) => loads.want(id)

  const prepare = async (file: File): Promise<Prepared | null> => {
    try {
      const blob = await pictureOf(file)
      const [size, dataURL] = await Promise.all([sizeOf(blob), dataURLOf(blob)])
      return { id: newImageId(), name: file.name, blob, dataURL, ...size }
    } catch (e) {
      sync.imageFailed({ name: file.name, error: failureOf(e) })
      return null
    }
  }

  const layOut = (pictures: readonly Prepared[], at: Point | null) => {
    const { width, height, zoom, scrollX, scrollY } = api.getAppState()
    const columns = Math.ceil(Math.sqrt(pictures.length))
    const most = (SHARE_OF_VIEW * Math.min(width, height)) / zoom.value / columns
    const sized = pictures.map((picture) => {
      const scale = Math.min(1, most / picture.width, most / picture.height)
      return { picture, width: Math.max(picture.width * scale, 1), height: Math.max(picture.height * scale, 1) }
    })
    const rows = Array.from({ length: Math.ceil(sized.length / columns) }, (_, row) =>
      sized.slice(row * columns, (row + 1) * columns),
    )
    const heights = rows.map((row) => Math.max(...row.map((each) => each.height)))
    const middle = at ?? { x: width / 2 / zoom.value - scrollX, y: height / 2 / zoom.value - scrollY }
    let y = middle.y - (heights.reduce((a, b) => a + b, 0) + GAP * (rows.length - 1)) / 2
    return rows.flatMap((row, n) => {
      let x = middle.x - (row.reduce((sum, each) => sum + each.width, 0) + GAP * (row.length - 1)) / 2
      const top = y
      y += heights[n] + GAP
      return row.map(({ picture, ...size }) => {
        const placed = { type: 'image', fileId: picture.id, x, y: top, ...size }
        x += size.width + GAP
        return placed
      })
    })
  }

  return {
    insert: async (files, at) => {
      const pictures = (await Promise.all(files.map(prepare))).filter((picture) => picture !== null)
      if (!pictures.length) return
      if (ended || !canWrite()) {
        for (const { name } of pictures)
          sync.imageFailed({ name, error: new DisplayError(t('whiteboard.images.closed')) })
        return
      }
      for (const { id, blob, name } of pictures) sync.images.add(id, blob, name)
      api.addFiles(pictures.map(({ id, blob, dataURL }) => fileOf(id, blob.type, dataURL)))
      const made = convertToExcalidrawElements(layOut(pictures, at) as unknown as Skeletons).map((element) =>
        element.type === 'image' ? newElementWith(element, { status: 'saved' }) : element,
      )
      api.updateScene({
        elements: [...api.getSceneElementsIncludingDeleted(), ...made],
        appState: {
          selectedElementIds: Object.fromEntries(made.map(({ id }) => [id, true as const])),
          selectedGroupIds: {},
          editingGroupId: null,
        },
        captureUpdate: CaptureUpdateAction.IMMEDIATELY,
      })
    },
    paste: (elements, files) => {
      const ids = new Map<string, string | null>()
      const carried: Record<string, BinaryFileData> = {}
      const take = (id: string): string | null => {
        if (sync.images.knows(id)) return id
        const dataURL = files?.[id]?.dataURL
        const blob = embeddedPicture(dataURL)
        if (!blob || blob.size > MAX_IMAGE_BYTES) {
          const error = blob ? tooLarge() : dataURL?.startsWith('data:') ? wrongType() : missingBytes()
          sync.imageFailed({ name: '', error })
          return null
        }
        const fresh = newImageId()
        const base64 = String(dataURL).slice(String(dataURL).indexOf(','))
        carried[fresh] = fileOf(fresh, blob.type, `data:${blob.type};base64${base64}`)
        sync.images.add(fresh, blob, '')
        return fresh
      }
      const kept = elements.flatMap((element): Pasted[number][] => {
        if (element.type !== 'image') return [element]
        const from = String(element.fileId)
        const to = ids.has(from) ? (ids.get(from) ?? null) : take(from)
        ids.set(from, to)
        return to === null ? [] : [{ ...element, fileId: to as typeof element.fileId, status: 'saved' as const }]
      })
      return { elements: kept, files: Object.keys(carried).length ? carried : undefined }
    },
    follow: (elements) => {
      const files = api.getFiles()
      const strange: Change[] = []
      for (const element of elements) {
        if (element.isDeleted || element.type !== 'image') continue
        const id = imageOf(element)
        if (id !== null && sync.images.knows(id)) {
          if (!files[id]) loads.want(id)
          continue
        }
        const bytes = id === null || !canWrite() ? null : embeddedPicture(files[id]?.dataURL)
        if (id !== null && bytes) sync.images.add(id, bytes, '')
        else if (canWrite()) strange.push({ id: element.id, remove: true })
      }
      return strange
    },
    end: () => {
      ended = true
      sync.onCleaned = null
      loads.end()
    },
  }
}
