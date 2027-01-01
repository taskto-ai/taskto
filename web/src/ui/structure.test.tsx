// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'
import { Button } from './Button'
import { EmptyState } from './EmptyState'
import { Heading } from './Heading'
import { Notice, type NoticeTone } from './Notice'
import { Page } from './Page'
import { PageHeader } from './PageHeader'
import { Panel } from './Panel'
import { Row, Rows } from './Rows'
import { Table } from './Table'
import { Toolbar, ToolbarSpacer } from './Toolbar'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('Page and PageHeader', () => {
  test('page layouts are opt-in', () => {
    const { container, rerender } = render(<Page>x</Page>)
    const page = container.firstElementChild as HTMLElement
    expect(page.dataset.layout).toBeUndefined()
    for (const layout of ['form', 'collection', 'workspace'] as const) {
      rerender(<Page layout={layout}>x</Page>)
      expect(page.dataset.layout).toBe(layout)
    }
  })

  test('a header: the path, the title as the page’s heading, the help and the actions', () => {
    render(
      <PageHeader
        path={<span>Private</span>}
        title="Personal"
        help="Your own cards."
        actions={<Button variant="primary">New card</Button>}
      />,
    )
    const h1 = screen.getByRole('heading', { level: 1, name: 'Personal' })
    const header = h1.closest('header') as HTMLElement
    expect(header.textContent).toBe('PrivatePersonalNew cardYour own cards.')
    expect(screen.getByRole('button', { name: 'New card' })).toBeTruthy()
  })

  test('a control after the title is beside the heading, not in its name', () => {
    render(<PageHeader title="Personal" titleAction={<Button>Switch board</Button>} />)
    const h1 = screen.getByRole('heading', { level: 1, name: 'Personal' })
    const button = screen.getByRole('button', { name: 'Switch board' })
    expect(h1.contains(button)).toBe(false)
    expect(h1.nextElementSibling).toBe(button)
  })

  test('a header inside another page is a level 2 heading', () => {
    render(<PageHeader title="Members" level={2} />)
    expect(screen.getByRole('heading', { level: 2, name: 'Members' })).toBeTruthy()
  })
})

describe('Toolbar', () => {
  test('a named group when it has a label, a plain row when not', () => {
    const { rerender } = render(
      <Toolbar label="Filters">
        <Button>Mine</Button>
        <ToolbarSpacer />
      </Toolbar>,
    )
    expect(screen.getByRole('group', { name: 'Filters' })).toBeTruthy()
    rerender(
      <Toolbar>
        <Button>Mine</Button>
      </Toolbar>,
    )
    expect(screen.queryByRole('group')).toBeNull()
  })
})

describe('Panel', () => {
  test('a panel in a panel draws no edge, and says so in development', () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const { container } = render(
      <Panel>
        <Panel>inner</Panel>
      </Panel>,
    )
    const [outer, inner] = container.querySelectorAll<HTMLElement>('.ui-panel')
    expect(outer.dataset.nested).toBeUndefined()
    expect(inner.dataset.nested).toBe('true')
    expect(error).toHaveBeenCalledOnce()
  })

  test('a plain panel is a section of the page: it has no edge and does not count as a frame', () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const { container } = render(
      <Panel plain>
        <Panel>list</Panel>
      </Panel>,
    )
    const [section, list] = container.querySelectorAll<HTMLElement>('.ui-panel')
    expect(section.dataset.plain).toBe('true')
    expect(list.dataset.nested).toBeUndefined()
    expect(error).not.toHaveBeenCalled()
  })

  test('a panel with an edge keeps framing what is in a plain panel inside it', () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const { container } = render(
      <Panel>
        <Panel plain>
          <Panel>inner</Panel>
        </Panel>
      </Panel>,
    )
    const panels = container.querySelectorAll<HTMLElement>('.ui-panel')
    expect(panels[2].dataset.nested).toBe('true')
  })
})

