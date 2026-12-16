import { useRef } from 'react'
import { ApiError, api, type Doc } from '../api'
import { has, type T } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'

export type Change = { commit: string; doc?: Doc }

const DELETED_AUTHOR = 'deleted-user@deleted.invalid'
export const authorName = (a: { name: string; email: string }, t: T) =>
  a.email === DELETED_AUTHOR ? t('common.deletedUser') : a.name

export type Commit = {
  commit: string
  author: { name: string; email: string }
  agent?: string
  time: string
  message: string
  change?: 'create' | 'update' | 'delete'
  version?: string
  versioned?: boolean
}

export type DefaultMessage = 'create' | 'update' | 'delete' | 'restore' | 'move'

const FILE_NAME = /\.[A-Za-z0-9]+$/

const looksLikeAPath = (name: string) =>
  name !== '' && !name.startsWith('/') && !name.includes('//') && (FILE_NAME.test(name) || name.includes('/'))

export function defaultMessage(
  message: string,
  path: string,
  change?: Commit['change'],
  olderChange?: Commit['change'],
): DefaultMessage | null {
  if (message === `Create ${path}`) return change === 'create' ? 'create' : null
  if (message === `Update ${path}`) return change === 'update' ? 'update' : null
  if (message === `Delete ${path}`) return change === 'delete' ? 'delete' : null
  const restored = `Restore ${path} from `
  if (message.startsWith(restored) && /^[0-9a-f]{7}$/.test(message.slice(restored.length))) {
    const ofDeletedFile = change === 'create' && olderChange === 'delete'
    return change === 'update' || ofDeletedFile ? 'restore' : null
  }
  const from = `Move ${path} to `
  if (change === 'delete' && message.startsWith(from) && looksLikeAPath(message.slice(from.length))) return 'move'
  const to = ` to ${path}`
  if (
    change === 'create' &&
    message.startsWith('Move ') &&
    message.endsWith(to) &&
    looksLikeAPath(message.slice('Move '.length, message.length - to.length))
  )
    return 'move'
  return null
}

export const encodePath = (path: string) => path.split('/').map(encodeURIComponent).join('/')

export const isConflict = (e: unknown) => e instanceof ApiError && e.status === 409
export const isStale = (e: unknown) => e instanceof ApiError && (e.status === 409 || e.status === 404)
export const isNamedConflict = (e: unknown) =>
  e instanceof ApiError && e.status === 409 && !!e.code && e.code !== 'doc_conflict' && has(`errors.${e.code}`)
export const isMarkdown = (path: string) => /\.md$/i.test(path)
export const isWhiteboard = (path: string) => /\.whiteboard\.json$/i.test(path)
const WHITEBOARD_SUFFIX = /\.whiteboard\.json$/i
export const docLabel = (path: string) => {
  const label = path.replace(WHITEBOARD_SUFFIX, '')
  return label === '' || label.endsWith('/') ? path : label
}
export const docName = (path: string) => docLabel(path.split('/').pop() ?? path)
export const documentTitle = (doc: { path: string; title?: string }) =>
  isWhiteboard(doc.path) ? docName(doc.path) : doc.title || doc.path
export const docIcon = (path: string) => (isWhiteboard(path) ? 'sticky' : 'file')
export const isWord = (path: string) => /\.docx$/i.test(path)
export const isSlides = (path: string) => /\.pptx$/i.test(path)
export const isSpreadsheet = (path: string) => /\.xlsx$/i.test(path)
export const isVideo = (path: string) => /\.(mp4|m4v|mov|webm|ogv)$/i.test(path)
export const isImage = (path: string) => /\.(png|jpe?g|gif|webp|avif)$/i.test(path)
export const isAudio = (path: string) => /\.(mp3|m4a|aac|wav|flac|ogg|oga|opus|weba)$/i.test(path)

async function listDocs(base: string, collection: 'wiki' | 'personal'): Promise<Doc[]> {
  const same = sameLogin()
  const docs: Doc[] = []
  let after = ''
  do {
    const page = await api<{ docs: Doc[]; next?: string }>(
      `${base}/docs?limit=1000${collection === 'personal' ? '&collection=personal' : ''}${after ? `&after=${encodeURIComponent(after)}` : ''}`,
    )
    if (!same()) return listDocs(base, collection)
    docs.push(...page.docs)
    after = page.next ?? ''
  } while (after)
  return docs
}

export function resolveDocLink(from: string, href: string): string | null {
  if (/^([a-z][a-z0-9+.-]*:|\/|#|\?)/i.test(href)) return null
  let target: string
  try {
    target = decodeURIComponent(href.replace(/[?#].*$/, ''))
  } catch {
    return null
  }
  if (!target || target.trim() !== target || /^(?:[a-z][a-z0-9+.-]*:|\/)|[\\\p{Cc}]/iu.test(target)) return null
  const parts = from.split('/').slice(0, -1)
  for (const part of target.split('/')) {
    if (part === '..') {
      if (parts.length === 0) return null
      parts.pop()
    } else if (part !== '.' && part !== '') parts.push(part)
  }
  return parts.length > 0 ? parts.join('/') : null
}

export function useLatest<T>(value: T) {
  const ref = useRef(value)
  ref.current = value
  return ref
}

export { useMounted } from '../mounted'

export const useDocs = (base: string | null, collection: 'wiki' | 'personal' = 'wiki') =>
  useLoad(() => (base ? listDocs(base, collection) : Promise.resolve(undefined)), [base, collection])

export const useDoc = (url: string, path: string) => {
  const read = isMarkdown(path) ? url : `${url}${url.includes('?') ? '&' : '?'}metadata=true`
  return useLoad(() => api<Doc>(read), [read])
}
