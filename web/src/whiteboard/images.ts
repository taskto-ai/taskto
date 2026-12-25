import { ApiError, apiBytesResponse, NetworkError, whiteboardImage } from '../api'
import { RECONNECT_MAX_MS, RECONNECT_MS } from './usePresence'

export const IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'] as const
export type ImageType = (typeof IMAGE_TYPES)[number]
export const MAX_IMAGE_MIB = 10
export const MAX_IMAGE_BYTES = MAX_IMAGE_MIB << 20
const UPLOADS_AT_ONCE = 2
const LOADS_AT_ONCE = 4
const HEAD_BYTES = 12
const EMBEDDED = /^data:image\/(?:png|jpeg|webp|gif);base64,([a-z0-9+/]+={0,2})$/i
const PASSING = new Set([408, 429, 500, 502, 503, 504])

export type Adding = { count: number; sent: number; total: number; waiting: boolean }
export type FailedImage = { name: string; error: unknown }
export type ImageFile = { id: string; type: ImageType; dataURL: string }

export const newImageId = () =>
  [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, '0')).join('')

const refusal = (status: number, code: string, params?: Record<string, number>) =>
  new ApiError(status, code, { code, params })
export const wrongType = () => refusal(415, 'whiteboard_image_type')
export const tooLarge = () => refusal(413, 'whiteboard_image_too_large', { max_mib: MAX_IMAGE_MIB })

export function typeOf(head: Uint8Array): ImageType | null {
  const text = String.fromCharCode(...head.subarray(0, HEAD_BYTES))
  if (text.startsWith('\x89PNG\r\n\x1a\n')) return 'image/png'
  if (text.startsWith('\xff\xd8\xff')) return 'image/jpeg'
  if (/^GIF8[79]a/.test(text)) return 'image/gif'
  return /^RIFF[\s\S]{4}WEBP/.test(text) ? 'image/webp' : null
}

export async function pictureOf(file: Blob): Promise<Blob> {
  const type = typeOf(new Uint8Array(await file.slice(0, HEAD_BYTES).arrayBuffer()))
  if (!type) throw wrongType()
  if (file.size > MAX_IMAGE_BYTES) throw tooLarge()
  return new Blob([file], { type })
}

export function embeddedPicture(dataURL: unknown): Blob | null {
  const base64 = typeof dataURL === 'string' ? EMBEDDED.exec(dataURL)?.[1] : undefined
  if (!base64) return null
  let raw: string
  try {
    raw = atob(base64)
  } catch {
    return null
  }
  const bytes = Uint8Array.from(raw, (c) => c.charCodeAt(0))
  const type = typeOf(bytes)
  return type ? new Blob([bytes], { type }) : null
}

export function dataURLOf(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(blob)
  })
}

export async function sizeOf(blob: Blob): Promise<{ width: number; height: number }> {
  const url = URL.createObjectURL(blob)
  try {
    return await new Promise((resolve, reject) => {
      const img = new Image()
      img.onload = () => resolve({ width: img.naturalWidth, height: img.naturalHeight })
      img.onerror = () => reject(wrongType())
      img.src = url
    })
  } finally {
    URL.revokeObjectURL(url)
  }
}

const passes = (e: unknown) => e instanceof NetworkError || (e instanceof ApiError && PASSING.has(e.status))
const waitAfter = (tries: number) => Math.min(RECONNECT_MS * 2 ** tries, RECONNECT_MAX_MS)

type Upload = { blob: Blob; name: string; sent: number; tries: number; running: boolean; timer?: Timer }
type Timer = ReturnType<typeof setTimeout>

export type UploadEvents = {
  progress: (adding: Adding | null) => void
  saved: (id: string, cleaned: boolean) => void
  failed: (id: string, failure: FailedImage) => void
}

export class ImageUploads {
  private readonly there = new Set<string>()
  private readonly uploads = new Map<string, Upload>()
  private readonly stop = new AbortController()

  constructor(
    private readonly url: string,
    private readonly events: UploadEvents,
  ) {
    window.addEventListener('online', this.online)
  }