describe('Rows', () => {
  test('a list of rows: title, detail, status and actions; a row that is a link', () => {
    const open = vi.fn()
    render(
      <Rows label="Apps">
        <Row
          title="Equipment"
          detail="Edited 2 hours ago"
          status={<span>Live</span>}
          actions={<Button onClick={open}>Open</Button>}
          href="/w/1/apps/3"
        />
        <Row title="Expenses" current />
      </Rows>,
    )
    const list = screen.getByRole('list', { name: 'Apps' })
    expect(list.querySelectorAll('li')).toHaveLength(2)
    expect(list.getAttribute('role')).toBe('list')
    const link = screen.getByRole('link', { name: 'Equipment' })
    expect(link.getAttribute('href')).toBe('/w/1/apps/3')
    fireEvent.click(screen.getByRole('button', { name: 'Open' }))
    expect(open).toHaveBeenCalledOnce()
    expect(screen.getByText('Edited 2 hours ago')).toBeTruthy()
    expect(screen.getByText('Expenses').closest('li')?.dataset.current).toBe('true')
  })

  test('a row that opens in place: its title is a button, called by a click or the keyboard', () => {
    const open = vi.fn()
    render(
      <Rows label="Results">
        <Row title="Launch plan" detail="launch/plan.md" onOpen={open} current />
        <Row title="Ideas" />
      </Rows>,
    )
    const title = screen.getByRole('button', { name: 'Launch plan' })
    expect(title.getAttribute('aria-current')).toBe('true')
    expect(title.closest('li')?.dataset.link).toBe('true')
    fireEvent.click(title)
    expect(open).toHaveBeenCalledOnce()
    expect(screen.queryByRole('button', { name: 'Ideas' })).toBeNull()
    expect(screen.getByText('Ideas').closest('li')?.dataset.link).toBeUndefined()
  })

  test("a link row's onOpen is called before the app follows it", () => {
    const open = vi.fn()
    render(
      <Rows>
        <Row title="Equipment" href="/w/1/apps/3" onOpen={open} />
      </Rows>,
    )
    fireEvent.click(screen.getByRole('link', { name: 'Equipment' }))
    expect(open).toHaveBeenCalledOnce()
  })
})

describe('Table', () => {
  const rows = [
    { plan: 'Solo', seats: 1 },
    { plan: 'Team', seats: 10 },
  ]
  const columns = [
    { key: 'plan', header: 'Plan', cell: (r: (typeof rows)[number]) => r.plan },
    { key: 'seats', header: 'Seats', numeric: true, cell: (r: (typeof rows)[number]) => r.seats },
    { key: 'actions', header: 'Actions', hiddenHeader: true, cell: () => <Button size="sm">Edit</Button> },
  ]

  test('a captioned table with column headers, numbers marked to align at the end', () => {
    render(<Table caption="Plans" columns={columns} rows={rows} rowKey={(r) => r.plan} />)
    const table = screen.getByRole('table', { name: 'Plans' })
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Plan', 'Seats', 'Actions'])
    expect(screen.getByRole('columnheader', { name: 'Seats' }).dataset.numeric).toBe('true')
    expect(screen.getByRole('cell', { name: '10' }).dataset.numeric).toBe('true')
    expect(screen.getByRole('cell', { name: 'Team' }).dataset.numeric).toBeUndefined()
    expect(table.parentElement?.getAttribute('tabindex')).toBeNull()
    expect(table.parentElement?.getAttribute('role')).toBeNull()
  })
})

describe('Rows in a list pane', () => {
  const css = readFileSync(join(__dirname, 'Rows.css'), 'utf8')
  const body = (selector: string) => css.slice(css.indexOf(`${selector} {`)).split('}')[0]

  test('are rounded with no rule between them, and only a list that asks is one', () => {
    const { container } = render(
      <>
        <Rows label="Pane" pane>
          <Row title="One" />
        </Rows>
        <Rows label="Page">
          <Row title="Two" />
        </Rows>
      </>,
    )
    expect([...container.querySelectorAll('.ui-rows')].map((l) => l.hasAttribute('data-pane'))).toEqual([true, false])
    expect(body('.ui-rows[data-pane] > .ui-row')).toContain('border-radius: var(--radius-md)')
    expect(body('.ui-rows[data-pane] > .ui-row')).toContain('border-block-end: 0')
  })

  test('the current row is soft leaf in a list and in a tree, also under the pointer', () => {
    const rule = css.match(/([^{}]*)\{\s*background: var\(--color-accent-soft\);\s*\}/)
    for (const s of ['.ui-row[data-current]', '.ui-row[data-current]:hover', '.ui-pane-row:has([aria-current])'])
      expect(rule?.[1]).toContain(s)
    expect(css.indexOf(rule?.[0] ?? '')).toBeGreaterThan(css.indexOf('.ui-pane-row:hover'))
    expect(css).not.toContain('--color-selected')
  })
})

describe('Row, actions below', () => {
  test('its actions go on a line of their own that wraps, and other rows keep theirs beside the title', () => {
    render(
      <Rows label="Queue">
        <Row title="Coffee" actionsBelow actions={<Button size="sm">Try again</Button>} />
        <Row title="Tea" actions={<Button size="sm">Open</Button>} />
      </Rows>,
    )
    const [coffee, tea] = screen.getAllByRole('listitem')
    expect(coffee.dataset.actionsBelow).toBe('true')
    expect(tea.dataset.actionsBelow).toBeUndefined()
    const css = readFileSync(join(__dirname, 'Rows.css'), 'utf8')
    const rule =
      /\.ui-row\[data-actions-below\] > :where\(\.ui-row-end\) > \.ui-row-actions \{([^}]*)\}/.exec(css)?.[1] ?? ''
    expect(rule).toMatch(/flex: 1 1 100%/)
    expect(rule).toMatch(/flex-wrap: wrap/)
  })
})

