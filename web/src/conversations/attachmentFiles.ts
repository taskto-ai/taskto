export const MAX_ATTACHMENTS = 10
export const MAX_NAME_TRIES = 20

const FOLDER = 'attachments'
const NAME_LIMIT = 255
const RESERVED = /^(?:\.|\.\.|\.git|\.taskto|\.gitmodules|taskto~1|git~1)$/i
const FILES_HEADERS = [
  "Attached files (in the user's knowledge base):",
  'Attached files (use read_doc with the path and space_id):',
]

export type FileRef = { space: number; path: string; version?: string }

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

export function folderFor(now: Date): string {
  return `${FOLDER}/${now.getUTCFullYear()}-${pad(now.getUTCMonth() + 1)}-${pad(now.getUTCDate())}`
}

function extensionOf(name: string): { stem: string; ext: string } {
  const dot = name.lastIndexOf('.')
  return dot > 0 && dot >= name.length - 12
    ? { stem: name.slice(0, dot), ext: name.slice(dot) }
    : { stem: name, ext: '' }
}

const encoder = new TextEncoder()
const segmenter =
  typeof Intl.Segmenter === 'function' ? new Intl.Segmenter(undefined, { granularity: 'grapheme' }) : null

function byteLength(text: string): number {
  return encoder.encode(text).length
}

function characters(text: string): string[] {
  if (!segmenter) return Array.from(text)
  return Array.from(segmenter.segment(text)).flatMap((part) =>
    byteLength(part.segment) > NAME_LIMIT ? Array.from(part.segment) : [part.segment],
  )
}

function truncated(text: string, budget: number): string {
  let used = 0
  let kept = ''
  for (const character of characters(text)) {
    used += byteLength(character)
    if (used > budget) break
    kept += character
  }
  return kept
}

function fitted(name: string, suffix: string): string {
  const { stem, ext } = extensionOf(name)
  const room = NAME_LIMIT - byteLength(suffix) - byteLength(ext)
  if (room < 1) return truncated(name + suffix, NAME_LIMIT)
  return truncated(stem, room) + suffix + ext
}

export function cleanName(name: string): string {
  const flat = Array.from(name.normalize('NFC'))
    .map((ch) => (ch === '/' || ch === '\\' || ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127 ? '_' : ch))
    .join('')
    .trim()
  const fit = fitted(flat, '')
  if (fit === '' || RESERVED.test(fit)) {
    const rest = fit.replace(/^\.+/, '')
    return rest === '' ? 'file' : `file-${rest}`
  }
  return fit
}

export function numbered(name: string, n: number): string {
  if (n <= 1) return name
  return fitted(name, ` (${n})`)
}

const IMAGE_EXTENSIONS: Record<string, string> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
  'image/avif': 'avif',
  'image/bmp': 'bmp',
  'image/svg+xml': 'svg',
}

export function pastedName(file: Pick<File, 'name' | 'type'>, now: Date): string {
  const extension = IMAGE_EXTENSIONS[file.type]
  if (!extension || !/^image\.[a-z0-9]+$/i.test(file.name)) return file.name
  return `pasted-image-${pad(now.getUTCHours())}${pad(now.getUTCMinutes())}${pad(now.getUTCSeconds())}.${extension}`
}

export function nameOf(path: string): string {
  return path.slice(path.lastIndexOf('/') + 1)
}

export function documentUrl(base: string, path: string): string {
  return `${base}/docs/${path.split('/').map(encodeURIComponent).join('/')}`
}

export function rawUrl(workspaceBase: string, ref: FileRef): string {
  return `${documentUrl(`${workspaceBase}/spaces/${ref.space}`, ref.path)}?raw=true`
}

export function typedText(content: string): string {
  const own = Math.max(...FILES_HEADERS.map((header) => content.lastIndexOf(`\n\n${header}`)))
  return own >= 0 ? content.slice(0, own) : FILES_HEADERS.some((header) => content.startsWith(header)) ? '' : content
}

export function parseRefs(raw: string | null): FileRef[] {
  if (raw === null) return []
  try {
    const value: unknown = JSON.parse(raw)
    if (!Array.isArray(value)) return []
    return value
      .flatMap((item) => {
        const ref = item as Partial<FileRef> | null
        return ref && Number.isInteger(ref.space) && (ref.space ?? 0) > 0 && typeof ref.path === 'string'
          ? [
              {
                space: ref.space as number,
                path: ref.path,
                ...(typeof ref.version === 'string' ? { version: ref.version } : {}),
              },
            ]
          : []
      })
      .filter((ref) => ref.path.startsWith(`${FOLDER}/`))
      .slice(0, MAX_ATTACHMENTS)
  } catch {
    return []
  }
}
