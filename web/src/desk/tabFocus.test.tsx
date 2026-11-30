// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { type ReactNode, useState } from 'react'
import { createPortal } from 'react-dom'
import { afterEach, expect, test, vi } from 'vitest'
import { TabStrip } from './TabStrip'

afterEach(cleanup)

const tabs = [
  { id: 'a', title: 'Alpha' },
  { id: 'b', title: 'Beta' },
  { id: 'c', title: 'Gamma' },
]

type Activate = (id: string, confirmed?: () => void) => void

function Pane({ active, onActivate, children }: { active: string; onActivate: Activate; children?: ReactNode }) {
  return (
    <div data-testid="pane">
      <TabStrip
        group="g"
        tabs={tabs}
        active={active}
        closable={false}
        onActivate={onActivate}
        onClose={vi.fn()}
        onNew={vi.fn()}
        onSplit={vi.fn()}
      />
      <button type="button">inside</button>
      {children}
    </div>
  )
}

function Held({ held }: { held: { go: () => void } }) {
  const [active, setActive] = useState('a')
  return (
    <Pane
      active={active}
      onActivate={(id, confirmed) => {
        held.go = () => {
          confirmed?.()
          setActive(id)
        }
      }}
    />
  )
}

function Split({ held }: { held: { confirm: () => void; show: () => void } }) {
  const [active, setActive] = useState('a')
  return (
    <Pane
      active={active}
      onActivate={(id, confirmed) => {
        held.confirm = () => confirmed?.()
        held.show = () => setActive(id)
      }}
    />
  )
}

function Both({
  held,
  other,
}: {
  held: { confirm: () => void; show: () => void }
  other: { show: (id: string) => void }
}) {
  const [active, setActive] = useState('a')
  other.show = setActive
  return (
    <Pane
      active={active}
      onActivate={(id, confirmed) => {
        held.confirm = () => confirmed?.()
        held.show = () => setActive(id)
      }}
    />
  )
}

function Guarded({ portal, other }: { portal: boolean; other?: { show: (id: string) => void } }) {
  const [active, setActive] = useState('a')
  if (other) other.show = setActive
  const [asking, setAsking] = useState<{ id: string; confirmed?: () => void } | null>(null)
  const question = asking && (
    <div role="dialog">
      <button
        type="button"
        onClick={() => {
          asking.confirmed?.()
          setActive(asking.id)
          setAsking(null)
        }}
      >
        Leave
      </button>
      <button type="button" onClick={() => setAsking(null)}>
        Stay
      </button>
    </div>
  )
  return (
    <>
      <Pane active={active} onActivate={(id, confirmed) => setAsking({ id, confirmed })}>
        {!portal && question}
      </Pane>
      {portal && question && createPortal(question, document.body)}
    </>
  )
}

const tab = (name: string) => screen.getByRole('tab', { name })

test('an arrow whose activation is never carried out does not take the focus when that tab is shown another way later', () => {
  const asked = vi.fn()
  const { rerender } = render(
    <>
      <button type="button">outside</button>
      <Pane active="a" onActivate={asked} />
    </>,
  )
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  expect(asked).toHaveBeenCalledWith('b', expect.any(Function))
  screen.getByRole('button', { name: 'outside' }).focus()
  rerender(
    <>
      <button type="button">outside</button>
      <Pane active="b" onActivate={asked} />
    </>,
  )
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'outside' }))
})

test('an arrow still takes the focus once told to go, when the focus moved only inside the pane meanwhile', () => {
  const held: { go: () => void } = { go: () => {} }
  render(<Held held={held} />)
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  screen.getByRole('button', { name: 'inside' }).focus()
  act(() => held.go())
  expect(document.activeElement).toBe(tab('Beta'))
})

test('an arrow whose guard is cancelled inside the pane leaves no focus request for a later activation', () => {
  const other: { show: (id: string) => void } = { show: () => {} }
  render(<Guarded portal={false} other={other} />)
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  screen.getByRole('button', { name: 'Stay' }).focus()
  fireEvent.click(screen.getByRole('button', { name: 'Stay' }))
  tab('Alpha').focus()
  act(() => other.show('b'))
  expect(document.activeElement).toBe(tab('Alpha'))
})

test('an unrelated key leaves a confirmed arrow focus request alone', () => {
  const held: { confirm: () => void; show: () => void } = { confirm: () => {}, show: () => {} }
  render(<Split held={held} />)
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  act(() => held.confirm())
  fireEvent.keyDown(tab('Alpha'), { key: 'x' })
  act(() => held.show())
  expect(document.activeElement).toBe(tab('Beta'))
})

test('a confirmed arrow request ends when another tab becomes active, so the tab it asked for is not focused later', () => {
  const held: { confirm: () => void; show: () => void } = { confirm: () => {}, show: () => {} }
  const other: { show: (id: string) => void } = { show: () => {} }
  render(<Both held={held} other={other} />)
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  act(() => held.confirm())
  act(() => other.show('c'))
  tab('Alpha').focus()
  act(() => other.show('b'))
  expect(document.activeElement).toBe(tab('Alpha'))
})

test('an arrow confirmed in a guard drawn in a portal focuses the tab', () => {
  render(<Guarded portal />)
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  screen.getByRole('button', { name: 'Leave' }).focus()
  fireEvent.click(screen.getByRole('button', { name: 'Leave' }))
  expect(document.activeElement).toBe(tab('Beta'))
})

test('an arrow confirmed with no guard focuses the tab', () => {
  const held: { go: () => void } = { go: () => {} }
  render(<Held held={held} />)
  tab('Alpha').focus()
  fireEvent.keyDown(tab('Alpha'), { key: 'ArrowRight' })
  act(() => held.go())
  expect(document.activeElement).toBe(tab('Beta'))
})
