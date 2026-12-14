// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'
import { Details } from './Details'

afterEach(cleanup)

const facts = () => [...document.querySelectorAll('.ui-details-item')]

describe('a details line', () => {
  test('lays each fact out as its own item', () => {
    render(<Details items={['3 records', 'Gallery', 'published 9 Dec']} />)
    expect(facts().map((x) => x.firstChild?.textContent)).toEqual(['3 records', 'Gallery', 'published 9 Dec'])
  })

  test('leaves out a fact that is not there', () => {
    render(<Details items={['3 records', false, null, undefined, '', 'published 9 Dec']} />)
    expect(facts()).toHaveLength(2)
  })

  test('draws nothing when there is no fact', () => {
    const { container } = render(<Details items={[false, null, '']} />)
    expect(container.firstChild).toBeNull()
  })

  test('is read as separate facts: a hidden separator follows every fact but the last', () => {
    render(<Details items={['Live', 'version 1', 'Admin']} />)
    expect(document.querySelector('.ui-details')?.textContent).toBe('Live, version 1, Admin')
    expect(facts().map((x) => x.querySelectorAll('.ui-visually-hidden').length)).toEqual([1, 1, 0])
  })

  test('takes the facts as children too', () => {
    render(
      <Details>
        <b>one</b>
        <i>two</i>
      </Details>,
    )
    expect(facts()).toHaveLength(2)
  })
})

describe('its stylesheet', () => {
  const css = readFileSync(join(import.meta.dirname, 'Details.css'), 'utf8')

  test('spaces the facts with a gap and wraps between them', () => {
    expect(css).toContain('flex-wrap: wrap')
    expect(css).toMatch(/gap:\s*0 var\(--space-3\)/)
  })

  test('uses logical properties only', () => {
    expect(css).not.toMatch(/(?:margin|padding|border)-(?:left|right)|\b(?:left|right):/)
  })
})
