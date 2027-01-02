import '../src/ui/index.css'
import '../src/styles.css'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Details } from '../src/ui/Details'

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
