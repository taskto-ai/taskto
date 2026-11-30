// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { Suspense, startTransition, use, useState } from 'react'
import { afterEach, describe, expect, test } from 'vitest'
import { Dialog } from './Dialog'
import { Drawer } from './Drawer'
import { MenuItem, MoreMenu } from './Menu'

afterEach(cleanup)

function Board({ dialog = false }: { dialog?: boolean }) {
  const [open, setOpen] = useState(false)
  return (
    <div style={{ overflow: 'hidden' }} data-testid="board">
      <button type="button" onClick={() => setOpen(true)}>
        Write the launch post
      </button>
      <button type="button">Another card</button>
      <Drawer
        open={open}
        onClose={() => setOpen(false)}
        title="Write the launch post"
        headerActions={
          <MoreMenu>
            <MenuItem onSelect={() => {}}>Archive</MenuItem>
          </MoreMenu>
        }
        footer={<button type="button">Comment</button>}
      >
        <p>Draft the post for the launch.</p>
        <input aria-label="Comment" />
        <button type="button">Save</button>
        <Dialog open={dialog} onClose={() => {}} title="Move the card" />
      </Drawer>
    </div>
  )
}

const region = () => screen.queryByRole('region', { name: 'Write the launch post' })

function open() {
  const card = screen.getByRole('button', { name: 'Write the launch post' })
  card.focus()
  fireEvent.click(card)
  return card
}

describe('Drawer', () => {
  test('a region named by its title, drawn into <body> (out of any clipping box), with the focus in it', () => {
    render(<Board />)
    expect(region()).toBeNull()
    open()
    const drawer = region() as HTMLElement
    expect(drawer).not.toBeNull()
    expect(drawer.parentElement).toBe(document.body)
    expect(screen.getByTestId('board').contains(drawer)).toBe(false)
    expect(document.activeElement).toBe(drawer)
    expect(screen.getByRole('heading', { level: 2, name: 'Write the launch post' })).toBeTruthy()
  })

  test('is not modal: the page stays usable', () => {
    render(<Board />)
    open()
    const other = screen.getByRole('button', { name: 'Another card' })
    expect(other.closest('[inert]')).toBeNull()
    other.focus()
    expect(document.activeElement).toBe(other)
    expect(region()).not.toBeNull()
  })

  test('Escape closes it and gives the focus back to the card that opened it', () => {
    render(<Board />)
    const card = open()
    fireEvent.keyDown(region() as HTMLElement, { key: 'Escape' })
    expect(region()).toBeNull()
    expect(document.activeElement).toBe(card)
  })

  test('the close button closes it', () => {
    render(<Board />)
    open()
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(region()).toBeNull()
  })

  test('Escape in a menu in it closes the menu only', () => {
    render(<Board />)
    open()
    fireEvent.click(screen.getByRole('button', { name: 'More actions' }))
    fireEvent.keyDown(screen.getByRole('menuitem', { name: 'Archive' }), { key: 'Escape' })
    expect(screen.queryByRole('menuitem')).toBeNull()
    expect(region()).not.toBeNull()
  })

  test('Escape leaves it open while a dialog is open over it', () => {
    const { rerender } = render(<Board />)
    open()
    rerender(<Board dialog />)
    fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' })
    expect(region()).not.toBeNull()
  })

  test('a person who went on in the page keeps their place when it closes', () => {
    render(<Board />)
    open()
    const other = screen.getByRole('button', { name: 'Another card' })
    other.focus()
    fireEvent.keyDown(other, { key: 'Escape' })
    expect(region()).toBeNull()
    expect(document.activeElement).toBe(other)
  })

  test('Escape a handler of the page took is not the drawer’s', () => {
    render(<Board />)
    open()
    const take = (e: KeyboardEvent) => e.preventDefault()
    document.addEventListener('keydown', take, true)
    fireEvent.keyDown(region() as HTMLElement, { key: 'Escape' })
    document.removeEventListener('keydown', take, true)
    expect(region()).not.toBeNull()
  })

  test('Escape in a field belongs to the field; from a button it closes the drawer', () => {
    render(<Board />)
    open()
    fireEvent.keyDown(screen.getByRole('textbox', { name: 'Comment' }), { key: 'Escape' })
    expect(region()).not.toBeNull()
    fireEvent.keyDown(screen.getByRole('button', { name: 'Save' }), { key: 'Escape' })
    expect(region()).toBeNull()
  })
})

function Stack() {
  const [card, setCard] = useState(true)
  const [tabs, setTabs] = useState(true)
  return (
    <>
      <Drawer open={card} onClose={() => setCard(false)} title="Card">
        <button type="button">Card save</button>
      </Drawer>
      <Drawer modal open={tabs} onClose={() => setTabs(false)} title="Tabs">
        <button type="button">Boards</button>
        <button type="button">Notes</button>
      </Drawer>
    </>
  )
}

