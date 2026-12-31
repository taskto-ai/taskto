// @vitest-environment jsdom

import { act } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeBridge } from '../test/desktopPanelBridge'
import type { Bridge } from './bridge'
import { start } from './start'

vi.mock('../i18n/source', () => import('./catalog'))
vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)

const language = vi.spyOn(navigator, 'languages', 'get')
afterEach(() => language.mockReset())

async function started(load: () => Promise<Bridge>) {
  const root = document.createElement('div')
  const page = await act(() => start(root, load))
  const text = root.textContent
  await act(async () => page.unmount())
  return text
}

test('a bridge that can’t be loaded is said in the person’s language, not a blank window', async () => {
  const broken = () => Promise.reject(new Error('no runtime'))
  language.mockReturnValue(['en-US'])
  expect(await started(broken)).toContain('Quit the app and open it again')
  language.mockReturnValue(['pt-BR'])
  expect(await started(broken)).toContain('Feche o app e abra de novo')
})

test('with its bridge it shows the panel', async () => {
  language.mockReturnValue(['en-US'])
  expect(await started(async () => fakeBridge())).toContain('Quit')
})

test('the panel shows the plane while the bridge starts and removes it on failure', async () => {
  const root = document.createElement('div')
  let fail!: (reason: Error) => void
  const bridge = new Promise<Bridge>((_, reject) => {
    fail = reject
  })
  let started!: ReturnType<typeof start>
  await act(async () => {
    started = start(root, () => bridge)
  })
  expect(root.querySelector('.desktop-panel-start .ui-spinner')).toBeTruthy()
  fail(new Error('no runtime'))
  const page = await act(() => started)
  expect(root.querySelector('.ui-spinner')).toBeNull()
  await act(async () => page.unmount())
})
