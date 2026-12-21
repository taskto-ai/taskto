import { readdirSync, readFileSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'
import { expect, test } from 'vitest'

const root = resolve(__dirname, '..')

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return sources(path)
    return /\.(css|tsx)$/.test(entry.name) && !/\.test\./.test(entry.name) ? [path] : []
  })
}

const dropTargets: Record<string, string[]> = {
  'boards/boards.css': ['.ui-board-column[data-drop]'],
  'apps/KanbanView.css': ['.ui-app-kanban-column[data-over]'],
  'conversations/Attach.css': ['.ui-chat-box[data-dropping]'],
  'knowledge/dropUpload.css': [
    '.kb-droppable[data-dropping], .kb-droppable .ui-row[data-dropping], .kb-droppable .kb-tree-row[data-dropping]',
  ],
  'settings/ProfilePicture.css': ['.profile-picture[data-dragging]'],
  'ui/FileDrop.css': ['.ui-filedrop[data-dragging]'],
}

function dashedSelectors(css: string): string[] {
  const found: string[] = []
  for (const rule of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (/\bdashed\b/.test(rule[2] ?? '')) found.push((rule[1] ?? '').trim().replace(/\s+/g, ' '))
  }
  return found
}

test('a dashed outline marks only a place to drop, and only while something is dragged over it', () => {
  const seen: Record<string, string[]> = {}
  for (const file of sources(root)) {
    const name = relative(root, file)
    const text = readFileSync(file, 'utf8')
    const selectors = name.endsWith('.css') ? dashedSelectors(text) : text.includes('dashed') ? [name] : []
    if (selectors.length > 0) seen[name] = selectors
  }
  const knownExceptions = ['knowledge/preview/xlsx/read.ts']
  for (const name of knownExceptions) delete seen[name]
  expect(seen).toEqual(dropTargets)
})

test('the empty state draws no outline', () => {
  const css = readFileSync(resolve(__dirname, 'EmptyState.css'), 'utf8')
  expect(css).not.toMatch(/border|outline/)
})

test('the public page’s empty states stand in the same reading column as its document', () => {
  const css = readFileSync(resolve(__dirname, '../publish/publish.css'), 'utf8')
  const rule = css.match(/\.pub > \.ui-empty\s*\{([^}]*)\}/)?.[1] ?? ''
  expect(rule).toMatch(/max-inline-size:\s*var\(--width-reading\)/)
  expect(rule).toMatch(/margin-inline:\s*auto/)
})
