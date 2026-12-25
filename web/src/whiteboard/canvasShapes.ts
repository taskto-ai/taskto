import {
  CaptureUpdateAction,
  convertToExcalidrawElements,
  newElementWith,
  restoreElements,
} from '@excalidraw/excalidraw'
import type { ExcalidrawImperativeAPI } from '@excalidraw/excalidraw/types'
import { flushSync } from 'react-dom'
import { describe, type Listing, labelOf, type NewKind, NOTHING, type ShapeEditor } from './shapeList'

type SceneElement = ReturnType<ExcalidrawImperativeAPI['getSceneElementsIncludingDeleted']>[number]
type TextElement = Extract<SceneElement, { type: 'text' }>
type Skeletons = NonNullable<Parameters<typeof convertToExcalidrawElements>[0]>
type Keys = Pick<KeyboardEventInit, 'key' | 'code' | 'shiftKey' | 'ctrlKey' | 'metaKey' | 'altKey'>

const STEP: Keys = { key: 'TasktoStep' }
const REFRESH_MS = 120
const NOTE_COLOR = '#ffec99'
const BOX = { width: 200, height: 120 }
const ARROW = { width: 200, height: 0 }
const CASCADE = 32
const ARROWS = new Set(['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'])

const onMac = () => /Mac|iPhone|iPad|iPod/.test(navigator.platform)
const withCommand = (): Keys => (onMac() ? { metaKey: true } : { ctrlKey: true })
const writing = (target: EventTarget | null) =>
  target instanceof HTMLElement && target.matches('input, textarea, select, [contenteditable="true"]')

export type CanvasShapes = ShapeEditor & {
  changed: () => void
  end: () => void
}

export function makesUndoSteps(api: ExcalidrawImperativeAPI, box: HTMLElement): () => void {
  api.registerAction({
    name: 'commandPalette',
    label: '',
    trackEvent: false,
    perform: () => ({ captureUpdate: CaptureUpdateAction.IMMEDIATELY }),
    keyTest: (event) => event.key === STEP.key,
  })
  let moving = false
  const endMove = () => {
    if (!moving) return
    moving = false
    flushSync(() => press(box, STEP))
  }
  const pressed = (event: KeyboardEvent) => {
    if (!event.isTrusted) return
    if (!ARROWS.has(event.key)) endMove()
    else if (event.target instanceof Node && box.contains(event.target) && !writing(event.target)) moving = true
  }
  const released = (event: KeyboardEvent) => {
    if (event.isTrusted && ARROWS.has(event.key)) endMove()
  }
  window.addEventListener('keydown', pressed, true)
  window.addEventListener('keyup', released)
  window.addEventListener('pointerdown', endMove, true)
  window.addEventListener('blur', endMove)
  return () => {
    window.removeEventListener('keydown', pressed, true)
    window.removeEventListener('keyup', released)
    window.removeEventListener('pointerdown', endMove, true)
    window.removeEventListener('blur', endMove)
  }
}

function press(box: HTMLElement, keys: Keys) {
  const target = box.querySelector('.excalidraw-container') ?? box.querySelector('.excalidraw')
  for (const type of ['keydown', 'keyup'])
    target?.dispatchEvent(new KeyboardEvent(type, { ...keys, bubbles: true, cancelable: true }))
}

