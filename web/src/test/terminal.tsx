import { act } from '@testing-library/react'
import { vi } from 'vitest'

export const view = {
  options: {} as {
    screenReaderMode?: boolean
    linkHandler?: { activate: (event: MouseEvent, text: string) => void }
  },
  addons: [] as string[],
  written: [] as Uint8Array[],
  resets: 0,
  disposed: 0,
  fits: 0,
  textarea: document.createElement('textarea'),
  key: (_event: KeyboardEvent): boolean => true,
  data: (_data: string): void => {},
  resize: (): void => {},
  appCursor: false,
}

export class FakeTerminal {
  static strings = {}
  cols = 90
  rows = 28
  textarea = view.textarea
  options: typeof view.options
  constructor(options: typeof view.options) {
    this.options = options
    view.options = options
  }
  get modes() {
    return { applicationCursorKeysMode: view.appCursor }
  }
  open(el: HTMLElement) {
    el.append(view.textarea)
  }
  focus() {
    view.textarea.focus()
  }
  loadAddon(addon: object) {
    view.addons.push(addon.constructor.name)
  }
  attachCustomKeyEventHandler(fn: typeof view.key) {
    view.key = fn
  }
  onData(fn: typeof view.data) {
    view.data = fn
  }
  onResize(fn: typeof view.resize) {
    view.resize = fn
  }
  input(data: string) {
    view.data(data)
  }
  write(bytes: Uint8Array, done: () => void) {
    view.written.push(bytes)
    done()
  }
  reset() {
    view.resets++
  }
  dispose() {
    view.disposed++
  }
}

export class FakeFit {
  fit() {
    view.fits++
  }
}

export class FakeWebgl {
  onContextLoss() {}
  dispose() {}
}

export const sockets: FakeSocket[] = []

export class FakeSocket {
  static OPEN = 1
  readyState = 1
  sent: unknown[] = []
  onopen = () => {}
  onmessage = (_e: { data: string }) => {}
  onclose = () => {}
  constructor(readonly url: URL) {
    sockets.push(this)
  }
  send(data: string) {
    this.sent.push(JSON.parse(data))
  }
  open() {
    act(() => this.onopen())
  }
  emit(event: object) {
    act(() => this.onmessage({ data: JSON.stringify(event) }))
  }
  drop() {
    act(() => this.close())
  }
  close() {
    this.readyState = 3
    this.onclose()
  }
}

export function fakeTerminalPage() {
  sockets.length = 0
  Object.assign(view, {
    options: {},
    addons: [],
    written: [],
    resets: 0,
    disposed: 0,
    fits: 0,
    textarea: document.createElement('textarea'),
    appCursor: false,
  })
  vi.stubGlobal('WebSocket', FakeSocket)
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
}
