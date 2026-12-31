import '../src/ui/index.css'
import '../src/styles.css'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { BoardsPage } from '../src/boards/BoardsPage'
import { COLUMNS } from '../src/boards/columns'
import { fakeFetch } from '../src/test/fakes'
import { applyTheme } from '../src/theme'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  applyTheme('system')
  document.documentElement.removeAttribute('dir')
  document.documentElement.removeAttribute('lang')
})

function board() {
  const space = { id: 3, name: 'Home', kind: 'private', access: 'write', archived_at: null }
  const boards = [{ id: 7, name: 'Launch', space_id: 3, archived_at: null }]
  const cards = COLUMNS.map(({ id }, i) => ({
    id: i + 1,
    board_id: 7,
    title: `In ${id}`,
    column: id,
    body: '',
    labels: [],
    docs: [],
    blocked_by: [],
    conversations: [],
    due: null,
  }))
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [space] } },
    'GET /api/workspaces/1/spaces/3/boards': { body: { boards } },
    'GET /api/workspaces/1/spaces/3/boards/7/cards': { body: { cards } },
  })
  render(<BoardsPage workspace={1} />)
}

for (const scheme of ['light', 'dark'] as const) {
  for (const dir of ['ltr', 'rtl']) {
    test(`a board wider than its pane at 1024px shows a fade at the edge that scrolls, ${scheme}, ${dir}`, async () => {
      applyTheme(scheme)
      document.documentElement.lang = dir === 'rtl' ? 'ar' : 'en'
      document.documentElement.dir = dir
      board()
      const card = await screen.findByRole('button', { name: /^In done/ })
      const columns = card.closest<HTMLElement>('.ui-board-columns')
      if (!columns) throw new Error('The card must be in the board')
      const room = columns.scrollWidth - columns.clientWidth
      expect(room).toBeGreaterThan(1)
      const distance = dir === 'rtl' ? -room : room
      const mask = async (more: string) => {
        await waitFor(() => expect(columns.dataset.more).toBe(more))
        return getComputedStyle(columns).maskImage
      }
      expect(await mask('end')).toContain(dir === 'ltr' ? 'to right' : 'to left')
      columns.scrollLeft = distance / 2
      expect(await mask('both')).not.toBe('none')
      columns.scrollLeft = distance
      expect(await mask('start')).toContain(dir === 'ltr' ? 'to left' : 'to right')
    })
  }
}
