import '../src/ui/index.css'
import '../src/styles.css'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Details } from '../src/ui/Details'
import { Row, Rows } from '../src/ui/Rows'

afterEach(() => {
  cleanup()
  document.documentElement.removeAttribute('dir')
})

for (const dir of ['ltr', 'rtl']) {
  test(`a details line far down a scrolling page leaves the pane around it without a scrollbar, ${dir}`, () => {
    document.documentElement.dir = dir
    render(
      <div data-testid="pane" style={{ position: 'relative', blockSize: 200, overflow: 'auto' }}>
        <div data-testid="page" style={{ blockSize: 200, overflow: 'auto' }}>
          <div style={{ blockSize: 1000 }} />
          <Details items={['Live', 'version 1', 'Admin']} />
        </div>
      </div>,
    )
    const pane = screen.getByTestId('pane')
    const page = screen.getByTestId('page')
    expect(page.scrollHeight).toBeGreaterThan(page.clientHeight)
    expect(pane.scrollHeight).toBe(pane.clientHeight)
  })
}

test('a press on a details line inside a row that opens something reaches the row', () => {
  render(
    <Rows>
      <Row title="Launch" onOpen={() => {}} detail={<Details items={['Live', 'version 1', 'Admin']} />} />
    </Rows>,
  )
  const row = screen.getByRole('button', { name: 'Launch' })
  const items = [...document.querySelectorAll('.ui-details-item')]
  expect(items).toHaveLength(3)
  for (const item of items) {
    const { left, top, width, height } = item.getBoundingClientRect()
    expect(document.elementFromPoint(left + width / 2, top + height / 2)).toBe(row)
  }
})
