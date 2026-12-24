import {
  CaptureUpdateAction,
  Excalidraw,
  FONT_FAMILY,
  MainMenu,
  mutateElement,
  restoreElements,
  viewportCoordsToSceneCoords,
} from '@excalidraw/excalidraw'
import type { ClipboardData } from '@excalidraw/excalidraw/clipboard'
import type { AppState, ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types'
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { WhiteboardSnapshot } from '../api'
import { useLocale } from '../i18n'
import { CursorLayer, type CursorLayerProps, type View } from './CursorLayer'
import { type CanvasImages, canvasImages } from './canvasImages'
import { type CanvasShapes, canvasShapes, makesUndoSteps } from './canvasShapes'
import { IMAGE_TYPES } from './images'
import { drawableFill, isLong, piecesOf, secondPiece } from './limits'
import { ShapesPanel } from './ShapesPanel'
import { type Change, canHold, type LocalElement, type Props, safeLink, viewOf } from './scene'
import type { ShapeEditor } from './shapeList'
import type { BoardSync, Editor } from './sync'
import { useMode } from './theme'
import '@excalidraw/excalidraw/index.css'

export type Dropped = 'content' | 'link' | 'webImage' | 'fill'
export type ShapeList = {
  editor: ShapeEditor
  Panel: typeof ShapesPanel
  addImages: (files: readonly File[]) => void
}
export type CanvasProps = {
  opening: WhiteboardSnapshot
  sync: BoardSync
  canWrite: boolean
  name: string
  people: Pick<CursorLayerProps, 'cursors' | 'members' | 'now'>
  onPointer: (x: number, y: number) => void
  onDropped: (what: Dropped) => void
  onPickImages: () => void
  onShapes: (shapes: ShapeList | null) => void
}

type SceneElements = Parameters<typeof restoreElements>[0]
type SceneElement = ReturnType<typeof restoreElements>[number]

const FONT_WAIT_MS = 3000
const FONT_RETRY_MS = 50
const IMAGE_KEY = '9'
const LIBRARY_TYPE = 'application/vnd.excalidrawlib+json'
const TOOLS = { image: false, embeddable: false, magicframe: false }
const UI_OPTIONS = {
  canvasActions: { loadScene: false, saveToActiveFile: false, export: false as const, toggleTheme: false },
  tools: TOOLS,
}

const restore = (elements: readonly unknown[]) =>
  restoreElements(elements as SceneElements, null, { repairBindings: true, refreshDimensions: true })

async function fontsFor(elements: readonly unknown[]) {
  const names = new Map(Object.entries(FONT_FAMILY).map(([name, id]) => [id as number, name]))
  const words = new Map<string, string>()
  for (const element of elements as Props[]) {
    const name = names.get(element.fontFamily as number)
    if (element.type === 'text' && name) words.set(name, `${words.get(name) ?? ''}${element.text}`)
  }
  const until = Date.now() + FONT_WAIT_MS
  const load = async ([name, text]: [string, string]) => {
    while (Date.now() < until) {
      const faces = await document.fonts.load(`20px "${name}"`, text).catch(() => [])
      if (faces.length) return
      await new Promise((done) => setTimeout(done, FONT_RETRY_MS))
    }
  }
  await Promise.race([Promise.all([...words].map(load)), new Promise((done) => setTimeout(done, FONT_WAIT_MS))])
}

function measured(api: ExcalidrawImperativeAPI, opened: readonly LocalElement[]): LocalElement[] {
  const base = new Map(opened.map((e) => [e.id, e as SceneElement]))
  const now = api.getSceneElementsIncludingDeleted() as readonly SceneElement[]
  const fresh = new Map(restore(now).map((e) => [e.id, e]))
  const elements = now.map((e) => {
    const next = fresh.get(e.id)
    if (e.type !== 'text' || !next || base.get(e.id)?.version !== e.version) return e
    base.set(e.id, next)
    return next
  })
  api.updateScene({ elements, captureUpdate: CaptureUpdateAction.NEVER })
  if (api.getSceneElements().length) api.scrollToContent(undefined, { fitToContent: true, animate: false })
  return [...base.values()]
}

const byIndex = (a: SceneElement, b: SceneElement) =>
  a.index === b.index ? (a.id < b.id ? -1 : 1) : (a.index ?? '') < (b.index ?? '') ? -1 : 1

const stamps = (version: number) => ({
  version: version + 1,
  versionNonce: Math.floor(Math.random() * 2 ** 31),
  updated: Date.now(),
})

function heldIds(state: AppState): Set<string> {
  const ids = [state.editingTextElement, state.resizingElement, state.newElement, state.multiElement].map((e) => e?.id)
  const moving = state.selectedElementsAreBeingDragged || state.isResizing || state.isRotating
  return new Set([...ids.filter((id) => id !== undefined), ...(moving ? Object.keys(state.selectedElementIds) : [])])
}

function editorOf(api: ExcalidrawImperativeAPI): Editor {
  return {
    restore: (elements) => restore(elements),
    files: () => api.getFiles(),
    read: () => {
      const state = api.getAppState()
      const unfinished = [state.newElement, state.multiElement].map((e) => e?.id).filter((id) => id !== undefined)
      return {
        elements: api.getSceneElementsIncludingDeleted(),
        view: viewOf(state),
        unfinished: new Set(unfinished),
      }
    },
    write: (changes, view) => {
      const held = heldIds(api.getAppState())
      const scene = new Map(api.getSceneElementsIncludingDeleted().map((e) => [e.id, e as SceneElement]))
      for (const change of changes) {
        const have = scene.get(change.id)
        const next = changed(have, change)
        if (!next) continue
        if (have && held.has(change.id)) mutateElement(have, next as object, false)
        else scene.set(change.id, { ...have, ...next } as SceneElement)
      }
      api.updateScene({
        elements: [...scene.values()].sort(byIndex),
        ...(view ? { appState: view as Pick<AppState, 'viewBackgroundColor'> } : {}),
        captureUpdate: CaptureUpdateAction.NEVER,
      })
    },
  }
}

function changed(have: SceneElement | undefined, change: Change): Props | null {
  if ('remove' in change) return have ? { isDeleted: true, ...stamps(have.version) } : null
  if ('set' in change) {
    const theirs = Number(change.set.version ?? 0)
    return { ...change.set, ...stamps(Math.max(have?.version ?? 0, theirs)) }
  }
  const [added] = restoreElements([change.add] as unknown as SceneElements, null)
  return added ? { ...added, isDeleted: false, ...stamps(Math.max(have?.version ?? 0, added.version)) } : null
}

const sound = new WeakMap<object, unknown>()

function fixes(elements: readonly LocalElement[]): { changes: Change[]; dropped: Dropped[] } {
  const changes: Change[] = []
  const dropped: Dropped[] = []
  for (const element of elements) {
    if (element.isDeleted) continue
    if (!canHold(element.type)) {
      changes.push({ id: element.id, remove: true })
      dropped.push('content')
      continue
    }
    const { link, version } = element as LocalElement & { link?: string | null; version: number }
    if (sound.get(element) === version) continue
    const safe = link ? safeLink(link) : null
    const badLink = Boolean(link) && safe !== link
    const fill = drawableFill(element as LocalElement & Props)
    if (!badLink && !fill) {
      sound.set(element, version)
      continue
    }
    changes.push({ id: element.id, set: { ...fill, ...(badLink ? { link: safe } : {}) } })
    if (badLink && safe === null) dropped.push('link')
    if (fill) dropped.push('fill')
  }
  return { changes: [...changes, ...redone(elements)], dropped }
}

const takenBack = new Set<string>()

function redone(all: readonly LocalElement[]): Change[] {
  if (!takenBack.size) return []
  const live = new Set(all.filter((e) => !e.isDeleted).map((e) => e.id))
  const back = [...takenBack].filter((id) => live.has(secondPiece(id)))
  for (const id of back) takenBack.delete(id)
  return back.map((id) => ({ id, set: { isDeleted: false } }))
}

function splitLongStrokes(api: ExcalidrawImperativeAPI): boolean {
  const all = api.getSceneElementsIncludingDeleted()
  const drawn = heldIds(api.getAppState())
  const long = all.filter((e) => !e.isDeleted && !drawn.has(e.id) && isLong(e))
  if (!long.length) return false
  const ids = new Set(all.map((e) => e.id))
  const undone = long.filter((e) => ids.has(secondPiece(e.id)))
  if (undone.length) {
    for (const { id } of undone) takenBack.add(id)
    editorOf(api).write(
      undone.map(({ id }) => ({ id, remove: true })),
      null,
    )
    return true
  }
  const { selectedElementIds, selectedGroupIds } = api.getAppState()
  const selected: Record<string, true> = { ...selectedElementIds }
  const groups: Record<string, boolean> = { ...selectedGroupIds }
  const elements = all.flatMap((element) => {
    const pieces = long.includes(element) ? piecesOf(element) : null
    if (!pieces) return [element]
    const made = [{ ...element, ...pieces.first }, ...pieces.rest] as SceneElement[]
    if (selectedElementIds[element.id]) {
      for (const { id } of made) selected[id] = true
      groups[made[0].groupIds.at(-1) as string] = true
    }
    return made.map((e) => ({ ...e, ...stamps(element.version) }))
  })
  api.updateScene({
    elements,
    appState: { selectedElementIds: selected, selectedGroupIds: groups },
    captureUpdate: CaptureUpdateAction.IMMEDIATELY,
  })
  return true
}

function cleanPaste(data: ClipboardData, images: CanvasImages | null): Dropped[] {
  const { files } = data
  data.files = undefined
  if (!data.elements) return []
  const dropped = new Set<Dropped>()
  data.elements = data.elements.flatMap((element) => {
    if (!canHold(element.type)) {
      dropped.add('content')
      return []
    }
    const fill = drawableFill(element as unknown as Props)
    if (fill) dropped.add('fill')
    return [{ ...element, ...fill }]
  })
  if (images) Object.assign(data, images.paste(data.elements, files))
  return [...dropped]
}

const isImage = (file: File) => file.type.startsWith('image/')

const editing = (target: EventTarget | null) =>
  target instanceof HTMLElement && target.matches('input, textarea, select, [contenteditable="true"]')

const unnamed = (file: File) => new File([file], '', { type: file.type })

function pastedImages(data: DataTransfer | null): File[] {
  const text = data?.getData('text/plain').trim() ?? ''
  if (text.startsWith('<svg') && text.endsWith('</svg>')) return [new File([text], '', { type: 'image/svg+xml' })]
  return text.includes('\t') ? [] : [...(data?.files ?? [])].filter(isImage).map(unnamed)
}

const namesImage = (data: DataTransfer | null) => /<img\b/i.test(data?.getData('text/html') ?? '')

async function clipboardImages(): Promise<File[]> {
  const items = await navigator.clipboard.read()
  const found = await Promise.all(
    items.map(async (item) => {
      const type = IMAGE_TYPES.find((each) => item.types.includes(each))
      return type ? new File([await item.getType(type)], '', { type }) : null
    }),
  )
  return found.filter((file) => file !== null)
}

function withoutImages(data: DataTransfer | null, others: readonly File[]): DataTransfer {
  const rest = new DataTransfer()
  for (const file of others) rest.items.add(file)
  if (data) rest.dropEffect = data.dropEffect
  return rest
}

function leavesTheServer(target: EventTarget | null): boolean {
  if (!(target instanceof Element) || !target.closest('.excalidraw')) return false
  const link = target.closest<HTMLAnchorElement>('a[href]')
  if (!link || link.closest('.excalidraw-hyperlinkContainer')) return false
  return link.origin !== window.location.origin
}

export default function ExcalidrawCanvas(props: CanvasProps) {
  const { opening, sync, canWrite, name, people, onPointer, onDropped, onPickImages, onShapes } = props
  const locale = useLocale()
  const mode = useMode()
  const box = useRef<HTMLDivElement>(null)
  const api = useRef<ExcalidrawImperativeAPI | null>(null)
  const shapes = useRef<CanvasShapes | null>(null)
  const images = useRef<CanvasImages | null>(null)
  const mayWrite = useRef(canWrite)
  mayWrite.current = canWrite
  const pastedFromMenu = useRef(false)
  const pointer = useRef<{ x: number; y: number } | null>(null)
  const noSteps = useRef<(() => void) | null>(null)
  const opened = useRef(false)
  const attached = useRef(false)
  const [view, setView] = useState<View>({ x: 0, y: 0, scale: 1 })

  const initialData = useMemo(
    () => ({ elements: restore(opening.elements), appState: viewOf(opening.appState), scrollToContent: true }),
    [opening],
  )

  useLayoutEffect(
    () => () => {
      if (attached.current) sync.detach()
      attached.current = false
      images.current?.end()
      images.current = null
      api.current = null
      noSteps.current?.()
      shapes.current?.end()
      shapes.current = null
      onShapes(null)
    },
    [sync, onShapes],
  )

  const open = useCallback(
    async (elements: readonly LocalElement[]) => {
      const base = elements.map((e) => ({ ...e }))
      await fontsFor(base)
      if (!api.current) return
      const known = measured(api.current, base)
      attached.current = true
      const pictures = canvasImages(api.current, sync, () => mayWrite.current)
      images.current = pictures
      sync.attach(editorOf(api.current), known)
      pictures.follow(api.current.getSceneElements())
      if (!box.current) return
      noSteps.current = makesUndoSteps(api.current, box.current)
      shapes.current = canvasShapes(api.current, box.current)
      shapes.current.changed()
      onShapes({
        editor: shapes.current,
        Panel: ShapesPanel,
        addImages: (files) => {
          box.current?.querySelector<HTMLElement>('.excalidraw-container')?.focus({ preventScroll: true })
          void pictures.insert(files, null)
        },
      })
    },
    [sync, onShapes],
  )

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const drop = (event: DragEvent) => {
      const types = event.dataTransfer?.types ?? []
      if (event.target === el || !(types.includes('Files') || types.includes(LIBRARY_TYPE))) return
      event.preventDefault()
      event.stopPropagation()
      const { clientX, clientY, dataTransfer } = event
      const files = [...(dataTransfer?.files ?? [])]
      const added = canWrite && images.current ? files.filter(isImage) : []
      const state = api.current?.getAppState()
      if (added.length && state) {
        const at = viewportCoordsToSceneCoords({ clientX, clientY }, state)
        void images.current?.insert(added, at)
      }
      if (added.length && added.length === files.length) {
        window.dispatchEvent(new DragEvent('dragend'))
        el.dispatchEvent(new DragEvent('dragleave', { bubbles: true }))
        return
      }
      const others = added.length
        ? withoutImages(
            dataTransfer,
            files.filter((file) => !isImage(file)),
          )
        : dataTransfer
      el.dispatchEvent(
        new DragEvent('drop', { bubbles: true, cancelable: true, clientX, clientY, dataTransfer: others }),
      )
    }
    const click = (event: MouseEvent) => {
      if (leavesTheServer(event.target)) event.preventDefault()
      const item = event.target instanceof Element ? event.target.closest('[data-testid="paste"]') : null
      if (item && el.contains(item)) pastedFromMenu.current = true
    }
    const paste = (event: ClipboardEvent) => {
      const active = document.activeElement
      if (!canWrite || !active || !el.contains(active) || editing(active)) return
      const files = pastedImages(event.clipboardData)
      if (!files.length) {
        if (namesImage(event.clipboardData)) onDropped('webImage')
        return
      }
      void images.current?.insert(files, pointer.current)
      event.preventDefault()
      event.stopImmediatePropagation()
    }
    const key = (event: KeyboardEvent) => {
      if (!(event.target instanceof Element) || !event.target.closest('.excalidraw')) return
      const command = event.ctrlKey || event.metaKey
      if (event.key === IMAGE_KEY && !command && !event.altKey && canWrite && !editing(event.target)) {
        event.preventDefault()
        event.stopPropagation()
        onPickImages()
        return
      }
      if (!command || event.key.toLowerCase() !== 's') return
      event.preventDefault()
      event.stopPropagation()
      sync.flush()
    }
    el.addEventListener('drop', drop, true)
    document.addEventListener('click', click, true)
    document.addEventListener('auxclick', click, true)
    document.addEventListener('keydown', key, true)
    document.addEventListener('paste', paste, true)
    return () => {
      el.removeEventListener('drop', drop, true)
      document.removeEventListener('click', click, true)
      document.removeEventListener('auxclick', click, true)
      document.removeEventListener('keydown', key, true)
      document.removeEventListener('paste', paste, true)
    }
  }, [sync, canWrite, onDropped, onPickImages])

  const pasteAgain = useCallback(async () => {
    const files = await clipboardImages().catch(() => [])
    if (!files.length || !api.current) return
    api.current.updateScene({ appState: { errorMessage: null } })
    await images.current?.insert(files, pointer.current)
  }, [])

  const onChange = useCallback(
    (elements: readonly LocalElement[], state: AppState) => {
      if (state.isLoading || !api.current) return
      if (!opened.current) {
        opened.current = true
        void open(elements)
        return
      }
      if (!attached.current) return
      shapes.current?.changed()
      if (pastedFromMenu.current && state.errorMessage) {
        pastedFromMenu.current = false
        void pasteAgain()
      }
      const strange = images.current?.follow(elements) ?? []
      const { changes, dropped } = canWrite ? fixes(elements) : { changes: [], dropped: [] }
      changes.push(...strange)
      const long = canWrite && elements.some((e) => !e.isDeleted && isLong(e))
      if (long) {
        queueMicrotask(() => {
          if (attached.current && api.current && !splitLongStrokes(api.current)) sync.changed()
        })
      }
      if (changes.length) {
        for (const what of new Set(dropped)) onDropped(what)
        queueMicrotask(() => {
          if (attached.current && api.current) editorOf(api.current).write(changes, null)
        })
        return
      }
      sync.changed()
    },
    [sync, canWrite, onDropped, open, pasteAgain],
  )

  return (
    <div className="wb-excalidraw" ref={box}>
      <Excalidraw
        excalidrawAPI={(ready) => {
          api.current = ready
        }}
        initialData={initialData}
        onChange={onChange}
        onPaste={(data) => {
          for (const what of cleanPaste(data, images.current)) onDropped(what)
          return true
        }}
        onPointerUpdate={({ pointer: { x, y } }) => {
          pointer.current = { x, y }
          onPointer(x, y)
        }}
        onScrollChange={(x, y, zoom) => setView({ x: -x, y: -y, scale: zoom.value })}
        langCode={locale}
        theme={mode}
        name={name}
        viewModeEnabled={!canWrite}
        aiEnabled={false}
        validateEmbeddable={false}
        UIOptions={UI_OPTIONS}
      >
        <MainMenu>
          <MainMenu.DefaultItems.SaveAsImage />
          <MainMenu.DefaultItems.SearchMenu />
          <MainMenu.DefaultItems.Help />
          {canWrite && <MainMenu.DefaultItems.ClearCanvas />}
          {canWrite && <MainMenu.Separator />}
          {canWrite && <MainMenu.DefaultItems.ChangeCanvasBackground />}
        </MainMenu>
      </Excalidraw>
      <CursorLayer {...people} view={view} />
    </div>
  )
}
