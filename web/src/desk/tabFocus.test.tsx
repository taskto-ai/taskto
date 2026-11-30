// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { TabStrip } from './TabStrip'

afterEach(cleanup)

const tabs = [
  { id: 'a', title: 'Alpha' },
  { id: 'b', title: 'Beta' },
]

function Pane({ active, onActivate }: { active: string; onActivate: (id: string) => void }) {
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
    </div>
  )
}

function Held({ held }: { held: { go: () => void } }) {
  const [active, setActive] = useState('a')
  return (
    <Pane
      active={active}
      onActivate={(id) => {
        held.go = () => setActive(id)
      }}
    />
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
  expect(asked).toHaveBeenCalledWith('b')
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
