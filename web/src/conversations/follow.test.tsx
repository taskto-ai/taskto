// @vitest-environment jsdom

import { act, cleanup, fireEvent, render } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { toggle } from '../test/disclosure'
import { ChatTranscript } from './ChatTranscript'
import type { ChatMessage } from './transcript'

const observers: { callback: ResizeObserverCallback; targets: Element[] }[] = []

class FakeResizeObserver {
  private readonly entry: { callback: ResizeObserverCallback; targets: Element[] }
  constructor(callback: ResizeObserverCallback) {
    this.entry = { callback, targets: [] }
    observers.push(this.entry)
  }
  observe(target: Element) {
    this.entry.targets.push(target)
  }
  unobserve() {}
  disconnect() {
    this.entry.targets = []
  }
}

beforeEach(() => {
  observers.length = 0
  vi.stubGlobal('ResizeObserver', FakeResizeObserver)
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const message = (key: string, text: string): ChatMessage => ({ key, role: 'assistant', text, tools: [] })

function transcript(sends = 0, messages = [message('1', 'Hello'), message('2', 'More')], truncated = false) {
  return (
    <ChatTranscript
      workspace={1}
      messages={messages}
      people={[]}
      started
      running={false}
      truncated={truncated}
      apps={new Set()}
      onLoadEarlier={() => {}}
      loadingEarlier={false}
      earlierError={null}
      base="/api/workspaces/1/conversations/7"
      onSent={() => {}}
      sends={sends}
    />
  )
}

function sized(el: HTMLElement) {
  let height = 1000
  Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => height })
  Object.defineProperty(el, 'clientHeight', { configurable: true, get: () => 200 })
  return (next: number) => {
    height = next
  }
}

const resize = (target: Element) =>
  act(() => {
    for (const o of observers) if (o.targets.includes(target)) o.callback([], o as unknown as ResizeObserver)
  })

test('content that grows after it was drawn, such as an image or the chat box, is followed at the bottom only', () => {
  const { container } = render(transcript())
  const el = container.querySelector('.ui-chat-transcript') as HTMLDivElement
  const column = container.querySelector('.ui-chat-column') as HTMLDivElement
  const grow = sized(el)
  el.scrollTop = 800
  fireEvent.scroll(el)

  grow(1400)
  resize(column)
  expect(el.scrollTop).toBe(1400)

  resize(el)
  expect(el.scrollTop).toBe(1400)

  el.scrollTop = 300
  fireEvent.scroll(el)
  grow(1800)
  resize(column)
  expect(el.scrollTop).toBe(300)
})

test('sending a message jumps to the newest even when the reader had scrolled up, and keeps following', () => {
  const { container, rerender } = render(transcript())
  const el = container.querySelector('.ui-chat-transcript') as HTMLDivElement
  const column = container.querySelector('.ui-chat-column') as HTMLDivElement
  const grow = sized(el)
  el.scrollTop = 100
  fireEvent.scroll(el)

  rerender(transcript(1))
  expect(el.scrollTop).toBe(1000)

  grow(1300)
  resize(column)
  expect(el.scrollTop).toBe(1300)
})

test('opening a step at the bottom leaves the page where it is, and what comes later is followed again only at the end', async () => {
  const step: ChatMessage = { ...message('2', 'More'), tools: [{ id: 'a', key: 'a', name: 'read_doc' }] }
  const { container } = render(transcript(0, [message('1', 'Hello'), step]))
  const el = container.querySelector('.ui-chat-transcript') as HTMLDivElement
  const column = container.querySelector('.ui-chat-column') as HTMLDivElement
  const grow = sized(el)
  el.scrollTop = 800
  fireEvent.scroll(el)
  toggle(container)
  grow(1400)
  resize(column)
  expect(el.scrollTop).toBe(800)
  grow(1500)
  resize(column)
  expect(el.scrollTop).toBe(800)
  el.scrollTop = 1300
  fireEvent.scroll(el)
  grow(1700)
  resize(column)
  expect(el.scrollTop).toBe(1700)
})