  knows(id: string) {
    return this.there.has(id) || this.uploads.has(id)
  }

  holds(id: string) {
    return this.uploads.has(id)
  }

  note(ids: Iterable<string>) {
    for (const id of ids) this.there.add(id)
  }

  add(id: string, blob: Blob, name: string) {
    if (this.stop.signal.aborted || this.uploads.has(id)) return
    this.there.delete(id)
    this.uploads.set(id, { blob, name, sent: 0, tries: 0, running: false })
    this.next()
  }

  end() {
    this.stop.abort()
    for (const { timer } of this.uploads.values()) clearTimeout(timer)
    this.uploads.clear()
    window.removeEventListener('online', this.online)
  }

  private readonly online = () => {
    for (const upload of this.uploads.values()) {
      clearTimeout(upload.timer)
      upload.timer = undefined
      upload.tries = 0
    }
    this.next()
  }

  private next() {
    this.tell()
    const all = [...this.uploads]
    let running = all.filter(([, upload]) => upload.running).length
    for (const [id, upload] of all) {
      if (running >= UPLOADS_AT_ONCE) return
      if (upload.running || upload.timer !== undefined) continue
      running++
      void this.send(id, upload)
    }
  }

  private async send(id: string, upload: Upload) {
    upload.running = true
    try {
      const { size } = await whiteboardImage(`${this.url}/${id}`, upload.blob, this.stop.signal, (sent) => {
        upload.sent = sent
        this.tell()
      })
      if (this.stop.signal.aborted) return
      this.uploads.delete(id)
      this.there.add(id)
      this.events.saved(id, size !== upload.blob.size)
    } catch (e) {
      if (this.stop.signal.aborted) return
      upload.running = false
      upload.sent = 0
      if (passes(e)) {
        upload.timer = setTimeout(
          () => {
            upload.timer = undefined
            this.next()
          },
          waitAfter(upload.tries++),
        )
      } else {
        this.uploads.delete(id)
        this.events.failed(id, { name: upload.name, error: e })
      }
    }
    if (!this.stop.signal.aborted) this.next()
  }

  private tell() {
    const all = [...this.uploads.values()]
    const sum = (of: (upload: Upload) => number) => all.reduce((n, upload) => n + of(upload), 0)
    this.events.progress(
      all.length
        ? {
            count: all.length,
            sent: sum(({ sent, blob }) => Math.min(sent, blob.size)),
            total: sum(({ blob }) => blob.size),
            waiting: all.some(({ timer }) => timer !== undefined),
          }
        : null,
    )
  }
}

export class ImageLoads {
  private readonly asked = new Set<string>()
  private readonly waiting: Array<{ id: string; tries: number }> = []
  private readonly stop = new AbortController()
  private running = 0

  constructor(
    private readonly url: string,
    private readonly loaded: (file: ImageFile) => void,
    private readonly missing: (id: string) => void,
  ) {}

  want(id: string) {
    if (this.asked.has(id)) return
    this.asked.add(id)
    this.waiting.push({ id, tries: 0 })
    this.next()
  }

  end() {
    this.stop.abort()
    this.waiting.length = 0
  }

  private next() {
    while (this.running < LOADS_AT_ONCE) {
      const job = this.waiting.shift()
      if (!job) return
      this.running++
      void this.load(job)
    }
  }

  private async load(job: { id: string; tries: number }) {
    const { signal } = this.stop
    try {
      const blob = await (await apiBytesResponse(`${this.url}/${job.id}`, { signal })).blob()
      const type = IMAGE_TYPES.find((each) => each === blob.type)
      if (!type) throw wrongType()
      const dataURL = await dataURLOf(blob)
      if (!signal.aborted) this.loaded({ id: job.id, type, dataURL })
    } catch (e) {
      if (signal.aborted) return
      if (passes(e) || e instanceof TypeError) {
        setTimeout(() => {
          if (signal.aborted) return
          this.waiting.push({ id: job.id, tries: job.tries + 1 })
          this.next()
        }, waitAfter(job.tries))
      } else this.missing(job.id)
    }
    this.running--
    this.next()
  }
}