describe('Row, status and actions', () => {
  test('they share one end part only when a row has both, and a status that comes later keeps the button', () => {
    const row = (status?: string, below = false) => (
      <Rows label="Queue">
        <Row title="Coffee" status={status} actionsBelow={below} actions={<Button size="sm">Open</Button>} />
      </Rows>
    )
    const { rerender, container } = render(row())
    const end = () => container.querySelector<HTMLElement>('.ui-row-end')
    const button = screen.getByRole('button', { name: 'Open' })
    expect(end()?.dataset.together).toBeUndefined()
    button.focus()
    rerender(row('Pending'))
    expect(end()?.dataset.together).toBe('true')
    expect([...(end()?.children ?? [])].map((part) => part.textContent)).toEqual(['Pending', 'Open'])
    expect(document.activeElement).toBe(button)
    rerender(row('Pending', true))
    expect(end()?.dataset.together).toBeUndefined()
  })
})

describe('Row, opened', () => {
  test('what opens under a row is inside its list item, after its actions', () => {
    render(
      <Rows label="Queue">
        <Row title="Coffee" actions={<Button size="sm">Review</Button>}>
          <section aria-label="Review Coffee">Choose a version</section>
        </Row>
        <Row title="Tea" />
      </Rows>,
    )
    const [coffee, tea] = screen.getAllByRole('listitem')
    const opened = screen.getByRole('region', { name: 'Review Coffee' })
    expect(coffee.contains(opened)).toBe(true)
    expect(coffee.lastElementChild?.contains(opened)).toBe(true)
    expect(tea.querySelector('.ui-row-more')).toBeNull()
  })
})

describe('Table, sorted', () => {
  test('a sortable header is a button named by the column, and its cell says the order', () => {
    const rows = [
      { plan: 'Solo', seats: 1 },
      { plan: 'Team', seats: 10 },
    ]
    const onSort = vi.fn()
    render(
      <Table
        caption="Plans"
        rows={rows}
        rowKey={(r) => r.plan}
        columns={[
          { key: 'plan', header: 'Plan', sort: { direction: 'none', onSort }, cell: (r) => r.plan },
          {
            key: 'seats',
            header: 'Seats',
            numeric: true,
            sort: { direction: 'descending', onSort: () => {} },
            cell: (r) => r.seats,
          },
          { key: 'note', header: 'Note', cell: () => '' },
        ]}
      />,
    )
    expect(screen.getByRole('columnheader', { name: 'Seats' }).getAttribute('aria-sort')).toBe('descending')
    expect(screen.getByRole('columnheader', { name: 'Plan' }).hasAttribute('aria-sort')).toBe(false)
    expect(screen.getByRole('button', { name: 'Plan' })).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'Note' }).hasAttribute('aria-sort')).toBe(false)
    expect(screen.queryByRole('button', { name: 'Note' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Plan' }))
    expect(onSort).toHaveBeenCalledTimes(1)
  })
})

