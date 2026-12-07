export const MAX_ATTACHMENTS = 10
export const MAX_NAME_TRIES = 20

const FOLDER = 'attachments'
const NAME_LIMIT = 120
const RESERVED = /^(?:\.|\.\.|\.git|\.taskto|\.gitmodules|taskto~1|git~1)$/i
const FILES_HEADER = "Attached files (in the user's knowledge base):"

export type FileRef = { space: number; path: string }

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

export function cleanName(name: string): string {
  const flat = Array.from(name.normalize('NFC'))
    .map((ch) => (ch === '/' || ch === '\\' || ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127 ? '_' : ch))
    .join('')
    .trim()
  if (flat === '' || RESERVED.test(flat)) {
    const rest = flat.replace(/^\.+/, '')
    return rest === '' ? 'file' : `file-${rest}`
  }
  if (flat.length <= NAME_LIMIT) return flat
  const { stem, ext } = extensionOf(flat)
  return stem.slice(0, NAME_LIMIT - ext.length) + ext
}

export function numbered(name: string, n: number): string {
  if (n <= 1) return name
  const { stem, ext } = extensionOf(name)
  return `${stem} (${n})${ext}`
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

export function typedText(content: string): string {
  const own = content.lastIndexOf(`\n\n${FILES_HEADER}`)
  return own >= 0 ? content.slice(0, own) : content.startsWith(FILES_HEADER) ? '' : content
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
          ? [{ space: ref.space as number, path: ref.path }]
          : []
      })
      .filter((ref) => ref.path.startsWith(`${FOLDER}/`))
      .slice(0, MAX_ATTACHMENTS)
  } catch {
    return []
  }
}
