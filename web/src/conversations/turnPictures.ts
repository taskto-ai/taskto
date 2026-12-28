import type { Space } from '../api'
import { rawUrl } from './attachmentFiles'
import { type FilesChange, savedVersionUrl, type TurnFiles } from './cliFiles'
import { canBePicture } from './pictureFile'
import type { ChatMessage } from './transcript'

export type TurnPicture = {
  key: string
  name: string
  space: number
  path: string
  saved: string
  current: string
}

const PRIVATE_FOLDER = 'My files'

const savedAt = (c: FilesChange) => c.to ?? c.path

const lastPart = (path: string) => path.slice(path.lastIndexOf('/') + 1)

function pictureOf(c: FilesChange, workspaceBase: string): TurnPicture | undefined {
  const saved = savedVersionUrl(workspaceBase, c)
  const path = savedAt(c)
  if (!saved || c.space === undefined || !canBePicture(path)) return undefined
  return {
    key: `${c.commit}:${c.space}:${path}`,
    name: lastPart(path),
    space: c.space,
    path,
    saved,
    current: `${rawUrl(workspaceBase, { space: c.space, path })}&version=${c.version}`,
  }
}

export function savedPictures(files: TurnFiles, workspaceBase: string): TurnPicture[] {
  return files.changes.flatMap((c) => pictureOf(c, workspaceBase) ?? [])
}

function writtenNames(href: string): string[] {
  const names = [href]
  try {
    names.push(decodeURIComponent(href))
  } catch {}
  return names.map((name) => name.replace(/^\.\//, ''))
}

function certainFolder(space: Space | undefined): string | undefined {
  return space?.kind === 'private' ? PRIVATE_FOLDER : undefined
}

export function pictureNamed(
  href: string,
  files: TurnFiles,
  workspaceBase: string,
  spaces: ReadonlyMap<number, Space> | undefined,
): TurnPicture | undefined {
  const written = writtenNames(href)
  const names = (path: string, folder?: string) =>
    written.some((name) => name === path || name === lastPart(path) || (folder && name === `files/${folder}/${path}`))
  const named = files.changes.filter((c) => {
    const folder = certainFolder(c.space === undefined ? undefined : spaces?.get(c.space))
    return names(savedAt(c), folder) || (c.outcome !== 'moved' && names(c.path, folder))
  })
  if (named.length !== 1 || files.more > 0 || files.skipped.some((s) => names(s.path))) return undefined
  return pictureOf(named[0], workspaceBase)
}

export function filesOfTurns(
  messages: readonly ChatMessage[],
  files: ReadonlyMap<string, TurnFiles>,
): Map<string, TurnFiles> {
  const out = new Map<string, TurnFiles>()
  let turn: TurnFiles | undefined
  for (const m of messages.toReversed()) {
    if (m.role === 'user') turn = undefined
    turn = files.get(m.key) ?? turn
    if (turn && m.role === 'assistant') out.set(m.key, turn)
  }
  return out
}
