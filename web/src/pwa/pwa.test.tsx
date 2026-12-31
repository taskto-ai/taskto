// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { api } from '../api'
import { fakeFetch } from '../test/fakes'
import { InstallPanel } from './InstallPanel'
import { platformOf, resetInstallInfo } from './install'
import { UpdateBanner } from './UpdateBanner'
import { applyUpdate, type Registration, resetUpdateState, SERVER_VERSION_HEADER, track } from './update'
import { trackKeyboard } from './viewport'

beforeEach(() => {
  resetUpdateState()
  resetInstallInfo()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
  delete document.documentElement.dataset.keyboard
})

function fakeWorker(state: ServiceWorker['state'] = 'installing') {
  const handlers: Record<string, () => void> = {}
  const worker = {
    state,
    postMessage: vi.fn(),
    addEventListener: (type: string, h: () => void) => {
      handlers[type] = h
    },
  }
  return { worker: worker as unknown as ServiceWorker & { postMessage: ReturnType<typeof vi.fn> }, handlers }
}

function fakeRegistration(waiting: ServiceWorker | null = null) {
  const handlers: Record<string, () => void> = {}
  const reg = {
    waiting,
    installing: null as ServiceWorker | null,
    update: vi.fn(async () => {}),
    addEventListener: (type: string, h: () => void) => {
      handlers[type] = h
    },
  }
  return { reg: reg as Registration & { installing: ServiceWorker | null }, handlers }
}

function fakeContainer(controller: ServiceWorker | null) {
  const handlers: Record<string, () => void> = {}
  return {
    container: {
      controller,
      addEventListener: (type: 'controllerchange', h: () => void) => {
        handlers[type] = h
      },
    },
    handlers,
  }
}

test('an update that installs while the app runs prompts, and reloads nothing by itself', () => {
  const reload = vi.fn()
  const { reg, handlers } = fakeRegistration()
  const { container } = fakeContainer({} as ServiceWorker)
  track(reg, container, reload)
  render(<UpdateBanner />)
  expect(screen.queryByRole('status')).toBeNull()

  const next = fakeWorker()
  act(() => {
    reg.installing = next.worker
    handlers.updatefound()
  })
  expect(screen.queryByRole('status')).toBeNull()
  act(() => {
    ;(next.worker as { state: string }).state = 'installed'
    next.handlers.statechange()
  })
  expect(screen.getByRole('status').textContent).toContain('A new version of taskto.ai is ready')
  expect(next.worker.postMessage).not.toHaveBeenCalled()
  expect(reload).not.toHaveBeenCalled()
})

test('the first install is not an update: no prompt without a controller', () => {
  const { reg, handlers } = fakeRegistration()
  const { container } = fakeContainer(null)
  track(reg, container, vi.fn())
  const first = fakeWorker()
  act(() => {
    reg.installing = first.worker
    handlers.updatefound()
    ;(first.worker as { state: string }).state = 'installed'
    first.handlers.statechange()
  })
  render(<UpdateBanner />)
  expect(screen.queryByRole('status')).toBeNull()
})

