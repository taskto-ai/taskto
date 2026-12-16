import { api, type Doc, ws } from '../api'
import { parseDocumentItem, parseRoute } from '../router'
import { documentUrl } from './attachmentFiles'

export type CitedDocument = { space: number; path: string; version: string }

export function citedDocument(href: string, workspace: number): CitedDocument | null {
  let url: URL
  try {
    url = new URL(href, window.location.origin)
  } catch {
    return null
  }
  const version = url.searchParams.get('v')
  const route = parseRoute(url.pathname)
  if (url.origin !== window.location.origin || !version || route?.workspace !== workspace) return null
  const target = route.section === 'knowledge' ? parseDocumentItem(route.item) : null
  return target?.path ? { space: target.space, path: target.path, version } : null
}

export async function citedVersionIsCurrent(workspace: number, cited: CitedDocument): Promise<boolean> {
  try {
    const base = `${ws(workspace)}/spaces/${cited.space}`
    const doc = await api<Doc>(`${documentUrl(base, cited.path)}?metadata=true`)
    return doc.version === cited.version
  } catch {
    return true
  }
}
