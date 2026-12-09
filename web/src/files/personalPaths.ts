import { documentItem, routePath } from '../router'

export const personalRoot = 'attachments/.personal'
export const chatUploads = 'attachments'
const dayFolder = /^attachments\/[0-9]{4}-[0-9]{2}-[0-9]{2}(\/|$)/

export function isPersonalPath(path: string): boolean {
  return path === personalRoot || path.startsWith(`${personalRoot}/`) || dayFolder.test(path)
}

export function personalLabel(path: string): string {
  return path.startsWith(`${personalRoot}/`) ? path.slice(personalRoot.length + 1) : path
}

export function personalMoveRoot(path: string): string {
  return path.split('/').slice(0, 2).join('/')
}

export function filesFolderPath(workspace: number, folder: string): string {
  return routePath({ workspace, section: 'files', item: folder === personalRoot ? undefined : `folder:${folder}` })
}

export function personalFilePath(workspace: number, space: number, path: string): string {
  return routePath({ workspace, section: 'files', item: documentItem(space, path) })
}
