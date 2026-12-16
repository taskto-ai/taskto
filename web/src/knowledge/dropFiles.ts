import type { T } from '../i18n'

const MAX_ENTRIES = 1000
const MAX_DEPTH = 16
const MAX_PATH = 1024
const encoder = new TextEncoder()
const excluded =
  /^(?:\.|(?:node_modules|vendor|venv|__pycache__|git~1|taskto~1|id_(?:rsa|dsa|ecdsa|ed25519)|.*\.(?:key|pem|p12|pfx)|credentials\.json|service-account.*\.json)[. ]*$)/i

type Source = FileSystemEntry | File | null
type Upload = { path: string; file: File }
type Batch = { files: Upload[]; failures: string[] }

function capture(data: DataTransfer): Source[] {
  if (data.items?.length) {
    const sources: Source[] = []
    for (let i = 0; i < data.items.length; i++) {
      const item = data.items[i]
      if (item.kind !== 'file') continue
      try {
        const file = item.getAsFile?.()
        const entry = item.webkitGetAsEntry?.()
        sources.push(entry?.isDirectory || !file?.webkitRelativePath ? (entry ?? file) : file)
      } catch {
        sources.push(null)
      }
    }
    if (sources.length) return sources
  }
  return Array.from(data.files ?? [])
}

const validPart = (name: string) =>
  name !== '' && name === name.trim() && !/[/\\\p{Cc}]|^[a-z]:/iu.test(name) && encoder.encode(name).length <= 255

const readBatch = (reader: FileSystemDirectoryReader) =>
  new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject))

const readFile = (entry: FileSystemFileEntry) => new Promise<File>((resolve, reject) => entry.file(resolve, reject))

export async function dropFiles(
  data: DataTransfer | File[],
  folder: string,
  t: T,
  active: () => boolean,
): Promise<Batch> {
  const limit = { files: [], failures: [t('knowledge.drop.limit', { max: MAX_ENTRIES })] }
  if (
    Array.isArray(data)
      ? data.length > MAX_ENTRIES
      : data.items?.length > MAX_ENTRIES || data.files?.length > MAX_ENTRIES
  )
    return limit
  const sources = Array.isArray(data) ? data : capture(data)
  const files: Upload[] = []
  const failures: string[] = []
  const prefix = folder ? folder.split('/') : []
  if (prefix.some((part) => !validPart(part) || part === '.' || part === '..'))
    return { files, failures: [t('errors.doc_name_invalid', { name: folder })] }
  let remaining = MAX_ENTRIES

  const visit = async (source: Source, parent: string[]) => {
    if (!active() || --remaining < 0) return
    if (!source) {
      failures.push(t('knowledge.drop.unreadable'))
      return
    }
    const parts =
      source instanceof File && source.webkitRelativePath ? source.webkitRelativePath.split('/') : [source.name]
    const relative = [...parent, ...parts]
    const name = relative.join('/')
    const path = [...prefix, ...relative].join('/')
    if (parts.some((part) => !validPart(part) || part === '.' || part === '..') || parts.at(-1) !== source.name) {
      failures.push(t('errors.doc_name_invalid', { name }))
      return
    }
    if (parts.some((part) => excluded.test(part.normalize('NFKC').replace(/\p{Cf}/gu, '')))) {
      failures.push(t('knowledge.drop.excluded', { name }))
      return
    }
    if (relative.length + prefix.length > MAX_DEPTH) {
      failures.push(`${name}: ${t('errors.doc_path_too_deep', { max: MAX_DEPTH })}`)
      return
    }
    if (encoder.encode(path).length > MAX_PATH) {
      failures.push(`${name}: ${t('errors.doc_path_too_long', { max: MAX_PATH })}`)
      return
    }
    try {
      if ('isDirectory' in source && source.isDirectory && 'createReader' in source) {
        const reader = (source as FileSystemDirectoryEntry).createReader()
        let empty = true
        while (active() && remaining >= 0) {
          const batch = await readBatch(reader)
          if (!batch.length) {
            if (empty) failures.push(t('knowledge.drop.empty', { name }))
            return
          }
          empty = false
          for (const entry of batch) {
            await visit(entry, relative)
            if (remaining < 0 || !active()) return
          }
        }
      } else {
        const file = source instanceof File ? source : await readFile(source as FileSystemFileEntry)
        if (file.name !== source.name) failures.push(t('errors.doc_name_invalid', { name }))
        else files.push({ path, file })
      }
    } catch {
      failures.push(t('knowledge.uploadForm.unreadable', { name }))
    }
  }

  for (const source of sources) {
    await visit(source, [])
    if (remaining < 0) return limit
    if (!active()) break
  }
  if (!sources.length) failures.push(t('knowledge.drop.unreadable'))
  return { files, failures }
}
