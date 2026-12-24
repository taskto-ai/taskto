// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { Email } from './Email'

afterEach(cleanup)

test('an address may break before its @ and still reads and copies as one piece', () => {
  const { container } = render(
    <p>
      <Email address="owner@example.com" />
    </p>,
  )
  expect(screen.getByText('owner@example.com').textContent).toBe('owner@example.com')
  expect(container.querySelector('wbr')?.previousSibling?.textContent).toBe('owner')
  expect(container.querySelector('wbr')?.nextSibling?.textContent).toBe('@example.com')
})

test('text with no address in it is left as it is', () => {
  const { container } = render(<Email address="owner" />)
  expect(container.innerHTML).toBe('owner')
})
