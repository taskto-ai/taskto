import { routePath } from '../router'

const returns = new Map<string | null, { document: string; folder: string }>()

export function filesFolderPath(workspace: number, folder: string): string {
  return routePath({ workspace, section: 'files', item: folder ? `folder:${folder}` : undefined })
}

export function rememberFiles(place: string | null, document: string, folder: string) {
  returns.set(place, { document, folder })
}

export function filesReturn(place: string | null, document: string | undefined): string | null {
  const entry = returns.get(place)
  return entry && entry.document === document ? entry.folder : null
}

export function clearFilesReturn(place: string | null) {
  returns.delete(place)
}