test('Reload to update asks the waiting worker, and reloads only once it has taken over', () => {
  const reload = vi.fn()
  const waiting = fakeWorker('installed')
  const { reg } = fakeRegistration(waiting.worker)
  const { container, handlers } = fakeContainer({} as ServiceWorker)
  track(reg, container, reload)
  render(<UpdateBanner />)
  const reloadButton = screen.getByRole('button', { name: 'Reload to update' })
  expect(reloadButton.getAttribute('aria-describedby')).toBe(screen.getByRole('status').id)
  expect(screen.getByRole('status').textContent).toContain('Unsaved changes will be lost when you reload.')
  expect(document.querySelector('.ui-update .ui-plane-landing')).toBeTruthy()
  fireEvent.click(reloadButton)
  expect(reloadButton.getAttribute('aria-busy')).toBe('true')
  expect(reloadButton.querySelector('.ui-spinner')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Later' })).toHaveProperty('disabled', true)
  fireEvent.click(reloadButton)
  expect(waiting.worker.postMessage).toHaveBeenCalledOnce()
  expect(waiting.worker.postMessage).toHaveBeenCalledWith({ type: 'SKIP_WAITING' })
  expect(reload).not.toHaveBeenCalled()
  act(() => handlers.controllerchange())
  expect(reload).toHaveBeenCalledOnce()
  expect(screen.queryByRole('status')).toBeNull()
})

test("another tab's update never reloads this one", () => {
  const reload = vi.fn()
  const waiting = fakeWorker('installed')
  const { reg } = fakeRegistration(waiting.worker)
  const { container, handlers } = fakeContainer({} as ServiceWorker)
  track(reg, container, reload)
  act(() => handlers.controllerchange())
  expect(reload).not.toHaveBeenCalled()
})

test('Later hides the prompt without updating', () => {
  const waiting = fakeWorker('installed')
  const { reg } = fakeRegistration(waiting.worker)
  track(reg, fakeContainer({} as ServiceWorker).container, vi.fn())
  render(<UpdateBanner />)
  fireEvent.click(screen.getByRole('button', { name: 'Later' }))
  expect(screen.queryByRole('status')).toBeNull()
  expect(waiting.worker.postMessage).not.toHaveBeenCalled()
})

test('platforms are told apart, an iPad that says it is a Mac included', () => {
  expect(platformOf('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)', 'iPhone', 5)).toBe('ios')
  expect(platformOf('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)', 'MacIntel', 5)).toBe('ios')
  expect(platformOf('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)', 'MacIntel', 0)).toBe('desktop')
  expect(platformOf('Mozilla/5.0 (Linux; Android 14; Pixel 8)', 'Linux armv81', 5)).toBe('android')
  expect(platformOf('Mozilla/5.0 (X11; Linux x86_64)', 'Linux x86_64', 0)).toBe('desktop')
})

function stubBrowser({
  ua,
  platform = 'Linux',
  secure = true,
  standalone = false,
}: {
  ua: string
  platform?: string
  secure?: boolean
  standalone?: boolean
}) {
  vi.stubGlobal('navigator', { userAgent: ua, platform, maxTouchPoints: 0 })
  vi.stubGlobal('isSecureContext', secure)
  vi.stubGlobal('matchMedia', () => ({ matches: standalone }))
}

test('on iOS, the guidance is Add to Home Screen, with no install button', () => {
  stubBrowser({ ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)', platform: 'iPhone' })
  render(<InstallPanel />)
  expect(screen.getByRole('heading', { name: 'Install the app' })).toBeTruthy()
  expect(screen.getByText(/Add to Home Screen/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Install taskto.ai' })).toBeNull()
})

test('on Android without a prompt, the guidance is the browser menu', () => {
  stubBrowser({ ua: 'Mozilla/5.0 (Linux; Android 14; Pixel 8)' })
  render(<InstallPanel />)
  expect(screen.getByText(/Install app/)).toBeTruthy()
})

test('installed: says so, with no steps', () => {
  stubBrowser({ ua: 'Mozilla/5.0 (X11; Linux x86_64)', standalone: true })
  render(<InstallPanel />)
  expect(screen.getByText(/you are using the installed app/)).toBeTruthy()
  expect(screen.queryByRole('list')).toBeNull()
})

test('without HTTPS, says why it cannot be installed', () => {
  stubBrowser({ ua: 'Mozilla/5.0 (X11; Linux x86_64)', secure: false })
  render(<InstallPanel />)
  expect(screen.getByText(/HTTPS/)).toBeTruthy()
})

test('the on-screen keyboard: the app is sized to the visible viewport, and only then', () => {
  const handlers: Record<string, () => void> = {}
  const vv = {
    height: 800,
    offsetTop: 0,
    scale: 1,
    addEventListener: (t: string, h: () => void) => {
      handlers[t] = h
    },
    removeEventListener: vi.fn(),
  }
  const win = {
    innerHeight: 800,
    scrollX: 0,
    scrollY: 0,
    scrollTo: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    visualViewport: vv,
    document,
  } as unknown as Window
  const stop = trackKeyboard(win)
  expect(document.documentElement.dataset.keyboard).toBeUndefined()

  Object.assign(vv, { height: 480, offsetTop: 40 })
  handlers.resize()
  expect(document.documentElement.dataset.keyboard).toBe('open')
  expect(document.documentElement.style.getPropertyValue('--tt-viewport-h')).toBe('480px')
  expect(document.documentElement.style.getPropertyValue('--tt-viewport-top')).toBe('40px')

  Object.assign(vv, { scale: 2 })
  handlers.resize()
  expect(document.documentElement.dataset.keyboard).toBeUndefined()

  Object.assign(vv, { scale: 1, height: 790, offsetTop: 0 })
  handlers.resize()
  expect(document.documentElement.dataset.keyboard).toBeUndefined()
  stop()
  expect(vv.removeEventListener).toHaveBeenCalled()
})

function scrolledWindow(scrollY: number) {
  const vvHandlers: Record<string, () => void> = {}
  const winHandlers: Record<string, () => void> = {}
  const vv = {
    height: 800,
    offsetTop: 0,
    scale: 1,
    addEventListener: (t: string, h: () => void) => {
      vvHandlers[t] = h
    },
    removeEventListener: vi.fn(),
  }
  const win = {
    innerHeight: 800,
    scrollX: 0,
    scrollY,
    scrollTo: vi.fn(),
    addEventListener: (t: string, h: () => void) => {
      winHandlers[t] = h
    },
    removeEventListener: vi.fn(),
    visualViewport: vv,
    document,
  }
  return { vv, win, vvHandlers, winHandlers, window: win as unknown as Window }
}

test('when the keyboard closes the page is scrolled back to the top, so the top bar is not left hidden', () => {
  const { vv, win, vvHandlers, window: w } = scrolledWindow(0)
  const stop = trackKeyboard(w)

  Object.assign(vv, { height: 480, offsetTop: 142 })
  win.scrollY = 142
  vvHandlers.resize()
  expect(document.documentElement.dataset.keyboard).toBe('open')
  expect(win.scrollTo).not.toHaveBeenCalled()

  Object.assign(vv, { height: 800, offsetTop: 0 })
  vvHandlers.resize()
  expect(document.documentElement.dataset.keyboard).toBeUndefined()
  expect(win.scrollTo).toHaveBeenCalledWith(0, 0)
  stop()
})

test('a pinch zoom that ends the keyboard state leaves the scroll alone', () => {
  const { vv, win, vvHandlers, window: w } = scrolledWindow(0)
  trackKeyboard(w)
  Object.assign(vv, { height: 480, offsetTop: 100 })
  win.scrollY = 100
  vvHandlers.resize()
  Object.assign(vv, { scale: 2 })
  vvHandlers.resize()
  expect(win.scrollTo).not.toHaveBeenCalled()
})

test('a page that is already at the top is not scrolled again', () => {
  const { vv, win, vvHandlers, window: w } = scrolledWindow(0)
  trackKeyboard(w)
  Object.assign(vv, { height: 480, offsetTop: 0 })
  vvHandlers.resize()
  Object.assign(vv, { height: 800 })
  vvHandlers.resize()
  expect(win.scrollTo).not.toHaveBeenCalled()
})

test('turning the device scrolls a scrolled-down page back to the top, and stops listening with the tracker', () => {
  const { win, winHandlers, window: w } = scrolledWindow(142)
  const stop = trackKeyboard(w)
  expect(win.scrollTo).not.toHaveBeenCalled()
  winHandlers.orientationchange()
  expect(win.scrollTo).toHaveBeenCalledWith(0, 0)
  stop()
  expect(win.removeEventListener).toHaveBeenCalledWith('orientationchange', winHandlers.orientationchange)
})

test('where screen.orientation exists, its change event is used and the legacy event is not', () => {
  const { win, winHandlers, window: w } = scrolledWindow(142)
  const orientationHandlers: Record<string, () => void> = {}
  const orientation = {
    addEventListener: (t: string, h: () => void) => {
      orientationHandlers[t] = h
    },
    removeEventListener: vi.fn(),
  }
  Object.assign(win, { screen: { orientation } })
  const stop = trackKeyboard(w)
  expect(winHandlers.orientationchange).toBeUndefined()
  expect(win.scrollTo).not.toHaveBeenCalled()
  orientationHandlers.change()
  expect(win.scrollTo).toHaveBeenCalledWith(0, 0)
  stop()
  expect(orientation.removeEventListener).toHaveBeenCalledWith('change', orientationHandlers.change)
  expect(win.removeEventListener).not.toHaveBeenCalledWith('orientationchange', expect.anything())
})

test('a pinch-zoomed page is not scrolled by a turn of the device on either path', () => {
  const legacy = scrolledWindow(142)
  trackKeyboard(legacy.window)
  Object.assign(legacy.vv, { scale: 2 })
  legacy.winHandlers.orientationchange()
  expect(legacy.win.scrollTo).not.toHaveBeenCalled()

  const modern = scrolledWindow(142)
  const handlers: Record<string, () => void> = {}
  Object.assign(modern.win, {
    screen: {
      orientation: {
        addEventListener: (t: string, h: () => void) => {
          handlers[t] = h
        },
        removeEventListener: vi.fn(),
      },
    },
  })
  trackKeyboard(modern.window)
  Object.assign(modern.vv, { scale: 2 })
  handlers.change()
  expect(modern.win.scrollTo).not.toHaveBeenCalled()
})

function serverAt(version: () => string | null) {
  return fakeFetch({
    'GET /api/me': () => {
      const v = version()
      return { body: {}, ...(v === null ? {} : { headers: { [SERVER_VERSION_HEADER]: v } }) }
    },
  })
}

test('a server that answers with a different version than the page first saw prompts to reload', async () => {
  let version = 'v1.0.0'
  serverAt(() => version)
  render(<UpdateBanner />)
  await api('/api/me')
  await api('/api/me')
  expect(screen.queryByRole('status')).toBeNull()

  version = 'v1.1.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status').textContent).toContain('A new version of taskto.ai is ready'))
})

test('the same version, or none at all, never prompts', async () => {
  let version: string | null = 'v1.0.0'
  serverAt(() => version)
  render(<UpdateBanner />)
  await api('/api/me')
  version = null
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()
  version = 'v1.0.0'
  await api('/api/me')
  expect(screen.queryByRole('status')).toBeNull()
})

test('a reply with no version, as the first or a later reply, is not a different version', async () => {
  let version: string | null = null
  serverAt(() => version)
  render(<UpdateBanner />)
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()
  version = 'v1.0.0'
  await api('/api/me')
  version = null
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()
})

test('a page built for a release compares the first reply with it: a server already upgraded prompts', async () => {
  vi.stubEnv('VITE_TASKTO_VERSION', 'v1.0.0')
  let version = 'v2.0.0'
  serverAt(() => version)
  render(<UpdateBanner />)
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status').textContent).toContain('A new version of taskto.ai is ready'))
  version = 'v1.0.0'
  await api('/api/me')
  await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
})

test('a page built for a release does not prompt while the server is at that release', async () => {
  vi.stubEnv('VITE_TASKTO_VERSION', 'v1.0.0')
  serverAt(() => 'v1.0.0')
  render(<UpdateBanner />)
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()
})

test('a page built with no release takes the first reply as its own', async () => {
  vi.stubEnv('VITE_TASKTO_VERSION', '')
  let version = 'v2.0.0'
  serverAt(() => version)
  render(<UpdateBanner />)
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()
  version = 'v2.1.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
})

test('Reload to update reloads the page when no new worker is waiting', async () => {
  let version = 'v1.0.0'
  serverAt(() => version)
  const reload = vi.fn()
  await api('/api/me')
  version = 'v2.0.0'
  await api('/api/me')
  applyUpdate(reload)
  expect(reload).toHaveBeenCalledOnce()
})

test('with the same version, Reload to update does nothing when nothing is waiting', async () => {
  serverAt(() => 'v1.0.0')
  const reload = vi.fn()
  await api('/api/me')
  applyUpdate(reload)
  expect(reload).not.toHaveBeenCalled()
})

test('Later hides the version prompt, and a still newer version asks again', async () => {
  let version = 'v1.0.0'
  serverAt(() => version)
  render(<UpdateBanner />)
  await api('/api/me')
  version = 'v1.1.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
  fireEvent.click(screen.getByRole('button', { name: 'Later' }))
  expect(screen.queryByRole('status')).toBeNull()

  await api('/api/me')
  expect(screen.queryByRole('status')).toBeNull()

  version = 'v1.2.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
})

test('a server back at the version the page was built for withdraws the prompt', async () => {
  let version = 'v1.0.0'
  serverAt(() => version)
  render(<UpdateBanner />)
  await api('/api/me')
  version = 'v1.1.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
  version = 'v1.0.0'
  await api('/api/me')
  await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
})

test('Later after a waiting worker prompted holds for the release the next reply reports', async () => {
  let version = 'v1.0.0'
  serverAt(() => version)
  const { reg } = fakeRegistration(fakeWorker('installed').worker)
  const { container } = fakeContainer({} as ServiceWorker)
  render(<UpdateBanner />)
  await api('/api/me')
  track(reg, container)
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
  fireEvent.click(screen.getByRole('button', { name: 'Later' }))
  expect(screen.queryByRole('status')).toBeNull()

  version = 'v2.0.0'
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()
  await act(async () => {
    await api('/api/me')
  })
  expect(screen.queryByRole('status')).toBeNull()

  version = 'v3.0.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
})

test('Later after a reply prompted holds when the worker for that release then arrives', async () => {
  let version = 'v1.0.0'
  serverAt(() => version)
  const { reg, handlers } = fakeRegistration()
  const { container } = fakeContainer({} as ServiceWorker)
  track(reg, container)
  render(<UpdateBanner />)
  await api('/api/me')
  version = 'v2.0.0'
  await api('/api/me')
  await waitFor(() => expect(screen.getByRole('status')).toBeTruthy())
  fireEvent.click(screen.getByRole('button', { name: 'Later' }))

  const next = fakeWorker()
  await act(async () => {
    reg.installing = next.worker
    handlers.updatefound()
    ;(next.worker as { state: string }).state = 'installed'
    next.handlers.statechange()
  })
  expect(screen.queryByRole('status')).toBeNull()
})

test('Later on a worker prompt does not hide a later worker once the first has gone', async () => {
  const { reg, handlers } = fakeRegistration(fakeWorker('installed').worker)
  const { container, handlers: containerHandlers } = fakeContainer({} as ServiceWorker)
  track(reg, container)
  render(<UpdateBanner />)
  fireEvent.click(screen.getByRole('button', { name: 'Later' }))
  expect(screen.queryByRole('status')).toBeNull()
  act(() => containerHandlers.controllerchange())

  const next = fakeWorker()
  act(() => {
    reg.installing = next.worker
    handlers.updatefound()
    ;(next.worker as { state: string }).state = 'installed'
    next.handlers.statechange()
  })
  expect(screen.getByRole('status')).toBeTruthy()
})

test('a stalled worker releases the reload button and cannot reload a later edit', () => {
  vi.useFakeTimers()
  try {
    const reload = vi.fn()
    const { reg } = fakeRegistration(fakeWorker('installed').worker)
    const { container, handlers } = fakeContainer({} as ServiceWorker)
    track(reg, container, reload)
    render(<UpdateBanner />)
    const button = screen.getByRole('button', { name: 'Reload to update' })
    fireEvent.click(button)
    act(() => vi.advanceTimersByTime(15000))
    expect(button.hasAttribute('aria-busy')).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'Later' }))
    act(() => handlers.controllerchange())
    expect(reload).not.toHaveBeenCalled()
  } finally {
    vi.useRealTimers()
  }
})