function Confirming() {
  const [tabs, setTabs] = useState(true)
  const [asking, setAsking] = useState(false)
  return (
    <Drawer modal open={tabs} onClose={() => setTabs(false)} title="Tabs">
      <button type="button" onClick={() => setAsking(true)}>
        Close Notes
      </button>
      <Dialog open={asking} onClose={() => setAsking(false)} title="Discard your changes" />
    </Drawer>
  )
}

describe('a modal Drawer', () => {
  const tabsDrawer = () => screen.queryByRole('dialog', { name: 'Tabs' })

  test('Escape closes only the topmost layer: itself, with the drawer under it left open', () => {
    render(<Stack />)
    const tabs = tabsDrawer() as HTMLElement
    fireEvent.keyDown(tabs, { key: 'Escape' })
    expect(tabsDrawer()).toBeNull()
    expect(screen.queryByRole('region', { name: 'Card' })).not.toBeNull()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(screen.queryByRole('region', { name: 'Card' })).toBeNull()
  })

  test('Tab from the last control goes to the first, and Shift+Tab from the first to the last', () => {
    render(<Stack />)
    const close = screen.getAllByRole('button', { name: 'Close' })[1] as HTMLElement
    const notes = screen.getByRole('button', { name: 'Notes' })
    notes.focus()
    expect(fireEvent.keyDown(notes, { key: 'Tab' })).toBe(false)
    expect(document.activeElement).toBe(close)
    expect(fireEvent.keyDown(close, { key: 'Tab', shiftKey: true })).toBe(false)
    expect(document.activeElement).toBe(notes)
  })

  test('Shift+Tab from the drawer itself goes to the last control', () => {
    render(<Stack />)
    const tabs = tabsDrawer() as HTMLElement
    expect(document.activeElement).toBe(tabs)
    fireEvent.keyDown(tabs, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Notes' }))
  })

  test('Escape with a dialog opened above it goes to the dialog: the first press leaves it open, the second closes it', () => {
    render(<Confirming />)
    const asking = () => screen.queryByRole('dialog', { name: 'Discard your changes' })
    fireEvent.click(screen.getByRole('button', { name: 'Close Notes' }))
    expect(asking()).not.toBeNull()
    expect(fireEvent.mouseDown(document.body)).toBe(true)
    fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' })
    expect(asking()).toBeNull()
    expect(tabsDrawer()).not.toBeNull()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(tabsDrawer()).toBeNull()
  })

  test('a mouse press on the page behind it is taken, so the focus does not leave for the body', () => {
    render(<Stack />)
    const tabs = tabsDrawer() as HTMLElement
    const behind = document.createElement('div')
    document.documentElement.append(behind)
    expect(fireEvent.mouseDown(behind)).toBe(false)
    expect(fireEvent.mouseDown(document.body)).toBe(false)
    expect(document.activeElement).toBe(tabs)
    expect(fireEvent.mouseDown(screen.getByRole('button', { name: 'Notes' }))).toBe(true)
    behind.remove()
  })

  test('a mouse press on the page behind a drawer that is not modal is left alone', () => {
    render(<Board />)
    open()
    expect(fireEvent.mouseDown(document.body)).toBe(true)
  })

  test('Tab between controls in the middle is left to the browser', () => {
    render(<Stack />)
    const boards = screen.getByRole('button', { name: 'Boards' })
    boards.focus()
    expect(fireEvent.keyDown(boards, { key: 'Tab' })).toBe(true)
    expect(document.activeElement).toBe(boards)
  })
})

test("a screen's own class goes on the drawer, beside its own", () => {
  render(
    <Drawer open onClose={() => {}} title="A card" className="ui-test-drawer">
      <p>Body</p>
    </Drawer>,
  )
  const drawer = screen.getByRole('region', { name: 'A card' })
  expect(drawer.className).toBe('ui-drawer ui-test-drawer')
})

const never = new Promise<never>(() => {})
function Waits(): null {
  use(never)
  return null
}
function Cards({ closed }: { closed: string[] }) {
  const [card, setCard] = useState('Write the launch post')
  return (
    <>
      <button type="button" onClick={() => startTransition(() => setCard('Plan the release'))}>
        Next card
      </button>
      <Drawer open onClose={() => closed.push(card)} title={card}>
        {card === 'Plan the release' && <Waits />}
      </Drawer>
    </>
  )
}

describe('Drawer, between renders', () => {
  test('Escape calls the onClose of the drawer on screen, not of a render that never committed', () => {
    const closed: string[] = []
    render(
      <Suspense fallback={null}>
        <Cards closed={closed} />
      </Suspense>,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Next card' }))
    expect(screen.getByRole('region', { name: 'Write the launch post' })).toBeTruthy()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(closed).toEqual(['Write the launch post'])
  })
})