describe('EmptyState', () => {
  test('says what the place is for and offers the action', () => {
    render(
      <EmptyState title="No apps in Product team yet" actions={<Button>Build an app</Button>}>
        Build one with the agent, or move one of yours here to share it.
      </EmptyState>,
    )
    expect(screen.getByText('No apps in Product team yet')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Build an app' })).toBeTruthy()
    expect(screen.queryByRole('heading')).toBeNull()
  })

  test('its title can be the page’s heading, of the level asked for', () => {
    render(<EmptyState title="You aren't a member of any workspace" level={1} />)
    expect(screen.getByRole('heading', { level: 1, name: "You aren't a member of any workspace" })).toBeTruthy()
  })
})

describe('Notice', () => {
  test('its role follows its tone: an alert for danger, a status for the rest, nothing for neutral', () => {
    const roles: Record<NoticeTone, string | null> = {
      danger: 'alert',
      warning: 'status',
      success: 'status',
      info: 'status',
      neutral: null,
    }
    for (const [tone, role] of Object.entries(roles)) {
      const { container, unmount } = render(<Notice tone={tone as NoticeTone}>Words</Notice>)
      const el = container.firstElementChild as HTMLElement
      expect(el.getAttribute('role')).toBe(role)
      expect(el.dataset.tone).toBe(tone)
      expect(el.querySelector('svg')?.closest('[aria-hidden="true"]')).not.toBeNull()
      unmount()
    }
  })

  test('a title, the words and an action', () => {
    render(
      <Notice tone="warning" title="Offline" action={<Button size="sm">Send now</Button>}>
        2 records are waiting to be sent from this device.
      </Notice>,
    )
    const status = screen.getByRole('status')
    expect(status.textContent).toContain('Offline')
    expect(status.textContent).toContain('2 records are waiting')
    expect(screen.getByRole('button', { name: 'Send now' })).toBeTruthy()
  })
})

describe('Heading', () => {
  test('its level is the outline and its size the look, a section by default', () => {
    render(
      <>
        <Heading level={2}>Invites</Heading>
        <Heading level={3} size="title">
          Plans
        </Heading>
      </>,
    )
    const section = screen.getByRole('heading', { level: 2, name: 'Invites' })
    expect(section.className).toBe('ui-heading')
    expect(section.dataset.size).toBe('section')
    expect(screen.getByRole('heading', { level: 3, name: 'Plans' }).dataset.size).toBe('title')
  })
})

describe('Table with a column of row headers', () => {
  test('that column names each row: its cells are row headers, the rest plain cells', () => {
    const rows = [
      { plan: 'Solo', seats: 1 },
      { plan: 'Team', seats: 10 },
    ]
    render(
      <Table
        caption="Plans"
        rowKey={(r) => r.plan}
        rows={rows}
        columns={[
          { key: 'plan', header: 'Plan', rowHeader: true, cell: (r) => r.plan },
          { key: 'seats', header: 'Seats', numeric: true, cell: (r) => r.seats },
        ]}
      />,
    )
    expect(screen.getAllByRole('rowheader').map((h) => h.textContent)).toEqual(['Solo', 'Team'])
    expect(screen.getByRole('rowheader', { name: 'Team' }).getAttribute('scope')).toBe('row')
    expect(screen.queryByRole('cell', { name: 'Team' })).toBeNull()
    expect(screen.getByRole('cell', { name: '10' })).toBeTruthy()
  })
})

describe('Table that is wider than its place', () => {
  test('scrolls in a named region the keyboard can reach, and stops being one when it fits', () => {
    const observers: (() => void)[] = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(private fn: () => void) {
          observers.push(() => this.fn())
        }
        observe() {}
        disconnect() {}
      },
    )
    let wide = true
    vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(() => (wide ? 900 : 300))
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => 320)
    render(
      <Table
        caption="Members"
        rows={[{ id: 1 }]}
        rowKey={(r) => r.id}
        columns={[{ key: 'a', header: 'Person', cell: () => 'Ana' }]}
      />,
    )
    const region = screen.getByRole('region', { name: 'Members' })
    expect(region.tabIndex).toBe(0)
    expect(region.contains(screen.getByRole('table'))).toBe(true)
    wide = false
    act(() => {
      for (const fire of observers) fire()
    })
    expect(screen.queryByRole('region')).toBeNull()
    vi.unstubAllGlobals()
  })

  test('says on which side more columns wait, and nothing when it fits', () => {
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    )
    let width = 900
    let left = 0
    vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(() => width)
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => 320)
    vi.spyOn(HTMLElement.prototype, 'scrollLeft', 'get').mockImplementation(() => left)
    render(
      <Table
        caption="Members"
        rows={[{ id: 1 }]}
        rowKey={(r) => r.id}
        columns={[{ key: 'a', header: 'Person', cell: () => 'Ana' }]}
      />,
    )
    const region = screen.getByRole('region', { name: 'Members' })
    expect(region.getAttribute('data-more')).toBe('end')
    left = 200
    act(() => {
      region.dispatchEvent(new Event('scroll'))
    })
    expect(region.getAttribute('data-more')).toBe('both')
    left = 580
    act(() => {
      region.dispatchEvent(new Event('scroll'))
    })
    expect(region.getAttribute('data-more')).toBe('start')
    left = -580
    act(() => {
      region.dispatchEvent(new Event('scroll'))
    })
    expect(region.getAttribute('data-more')).toBe('start')
    width = 300
    left = 0
    act(() => {
      region.dispatchEvent(new Event('scroll'))
    })
    expect(region.hasAttribute('data-more')).toBe(false)
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })
})

describe('Notice that is part of the page', () => {
  test('live={false} has no role, whatever its tone', () => {
    const { container } = render(
      <Notice tone="danger" live={false}>
        The key was refused.
      </Notice>,
    )
    expect((container.firstElementChild as HTMLElement).getAttribute('role')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