export function canvasShapes(api: ExcalidrawImperativeAPI, box: HTMLElement): CanvasShapes {
  const listeners = new Set<() => void>()
  let listing: Listing = NOTHING
  let seen = ''
  let timer: ReturnType<typeof setTimeout> | undefined

  const all = () => api.getSceneElementsIncludingDeleted()
  const find = (id: string) => all().find((element) => element.id === id && !element.isDeleted)

  const refresh = () => {
    clearTimeout(timer)
    timer = undefined
    const { selectedElementIds } = api.getAppState()
    const next = { shapes: describe(all()), selected: new Set(Object.keys(selectedElementIds)) }
    const now = JSON.stringify([next.shapes, [...next.selected]])
    if (now === seen) return
    seen = now
    listing = next
    for (const listener of listeners) listener()
  }

  const put = (changed: readonly SceneElement[], added: { after: string; element: SceneElement } | null = null) => {
    const byId = new Map(changed.map((element) => [element.id, element]))
    const elements = all().flatMap((element) => {
      const next = byId.get(element.id) ?? element
      return added?.after === element.id ? [next, added.element] : [next]
    })
    flushSync(() => api.updateScene({ elements, captureUpdate: CaptureUpdateAction.IMMEDIATELY }))
    refresh()
  }

  const choose = (id: string | null) => {
    flushSync(() =>
      api.updateScene({
        appState: { selectedElementIds: id ? { [id]: true } : {}, selectedGroupIds: {}, editingGroupId: null },
      }),
    )
  }

  const act = (id: string, keys: Keys) => {
    if (!find(id)) return
    choose(id)
    flushSync(() => press(box, keys))
    refresh()
  }

  const show = (id: string) => {
    const element = find(id)
    if (element) api.scrollToContent(element, { animate: false })
  }

  const remove = (id: string) => act(id, { key: 'Delete', code: 'Delete' })

  const writeInside = (container: SceneElement, text: string) => {
    const held = container.boundElements ?? []
    const label = labelOf(
      container,
      all().filter(
        (element): element is TextElement =>
          element.type === 'text' && !element.isDeleted && element.containerId === container.id,
      ),
    )
    const others = held.filter((bound) => bound.id !== label?.id)
    if (!text) {
      if (label) put([newElementWith(label, { isDeleted: true }), newElementWith(container, { boundElements: others })])
      return
    }
    const skeleton = { ...container, boundElements: others, label: { ...label, text, originalText: text } }
    const made = convertToExcalidrawElements([skeleton] as unknown as Skeletons, { regenerateIds: false })
    const box = made.find((element) => element.id === container.id)
    const words = made.find((element): element is TextElement => element.type === 'text')
    if (!box || !words) return
    const size = container.type === 'arrow' ? {} : { width: box.width, height: box.height }
    const grown = newElementWith(container, { ...size, boundElements: box.boundElements })
    if (!label) {
      put([grown], { after: container.id, element: words as SceneElement })
      return
    }
    const { x, y, width, height } = words
    put([grown, newElementWith(label, { text: words.text, originalText: text, x, y, width, height })])
  }

  const place = (size: { width: number; height: number }) => {
    const { width, height, zoom, scrollX, scrollY } = api.getAppState()
    let x = width / 2 / zoom.value - scrollX - size.width / 2
    let y = height / 2 / zoom.value - scrollY - size.height / 2
    const taken = (element: SceneElement) =>
      !element.isDeleted && Math.abs(element.x - x) < CASCADE / 2 && Math.abs(element.y - y) < CASCADE / 2
    while (all().some(taken)) {
      x += CASCADE
      y += CASCADE
    }
    return { x: Math.round(x), y: Math.round(y) }
  }

  const skeletonOf = (kind: NewKind, text: string) => {
    if (kind === 'text') return { type: 'text', text, ...place({ width: 0, height: 0 }) }
    const label = text ? { label: { text } } : {}
    if (kind === 'arrow') return { type: 'arrow', ...place(ARROW), ...ARROW, ...label }
    const fill = kind === 'note' ? { backgroundColor: NOTE_COLOR, fillStyle: 'solid' } : {}
    const type = kind === 'note' ? 'rectangle' : kind
    return { type, ...place(BOX), ...BOX, roundness: { type: kind === 'ellipse' ? 2 : 3 }, ...fill, ...label }
  }

  return {
    subscribe: (listener) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    read: () => listing,
    changed: () => {
      timer ??= setTimeout(refresh, REFRESH_MS)
    },
    end: () => clearTimeout(timer),
    select: (id) => {
      choose(id)
      if (id) show(id)
      refresh()
    },
    move: (id, dx, dy, far) => {
      const key = dx ? (dx > 0 ? 'ArrowRight' : 'ArrowLeft') : dy > 0 ? 'ArrowDown' : 'ArrowUp'
      act(id, { key, code: key, shiftKey: far })
      flushSync(() => press(box, STEP))
    },
    arrange: (id, to) =>
      act(id, {
        key: to === 'front' ? ']' : '[',
        code: to === 'front' ? 'BracketRight' : 'BracketLeft',
        ...(onMac() ? { metaKey: true, altKey: true } : { ctrlKey: true, shiftKey: true }),
      }),
    remove,
    unlock: (id) => {
      const element = find(id)
      if (element) put([newElementWith(element, { locked: false })])
    },
    write: (id, written) => {
      const element = find(id)
      const text = written.trim() ? written : ''
      if (!element) return
      if (element.type === 'image') put([newElementWith(element, { customData: { alt: text } })])
      else if (element.type === 'frame') put([newElementWith(element, { name: text || null })])
      else if (element.type !== 'text') writeInside(element, text)
      else if (!text) remove(id)
      else {
        const [next] = restoreElements([{ ...element, text, originalText: text }], null, {
          repairBindings: true,
          refreshDimensions: true,
        })
        const { x, y, width, height } = next
        const { text: lines } = next as TextElement
        put([newElementWith(element, { text: lines, originalText: text, x, y, width, height })])
      }
    },
    add: (kind, text) => {
      const made = convertToExcalidrawElements([skeletonOf(kind, text)] as Skeletons)
      if (!made.length) return null
      const [{ id }] = made
      flushSync(() =>
        api.updateScene({ elements: [...all(), ...made], captureUpdate: CaptureUpdateAction.IMMEDIATELY }),
      )
      choose(id)
      show(id)
      refresh()
      return id
    },
    undo: (again) => {
      flushSync(() => press(box, { key: 'z', code: 'KeyZ', shiftKey: again, ...withCommand() }))
      refresh()
    },
  }
}
